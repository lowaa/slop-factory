package pi

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/rpcdriver"
	"github.com/lowaa/slop-factory/harness/testwait"
)

// These drive a prompt whose answer pi never sends: the codec's own timer
// must fail the session on the injected clock, without waiting for a line,
// and keep the message for delivery on the session that follows.

func fakeCodec(fake *clock.Fake) *codec {
	c := testCodec()
	c.clock = fake
	c.promptTimeout = time.Second
	return c
}

func newFakeClock() *clock.Fake { return clock.NewFake(time.Unix(0, 0)) }

func TestAnUnansweredPromptFailsTheSessionWithinTheBound(t *testing.T) {
	t.Parallel()
	fake := newFakeClock()
	c := fakeCodec(fake)
	pc := startConvWith(t, c, fake)

	pc.send("hello")
	fake.BlockUntil(1)
	fake.Advance(time.Second)

	exited := pc.evs.Next(harness.Exited)
	require.ErrorIs(t, exited.Err, rpcdriver.ErrFatal, "a stuck pi is a broken session, not a failed turn")
	assert.Contains(t, exited.Err.Error(), "did not answer")
	assert.Contains(t, exited.Err.Error(), "1s", "the bound is in the error")
	assert.Equal(t, []string{"hello"}, undelivered(pc), "the unanswered message is sent again on recovery")

	c.mu.Lock()
	p := c.prompts["slop-bot-1"]
	require.NotNil(t, p, "kept as unanswered for Undelivered")
	assert.True(t, p.expired)
	c.mu.Unlock()
}

func TestAResponseWithinTheBoundIsNotFailedEvenWhenModelOutputIsLate(t *testing.T) {
	t.Parallel()
	fake := newFakeClock()
	c := fakeCodec(fake)
	answered := make(chan string, 1)
	c.answered = func(text, _ string) { answered <- text }
	pc := startConvWith(t, c, fake)

	cmd := pc.send("hello")
	fake.BlockUntil(1)
	pc.answer(cmd, started)
	var said string
	testwait.Until(t, "pi's answer to be reported", func() bool {
		select {
		case said = <-answered:
			return true
		default:
			return false
		}
	})
	assert.Equal(t, "hello", said, "the answered seam runs after the timer is cleared")
	assert.Zero(t, fake.Waiters(), "the answer stops the timer")
	c.mu.Lock()
	assert.Empty(t, c.prompts, "the answered prompt is removed")
	assert.Empty(t, c.promptOrder)
	c.mu.Unlock()
	assert.Empty(t, c.Unanswered())

	// The model takes well over the prompt bound; that is not an unanswered
	// prompt.
	fake.Advance(10 * time.Second)
	pc.p.Write(agentStart, text("late"), settled)
	assert.Equal(t, harness.TurnStarted, pc.turn().Kind)
	assert.Equal(t, "late", pc.turn().Text)
	end := pc.turn()
	require.Equal(t, harness.TurnEnded, end.Kind)
	assert.Equal(t, harness.TurnCompleted, end.Outcome)
}

func TestAResponseAfterTheTimeoutIsIgnored(t *testing.T) {
	t.Parallel()
	fake := newFakeClock()
	c := fakeCodec(fake)
	answered := make(chan string, 1)
	c.answered = func(text, _ string) { answered <- text }
	w := rpcdriver.NewWire(&bytes.Buffer{})
	fatal := make(chan error, 1)
	w.Observe(&rpcdriver.Observer{FatalStep: func(action func() error) {
		if err := action(); err != nil {
			fatal <- err
		}
	}})
	msg := &harness.Message{Text: "one"}
	require.NoError(t, c.Send(t.Context(), w, msg, false))
	fake.BlockUntil(1)
	fake.Advance(time.Second)
	require.ErrorIs(t, <-fatal, rpcdriver.ErrFatal)

	evs := decodeAll(t, c, w, response("slop-bot-1", `"success":true,"data":{"disposition":"started"}`))
	assert.Empty(t, evs, "a late answer does nothing")
	select {
	case got := <-answered:
		t.Fatalf("late response was reported as an answer %q", got)
	default:
	}
	assert.Equal(t, []*harness.Message{msg}, c.Unanswered(), "the message stays undelivered")
	state, err := c.Snapshot()
	require.NoError(t, err)
	var carried snapshot
	require.NoError(t, json.Unmarshal(state, &carried))
	assert.Empty(t, carried.Prompts, "a snapshot never carries an expired prompt")
}

// A steer is a prompt too: if pi never answers it mid-run, the session is
// broken and the steer is sent again on recovery.
func TestAnUnansweredSteerFailsTheSessionAndKeepsTheMessage(t *testing.T) {
	t.Parallel()
	fake := newFakeClock()
	c := fakeCodec(fake)
	pc := startConvWith(t, c, fake)
	pc.answer(pc.send("one"), started)
	pc.p.Write(agentStart)
	require.Equal(t, harness.TurnStarted, pc.turn().Kind)

	pc.send("steer")
	fake.BlockUntil(1)
	fake.Advance(time.Second)
	exited := pc.evs.Next(harness.Exited)
	require.ErrorIs(t, exited.Err, rpcdriver.ErrFatal)
	assert.Contains(t, exited.Err.Error(), "did not answer")
	assert.Equal(t, []string{"steer"}, undelivered(pc), "only the unanswered message is sent again")
}

// A prompt carried over a handoff has its timer armed on the new wire.
func TestARestoredPromptGetsItsTimerOnTheNewWire(t *testing.T) {
	t.Parallel()
	var sent bytes.Buffer
	old := testCodec()
	old.promptTimeout = time.Hour
	msg := &harness.Message{Text: "carried"}
	require.NoError(t, old.Send(t.Context(), rpcdriver.NewWire(&sent), msg, false))
	state, err := old.Snapshot()
	require.NoError(t, err)
	old.mu.Lock()
	for _, p := range old.prompts {
		old.suspendPromptLocked(p) // the old conversation let the prompt go
	}
	old.mu.Unlock()

	fake := newFakeClock()
	h := &Harness{PromptTimeout: time.Second}
	h.Logger = slog.New(slog.DiscardHandler)
	h.Clock = fake
	c := h.bareCodec()
	_, err = c.Restore(state)
	require.NoError(t, err)
	assert.Zero(t, fake.Waiters(), "a bare restored codec has no wire to report on yet")

	fatal := make(chan error, 1)
	w := rpcdriver.NewWire(&bytes.Buffer{})
	w.Observe(&rpcdriver.Observer{FatalStep: func(action func() error) {
		if err := action(); err != nil {
			fatal <- err
		}
	}})
	c.Restored(w)
	fake.BlockUntil(1)
	fake.Advance(time.Second)

	err = <-fatal
	require.ErrorIs(t, err, rpcdriver.ErrFatal)
	assert.Contains(t, err.Error(), "did not answer")
}

// A timeout racing a handoff leaves the prompt for the adopter to carry: the
// codec's state change and the failure only apply with the session, never if
// it is already let go of.
func TestATimeoutAfterHandoffLeavesThePromptToCarry(t *testing.T) {
	t.Parallel()
	fake := newFakeClock()
	c := fakeCodec(fake)
	var sent bytes.Buffer
	w := rpcdriver.NewWire(&sent)
	skipped := make(chan struct{}, 1)
	w.Observe(&rpcdriver.Observer{FatalStep: func(func() error) { skipped <- struct{}{} }})
	msg := &harness.Message{Text: "carried"}
	require.NoError(t, c.Send(t.Context(), w, msg, false))
	fake.BlockUntil(1)
	fake.Advance(time.Second)
	<-skipped // the watcher reached the step, and it refused to run the action

	c.mu.Lock()
	p := c.prompts["slop-bot-1"]
	require.NotNil(t, p, "the prompt stays for the handoff to snapshot")
	assert.False(t, p.expired)
	c.mu.Unlock()
	assert.Equal(t, []*harness.Message{msg}, c.Unanswered())
}

// A message pi never answered before the process exited is unsent work, not
// lost work.
func TestAnUnansweredPromptIsUndeliveredWhenPiExits(t *testing.T) {
	t.Parallel()
	fake := newFakeClock()
	c := fakeCodec(fake)
	c.promptTimeout = time.Hour
	pc := startConvWith(t, c, fake)
	pc.send("hello")

	pc.p.Exit()
	pc.evs.Next(harness.Exited)
	assert.Equal(t, []string{"hello"}, undelivered(pc))
}

// A response that lands before the timeout step commits leaves nothing for
// the step to expire.
func TestATimeoutThatLosesTheRaceToAResponseDoesNothing(t *testing.T) {
	t.Parallel()
	fake := newFakeClock()
	c := fakeCodec(fake)
	w := rpcdriver.NewWire(&bytes.Buffer{})
	steps := make(chan func() error, 1)
	w.Observe(&rpcdriver.Observer{FatalStep: func(action func() error) { steps <- action }})
	require.NoError(t, c.Send(t.Context(), w, &harness.Message{Text: "one"}, false))
	fake.BlockUntil(1)
	fake.Advance(time.Second)
	step := <-steps

	evs := decodeAll(t, c, w, response("slop-bot-1", `"success":true,"data":{"disposition":"started"}`))
	require.Empty(t, evs)
	require.NoError(t, step(), "the prompt is answered, so there is nothing to fail")
	c.mu.Lock()
	assert.NotContains(t, c.prompts, "slop-bot-1")
	c.mu.Unlock()
}

// Restored prompts are held in Send order for Undelivered.
func TestRestoredPromptsKeepTheirSendOrder(t *testing.T) {
	t.Parallel()
	old := testCodec()
	old.promptTimeout = time.Hour
	w := rpcdriver.NewWire(&bytes.Buffer{})
	require.NoError(t, old.Send(t.Context(), w, &harness.Message{Text: "one"}, false))
	require.NoError(t, old.Send(t.Context(), w, &harness.Message{Text: "two"}, false))
	state, err := old.Snapshot()
	require.NoError(t, err)
	old.mu.Lock()
	for _, p := range old.prompts {
		old.suspendPromptLocked(p)
	}
	old.mu.Unlock()

	c := testCodec()
	_, err = c.Restore(state)
	require.NoError(t, err)
	var texts []string
	for _, m := range c.Unanswered() {
		texts = append(texts, m.Text)
	}
	assert.Equal(t, []string{"one", "two"}, texts)

	assert.Equal(t, int64(12), requestNumber("slop-bot-12"))
	assert.Zero(t, requestNumber("not-a-request"))
	_, err = testCodec().Restore([]byte("{"))
	require.Error(t, err)
}

// pi may compact before answering a prompt; the prompt timer is suspended
// for the compaction and a fresh full bound starts when it ends.
func TestACompactionSuspendsAndRestartsThePromptBound(t *testing.T) {
	t.Parallel()
	fake := newFakeClock()
	c := fakeCodec(fake)
	pc := startConvWith(t, c, fake)
	cmd := pc.send("hello")
	fake.BlockUntil(1)

	pc.p.Write(compactStart)
	testwait.Until(t, "the prompt timer to suspend for compaction", func() bool {
		return fake.Waiters() == 0
	})
	fake.Advance(10 * time.Second)
	c.mu.Lock()
	p := c.prompts["slop-bot-1"]
	require.NotNil(t, p)
	assert.True(t, c.compacting)
	assert.False(t, p.expired, "a healthy compaction does not expire the prompt")
	c.mu.Unlock()

	pc.p.Write(compactEnd)
	testwait.Until(t, "the prompt timer to restart after compaction", func() bool {
		return fake.Waiters() == 1
	})
	pc.answer(cmd, started)
	pc.p.Write(agentStart, text("after compaction"), settled)
	assert.Equal(t, harness.TurnStarted, pc.turn().Kind)
	assert.Equal(t, "after compaction", pc.turn().Text)
	end := pc.turn()
	require.Equal(t, harness.TurnEnded, end.Kind)
	assert.Equal(t, harness.TurnCompleted, end.Outcome)
}

// After compaction ends, an unanswered prompt gets one full fresh bound
// (including an aborted compaction), then fails the session.
func TestAPromptUnansweredAfterCompactionFailsOneFullBoundLater(t *testing.T) {
	t.Parallel()
	fake := newFakeClock()
	c := fakeCodec(fake)
	pc := startConvWith(t, c, fake)
	pc.send("hello")
	fake.BlockUntil(1)

	pc.p.Write(compactStart)
	testwait.Until(t, "the prompt timer to suspend for compaction", func() bool {
		return fake.Waiters() == 0
	})
	fake.Advance(10 * time.Second)
	pc.p.Write(compactAbort)
	testwait.Until(t, "the prompt timer to restart after aborted compaction", func() bool {
		return fake.Waiters() == 1
	})

	fake.Advance(999 * time.Millisecond)
	c.mu.Lock()
	assert.False(t, c.prompts["slop-bot-1"].expired, "the fresh bound has not elapsed yet")
	c.mu.Unlock()
	fake.Advance(time.Millisecond)
	exited := pc.evs.Next(harness.Exited)
	require.ErrorIs(t, exited.Err, rpcdriver.ErrFatal)
	assert.Contains(t, exited.Err.Error(), "did not answer")
	assert.Equal(t, []string{"hello"}, undelivered(pc))
}

// A prompt sent while pi is compacting starts with its timer suspended, and
// gets its full bound only after compaction ends.
func TestAPromptSentWhileCompactingStartsSuspended(t *testing.T) {
	t.Parallel()
	fake := newFakeClock()
	c := fakeCodec(fake)
	pc := startConvWith(t, c, fake)
	pc.p.Write(compactStart)
	testwait.Until(t, "pi to report compacting", func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.compacting
	})

	cmd := pc.send("during compaction")
	assert.Zero(t, fake.Waiters(), "no timer is armed while pi is compacting")
	fake.Advance(10 * time.Second)
	c.mu.Lock()
	assert.False(t, c.prompts["slop-bot-1"].expired)
	c.mu.Unlock()

	pc.p.Write(compactEnd)
	testwait.Until(t, "the prompt timer to restart after compaction", func() bool {
		return fake.Waiters() == 1
	})
	pc.answer(cmd, started)
	pc.p.Write(agentStart, text("done"), settled)
	assert.Equal(t, harness.TurnStarted, pc.turn().Kind)
	assert.Equal(t, "done", pc.turn().Text)
	end := pc.turn()
	require.Equal(t, harness.TurnEnded, end.Kind)
	assert.Equal(t, harness.TurnCompleted, end.Outcome)
}

// A handoff taken mid-compaction carries Compacting; the adopter keeps the
// prompt timer suspended until compaction ends, then gets a full bound.
func TestAHandoffMidCompactionDoesNotTimeOutTheAdopter(t *testing.T) {
	t.Parallel()
	fake := newFakeClock()
	old := testCodec()
	old.clock = fake
	old.promptTimeout = time.Second
	var sent bytes.Buffer
	w := rpcdriver.NewWire(&sent)
	msg := &harness.Message{Text: "carried"}
	require.NoError(t, old.Send(t.Context(), w, msg, false))
	fake.BlockUntil(1)
	_, err := old.Decode([]byte(compactStart), w)
	require.NoError(t, err)
	assert.Zero(t, fake.Waiters(), "the old session suspended the timer")
	state, err := old.Snapshot()
	require.NoError(t, err)

	h := &Harness{PromptTimeout: time.Second}
	h.Logger = slog.New(slog.DiscardHandler)
	h.Clock = fake
	c := h.bareCodec()
	_, err = c.Restore(state)
	require.NoError(t, err)
	fatal := make(chan error, 1)
	w2 := rpcdriver.NewWire(&bytes.Buffer{})
	w2.Observe(&rpcdriver.Observer{FatalStep: func(action func() error) {
		if err := action(); err != nil {
			fatal <- err
		}
	}})
	c.Restored(w2)
	assert.Zero(t, fake.Waiters(), "an adopted prompt stays suspended while compacting")
	fake.Advance(10 * time.Second)
	select {
	case err := <-fatal:
		t.Fatalf("adopter timed out mid-compaction: %v", err)
	default:
	}

	_, err = c.Decode([]byte(compactEnd), w2)
	require.NoError(t, err)
	assert.Equal(t, 1, fake.Waiters(), "compaction_end gives the adopted prompt a full fresh bound")
	fake.Advance(999 * time.Millisecond)
	select {
	case err := <-fatal:
		t.Fatalf("adopter timed out before the fresh bound elapsed: %v", err)
	default:
	}
	fake.Advance(time.Millisecond)
	err = <-fatal
	require.ErrorIs(t, err, rpcdriver.ErrFatal)
	assert.Contains(t, err.Error(), "did not answer")
}
