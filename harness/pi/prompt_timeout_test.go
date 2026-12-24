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
		p.stop() // the old conversation let the prompt go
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
		p.stop()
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
