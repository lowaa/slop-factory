package agents

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/go-statechart"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/transcript"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentstore"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// runningAgent is an idle agent of a bare manager over a real state.db,
// its actor running on a fake clock.
func runningAgent(t *testing.T) (*agent, *clock.Fake) {
	t.Helper()
	return runningAgentLogging(t, slog.New(slog.DiscardHandler))
}

// runningAgentLogging is runningAgent logging to logger.
func runningAgentLogging(t *testing.T, logger *slog.Logger) (*agent, *clock.Fake) {
	t.Helper()
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC))
	m := bareManager(t, 4)
	m.opts.Logger = logger
	m.opts.Clock = clk
	m.opts.State = openState(t, clk)
	m.wire()
	_, err := m.opts.State.Agents.Create(ctx, &state.NewAgent{
		ID: "a1", Ticket: "T-1", Harness: "claude-code", Driver: "rpc", Pool: state.PoolNormal,
		State: state.StateIdle, Reason: "test", TokenHash: strings.Repeat("0", 64),
	})
	require.NoError(t, err)
	a, err := m.newAgent(&agentArgs{
		id: "a1", ticket: "T-1", harness: "claude-code", pool: state.PoolNormal,
		recorded: agentfsm.Persisted{State: state.StateIdle}, leaves: []agentfsm.State{agentfsm.Idle},
	})
	require.NoError(t, err)
	a.run()
	t.Cleanup(func() { _ = a.actor.Close(ctx) })
	return a, clk
}

// onActor runs f on a's actor, with its work, as an effect is, and waits
// for it.
func (a *agent) onActor(t *testing.T, f func(ctx context.Context, w *agentWork)) {
	t.Helper()
	ran := make(chan struct{})
	require.NoError(t, a.actor.Inspect(context.Background(), func(statechart.View[agentfsm.State], *agentfsm.Ctx) {
		a.onPostStep = func(ctx context.Context, w *agentWork) {
			defer close(ran)
			f(ctx, w)
		}
	}))
	a.post(agentfsm.Tell{When: a.now()}) // any event: its AfterEvent runs it
	<-ran
}

// owes is a.owes, asked on the actor.
func (a *agent) owesNow(t *testing.T) bool {
	t.Helper()
	var owes bool
	require.NoError(t, a.actor.Inspect(context.Background(), func(statechart.View[agentfsm.State], *agentfsm.Ctx) { owes = a.owes() }))
	return owes
}

// A retry from the start (a delivery's read, which failed a moment ago) is
// tried after the backoff, never at once, and the machine always hears
// when it has landed.
func TestARetryFromTheStartWaitsItsBackoffAndIsHeard(t *testing.T) {
	t.Parallel()
	a, clk := runningAgent(t)
	var tries atomic.Int32
	heard := make(chan struct{})
	op := &owed{what: "reading", later: true, do: func(context.Context) error {
		tries.Add(1)
		return nil
	}, then: func() agentfsm.Event {
		close(heard)
		return agentfsm.Tell{When: a.now()}
	}}

	a.onActor(t, func(ctx context.Context, w *agentWork) { a.owe(ctx, w, op) })
	assert.Zero(t, tries.Load(), "not tried at once")
	assert.True(t, a.owesNow(t))

	clk.BlockUntil(1)
	clk.Advance(agentstore.DefaultBackoff.First)
	<-heard
	assert.Equal(t, int32(1), tries.Load())
}

// Writes owed land in the order the machine asked for them: one handed to
// the outbox (an end's record) waits behind one owed already, and lands
// after it.
func TestOwedWritesLandInOrder(t *testing.T) {
	t.Parallel()
	a, clk := runningAgent(t)
	var (
		mu     sync.Mutex
		landed []string
		down   atomic.Bool
	)
	down.Store(true)
	second := make(chan struct{})
	write := func(name string, fails *atomic.Bool) *owed {
		return &owed{what: name, do: func(context.Context) error {
			if fails != nil && fails.Load() {
				return errors.New("down")
			}
			mu.Lock()
			defer mu.Unlock()
			landed = append(landed, name)
			if name == "second" {
				close(second)
			}
			return nil
		}}
	}

	a.onActor(t, func(ctx context.Context, w *agentWork) {
		a.owe(ctx, w, write("first", &down))
		a.hand(write("second", nil))
		a.takeHanded(ctx, w)
	})
	mu.Lock()
	assert.Empty(t, landed, "the second waits behind the first")
	mu.Unlock()

	down.Store(false)
	clk.BlockUntil(1)
	clk.Advance(agentstore.DefaultBackoff.First)
	<-second
	assert.False(t, a.owesNow(t))
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"first", "second"}, landed)
}

// A write refused for good (the agent ended, or is gone) is settled, not
// owed: no retry would get through, and an ended agent's actor stops only
// once it owes nothing.
func TestAWriteRefusedForGoodIsntOwed(t *testing.T) {
	t.Parallel()
	a, _ := runningAgent(t)
	var tries atomic.Int32
	op := &owed{what: "marking parked", do: func(context.Context) error {
		tries.Add(1)
		return state.ErrEnded
	}}
	a.onActor(t, func(ctx context.Context, w *agentWork) { a.owe(ctx, w, op) })
	assert.False(t, a.owesNow(t))
	assert.Equal(t, int32(1), tries.Load())
}

// heldRetain is a transcript store whose Retain waits, once entered, for
// the test.
type heldRetain struct {
	entered, release chan struct{}
}

func (h *heldRetain) Retain(context.Context, *state.Agent) error {
	close(h.entered)
	<-h.release
	return nil
}

// Read reads nothing: no test of a held retain starts a handover.
func (h *heldRetain) Read(context.Context, *state.Agent) ([]transcript.Entry, error) {
	return nil, transcript.ErrNotFound
}

// An agent that ends as the daemon stops has its end said, and its actor
// closes, though the drain's close keeps the actor from taking its records
// up: they are flushed as it goes, not waited for on an actor that no
// longer runs anything.
func TestAnEndMeetingTheDrainsCloseIsSaidAndFlushed(t *testing.T) {
	t.Parallel()
	a, _ := runningAgent(t)
	held := &heldRetain{entered: make(chan struct{}), release: make(chan struct{})}
	a.mgr().opts.Transcripts = held
	a.mgr().opts.Harnesses = noHarnesses{}
	a.post(agentfsm.End{When: a.now(), Forced: true, Reason: agentfsm.EndCancelled})
	<-held.entered // the end is saying so

	a.actor.Stop() // the drain's close: from here the actor runs nothing more
	closed := make(chan error, 1)
	go func() { closed <- a.actor.Close(context.Background()) }()
	close(held.release)
	require.NoError(t, <-closed)
	a.flush(context.Background())

	evs, err := a.mgr().opts.State.Events.ReadAfter(context.Background(), 0, 100)
	require.NoError(t, err)
	finished := false
	for _, e := range evs {
		finished = finished || string(e.Type) == string(api.EventFinished)
	}
	assert.True(t, finished, "the end's record, flushed")
}

// What is owed as the daemon stops is tried once more, in order: the first
// that still fails, and those after it, are left undone, not written out of
// order.
func TestAFlushStopsAtTheFirstWriteThatFails(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 1)
	m.opts.Logger = slog.New(slog.DiscardHandler)
	a := &agent{deps: m.agentDeps, id: "a1"}
	var after atomic.Bool
	a.outbox.ops = []*owed{
		{what: "first", do: func(context.Context) error { return errors.New("down") }},
		{what: "second", do: func(context.Context) error { after.Store(true); return nil }},
	}
	a.flushOwed(context.Background())
	assert.False(t, after.Load(), "not past one that failed")
	assert.False(t, a.owes())
}
