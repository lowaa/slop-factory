package agents

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

var allStates = []state.AgentState{
	state.StateStarting, state.StateRefining, state.StateWorking, state.StateIdle, state.StateWaitingUser,
	state.StateDiscussion, state.StateWaitingMerge, state.StateAttached, state.StateReleased, state.StateDone,
	state.StateStalled, state.StateExited, state.StateCrashed,
}

func TestEveryStateHasItsMoves(t *testing.T) {
	t.Parallel()
	for _, s := range allStates {
		_, ok := transitions[s]
		assert.True(t, ok, "%s", s)
		assert.True(t, canMove(s, s), "staying in %s isn't a move", s)
	}
	assert.Len(t, transitions, len(allStates))
	assert.False(t, canMove("nonsense", state.StateIdle))
	assert.False(t, canMove(state.StateIdle, "nonsense"))
}

// The moves the manager makes, each from the states its caller can find
// the agent in.
func TestTheMovesTheManagerMakesAreAllowed(t *testing.T) {
	t.Parallel()
	for _, m := range []struct{ from, to []state.AgentState }{
		// A turn starting, or a stalled agent showing life.
		{join([]state.AgentState{state.StateStarting}, between), busy},
		// A turn's end settling, a nudge, a stall, a message waiting for a
		// slot, a person in the session.
		{join([]state.AgentState{state.StateStarting}, busy, between), between},
		// An attach, and an attach let go of.
		{join([]state.AgentState{state.StateStarting}, busy, between), []state.AgentState{state.StateAttached, state.StateReleased}},
		// A hand-back: resumed, rejoined, failed.
		{[]state.AgentState{state.StateAttached}, join([]state.AgentState{state.StateStarting, state.StateIdle, state.StateCrashed}, busy)},
		// A harness exiting, then resumed.
		{join([]state.AgentState{state.StateStarting}, busy, between), dead},
		{dead, []state.AgentState{state.StateIdle}},
		// The end, from wherever.
		{join([]state.AgentState{state.StateStarting, state.StateAttached}, busy, between, dead), ends},
	} {
		for _, from := range m.from {
			for _, to := range m.to {
				assert.True(t, canMove(from, to), "%s -> %s", from, to)
			}
		}
	}
}

func TestTheMovesNoAgentMakes(t *testing.T) {
	t.Parallel()
	for _, s := range allStates {
		for _, end := range ends {
			if s != end {
				assert.False(t, canMove(end, s), "an ended agent never moves: %s -> %s", end, s)
			}
		}
		if s != state.StateAttached && s != state.StateStarting {
			assert.False(t, canMove(s, state.StateStarting), "only a start or a hand-back starts: %s", s)
		}
	}
	for _, d := range dead {
		for _, to := range join(busy, between[1:], []state.AgentState{state.StateAttached, state.StateStarting}) {
			assert.False(t, canMove(d, to), "a dead agent is only resumed or ended: %s -> %s", d, to)
		}
	}
	for _, to := range join(between[1:]) {
		assert.False(t, canMove(state.StateAttached, to), "a hand-back resumes or rejoins: attached -> %s", to)
	}
}

// heldStates holds the first state move's record until release is closed,
// closing entered as it starts.
type heldStates struct {
	agentStates
	once             sync.Once
	entered, release chan struct{}
}

func (h *heldStates) SetState(ctx context.Context, tr *state.Transition) (bool, error) {
	h.once.Do(func() {
		close(h.entered)
		<-h.release
	})
	return h.agentStates.SetState(ctx, tr)
}

// A move is recorded before memory makes it: while state.db's write is in
// flight, the runner is where it was, so a move racing it can't leave the
// two apart. (A write that fails still moves memory, and is written again.)
func TestAMoveIsMadeInMemoryOnlyOnceRecorded(t *testing.T) {
	t.Parallel()
	r := storedRunner(t)
	held := &heldStates{agentStates: r.m.states, entered: make(chan struct{}), release: make(chan struct{})}
	r.m.states = held
	moved := make(chan bool, 1)
	go func() { moved <- r.setStateIf(context.Background(), notAttached, state.StateIdle, "nudged") }()

	<-held.entered
	assert.Equal(t, state.StateWorking, r.state(), "not moved while its record is pending")
	close(held.release)
	require.True(t, <-moved)
	assert.Equal(t, state.StateIdle, r.state())
	rec, err := r.m.opts.State.Agents.Get(context.Background(), r.id)
	require.NoError(t, err)
	assert.Equal(t, state.StateIdle, rec.State)
}

// A move the table forbids is refused: neither recorded nor made.
func TestAForbiddenMoveIsRefused(t *testing.T) {
	t.Parallel()
	r := storedRunner(t)
	r.st = state.StateCrashed

	assert.False(t, r.setStateIf(context.Background(), notAttached, state.StateWaitingUser, "asked the user"))

	assert.Equal(t, state.StateCrashed, r.state())
	rec, err := r.m.opts.State.Agents.Get(context.Background(), r.id)
	require.NoError(t, err)
	assert.Equal(t, state.StateWorking, rec.State, "nothing recorded")
}

// An old runner's failed record, written again after a newer runner has
// moved the agent on (a recovery, a hand-back), doesn't put the agent back:
// it is written only over the state this runner last recorded.
func TestAnOldRunnersRewriteDoesntUndoANewerOnesMove(t *testing.T) {
	t.Parallel()
	r := storedRunner(t)
	ctx := context.Background()
	r.st, r.dirty, r.recorded = state.StateExited, true, state.StateWorking
	_, err := r.m.opts.State.Agents.SetState(ctx, &state.Transition{Agent: r.id, To: state.StateIdle, Reason: "the newer runner"})
	require.NoError(t, err)

	assert.True(t, r.flushRecord(ctx), "nothing left to write")

	rec, err := r.m.opts.State.Agents.Get(ctx, r.id)
	require.NoError(t, err)
	assert.Equal(t, state.StateIdle, rec.State)
	assert.False(t, r.isDirty())
}
