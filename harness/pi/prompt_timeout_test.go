package pi

import (
	"bytes"
	"log/slog"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/rpcdriver"
)

// These drive a prompt whose answer pi never sends: the codec's own timer
// must fail the turn on the injected clock, without waiting for a line.

func fakeCodec(fake *clock.Fake) *codec {
	c := testCodec()
	c.clock = fake
	c.promptTimeout = time.Second
	return c
}

func newFakeClock() *clock.Fake { return clock.NewFake(time.Unix(0, 0)) }

func TestAnUnansweredPromptFailsItsTurnWithinTheBound(t *testing.T) {
	t.Parallel()
	fake := newFakeClock()
	c := fakeCodec(fake)
	pc := startConvWith(t, c, fake)

	pc.send("hello")
	fake.BlockUntil(1)
	fake.Advance(time.Second)

	assert.Equal(t, harness.TurnStarted, pc.turn().Kind)
	end := pc.turn()
	require.Equal(t, harness.TurnEnded, end.Kind)
	assert.Equal(t, harness.TurnFailed, end.Outcome)
	assert.Contains(t, end.Text, "did not answer")
	assert.Contains(t, end.Text, "1s", "the bound is in the error")

	c.mu.Lock()
	assert.Empty(t, c.prompts, "the timed-out prompt is removed")
	c.mu.Unlock()

	// Nothing is left for a graceful Stop to wait on.
	stop := stopping(pc)
	pc.p.Closed()
	pc.p.Exit()
	require.NoError(t, <-stop)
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
	assert.Equal(t, "hello", <-answered, "the answered seam runs after the timer is cleared")
	assert.Zero(t, fake.Waiters(), "the answer stops the timer")
	c.mu.Lock()
	assert.Empty(t, c.prompts, "the answered prompt is removed")
	c.mu.Unlock()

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
	answered := make(chan string, 2)
	c.answered = func(text, _ string) { answered <- text }
	pc := startConvWith(t, c, fake)

	old := pc.send("one")
	fake.BlockUntil(1)
	fake.Advance(time.Second)
	assert.Equal(t, harness.TurnStarted, pc.turn().Kind)
	end := pc.turn()
	require.Equal(t, harness.TurnEnded, end.Kind)
	require.Equal(t, harness.TurnFailed, end.Outcome)

	// A late failure would fail a turn or call answered if the old id were
	// still a prompt; neither happens.
	next := pc.send("two")
	pc.answer(old, `"success":false,"error":"late"`)
	pc.answer(next, started)
	pc.p.Write(agentStart, text("done"), settled)

	assert.Equal(t, harness.TurnStarted, pc.turn().Kind)
	assert.Equal(t, "done", pc.turn().Text)
	end = pc.turn()
	require.Equal(t, harness.TurnEnded, end.Kind)
	assert.Equal(t, harness.TurnCompleted, end.Outcome)
	assert.Equal(t, "two", <-answered, "only the live prompt's answer was reported")
}

// A steer is a prompt too: if pi never answers it mid-run, the running turn
// fails instead of hanging.
func TestAnUnansweredSteerFailsTheRunningTurn(t *testing.T) {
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
	end := pc.turn()
	require.Equal(t, harness.TurnEnded, end.Kind)
	assert.Equal(t, harness.TurnFailed, end.Outcome)
	assert.Contains(t, end.Text, "did not answer")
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

	emitted := make(chan []harness.Event, 1)
	w := rpcdriver.NewWire(&bytes.Buffer{})
	w.Observe(&rpcdriver.Observer{Emit: func(evs []harness.Event) { emitted <- evs }})
	c.Restored(w)
	fake.BlockUntil(1)
	fake.Advance(time.Second)

	evs := <-emitted
	require.Len(t, evs, 1, "the turn end alone: no TurnStarted for a turn that may already be over")
	assert.Equal(t, harness.TurnEnded, evs[0].Kind)
	assert.Equal(t, harness.TurnFailed, evs[0].Outcome)
	assert.Contains(t, evs[0].Text, "did not answer")
}

// A timed-out prompt reports the turn end alone: no TurnStarted, so a steer
// whose run already settled cannot announce a phantom failed turn.
func TestATimedOutPromptReportsOnlyTheTurnEnd(t *testing.T) {
	t.Parallel()
	fake := newFakeClock()
	c := fakeCodec(fake)
	emitted := make(chan []harness.Event, 1)
	w := rpcdriver.NewWire(&bytes.Buffer{})
	w.Observe(&rpcdriver.Observer{Emit: func(evs []harness.Event) { emitted <- evs }})
	require.NoError(t, c.Send(t.Context(), w, &harness.Message{Text: "steer"}, false))
	fake.BlockUntil(1)
	fake.Advance(time.Second)

	evs := <-emitted
	require.Len(t, evs, 1)
	assert.Equal(t, harness.TurnEnded, evs[0].Kind)
	assert.Equal(t, harness.TurnFailed, evs[0].Outcome)
}

// A timeout racing a handoff leaves the prompt for the adopter to carry: the
// codec's state change and its events only apply with the session, never if
// it is already let go of.
func TestATimeoutAfterHandoffLeavesThePromptToCarry(t *testing.T) {
	t.Parallel()
	fake := newFakeClock()
	c := fakeCodec(fake)
	var sent bytes.Buffer
	w := rpcdriver.NewWire(&sent)
	// A wire whose conversation is already detached: EmitStep's action must
	// not run, or the prompt would vanish from Snapshot without its turn
	// end ever reaching the old conversation.
	skipped := make(chan struct{}, 1)
	w.Observe(&rpcdriver.Observer{EmitStep: func(func() []harness.Event) { skipped <- struct{}{} }})
	require.NoError(t, c.Send(t.Context(), w, &harness.Message{Text: "carried"}, false))
	fake.BlockUntil(1)
	fake.Advance(time.Second)
	<-skipped // the watcher reached the step, and it refused to run the action

	c.mu.Lock()
	assert.Len(t, c.prompts, 1, "the prompt stays for the handoff to snapshot")
	c.mu.Unlock()
}
