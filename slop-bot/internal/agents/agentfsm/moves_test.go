package agentfsm

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// The cases of agents' transitions_test.go and transitions_internal_test.go,
// against the machine: every move canMove allows that the manager makes is
// one the machine makes, and every move it refuses is one the machine never
// makes. canMove's table is ported here as it is on main
// (internal/agents/transitions.go), so the two can be compared until it
// goes.

var (
	busyStates    = []state.AgentState{state.StateRefining, state.StateWorking}
	betweenStates = []state.AgentState{state.StateIdle, state.StateWaitingUser, state.StateDiscussion, state.StateWaitingMerge, state.StateStalled}
	deadStates    = []state.AgentState{state.StateExited, state.StateCrashed}
	endStates     = []state.AgentState{state.StateReleased, state.StateDone}
	allStates     = []state.AgentState{
		state.StateStarting, state.StateRefining, state.StateWorking, state.StateIdle, state.StateWaitingUser,
		state.StateDiscussion, state.StateWaitingMerge, state.StateAttached, state.StateReleased, state.StateDone,
		state.StateStalled, state.StateExited, state.StateCrashed,
	}
)

func join(groups ...[]state.AgentState) []state.AgentState {
	var out []state.AgentState
	for _, g := range groups {
		out = append(out, g...)
	}
	return out
}

func one(s state.AgentState) []state.AgentState { return []state.AgentState{s} }

// legacyMoves is transitions.go's table.
var legacyMoves = func() map[state.AgentState][]state.AgentState {
	live := join(busyStates, betweenStates, one(state.StateAttached), deadStates, endStates)
	moves := map[state.AgentState][]state.AgentState{
		state.StateStarting: live,
		state.StateAttached: join(one(state.StateStarting), busyStates, one(state.StateIdle), deadStates, endStates),
		state.StateExited:   join(one(state.StateIdle), endStates),
		state.StateCrashed:  join(one(state.StateIdle), endStates),
		state.StateReleased: nil,
		state.StateDone:     nil,
	}
	for _, s := range join(busyStates, betweenStates) {
		moves[s] = live
	}
	return moves
}()

func canMove(from, to state.AgentState) bool {
	next, known := legacyMoves[from]
	return known && to.Valid() && (from == to || slices.Contains(next, to))
}

func madeMoves(t *testing.T) map[move]bool {
	t.Helper()
	return explored(t).moves
}

func TestEveryStateHasItsMoves(t *testing.T) {
	t.Parallel()
	for _, s := range allStates {
		leaf, ok := FromAgentState(s)
		require.True(t, ok, "%s", s)
		back, ok := ToAgentState(leaf)
		require.True(t, ok)
		assert.Equal(t, s, back)
		_, known := legacyMoves[s]
		assert.True(t, known, "%s", s)
	}
	assert.Len(t, persisted, len(allStates))
	_, ok := FromAgentState("nonsense")
	assert.False(t, ok)
	for s := State(1); s < stateEnd; s++ {
		_, isLeaf := persisted[s]
		_, ok := ToAgentState(s)
		assert.Equal(t, isLeaf, ok, "%v", s)
	}
}

// The moves the manager makes, each from the states its caller can find
// the agent in (internal/agents' TestTheMovesTheManagerMakesAreAllowed), are made by the
// machine.
func TestTheMovesTheManagerMakesAreMade(t *testing.T) {
	t.Parallel()
	made := madeMoves(t)
	for _, m := range []struct{ from, to []state.AgentState }{
		// A turn starting, or a stalled agent showing life.
		{join(one(state.StateStarting), betweenStates), busyStates},
		// A turn's end settling, a nudge, a stall, a message waiting for a
		// slot, a person in the session.
		{join(one(state.StateStarting), busyStates, betweenStates), betweenStates},
		// An attach, and an attach let go of.
		{join(one(state.StateStarting), busyStates, betweenStates), one(state.StateAttached)},
		{join(one(state.StateStarting), busyStates, betweenStates), one(state.StateReleased)},
		// A hand-back: resumed, rejoined, failed.
		{one(state.StateAttached), join(one(state.StateStarting), one(state.StateIdle), one(state.StateCrashed), busyStates)},
		// A harness exiting, then resumed.
		{join(one(state.StateStarting), busyStates, betweenStates), deadStates},
		{deadStates, one(state.StateIdle)},
		// The end, from wherever.
		{join(one(state.StateStarting), one(state.StateAttached), busyStates, betweenStates, deadStates), endStates},
	} {
		for _, from := range m.from {
			for _, to := range m.to {
				if from == to {
					continue
				}
				assert.True(t, canMove(from, to), "the table allows %s -> %s", from, to)
				assert.True(t, made[move{from, to}], "the machine makes %s -> %s", from, to)
			}
		}
	}
}

// The moves no agent makes (internal/agents' TestTheMovesNoAgentMakes, and every other move
// the table refuses) the machine never makes either.
func TestTheMovesNoAgentMakesAreNeverMade(t *testing.T) {
	t.Parallel()
	made := madeMoves(t)
	for _, from := range allStates {
		for _, to := range allStates {
			if from != to && !canMove(from, to) {
				assert.False(t, made[move{from, to}], "the table refuses %s -> %s, and the machine made it", from, to)
			}
		}
	}
	// The cases that test spells out, so they stay visible.
	for _, end := range endStates {
		for _, s := range allStates {
			assert.False(t, made[move{end, s}], "an ended agent never moves: %s -> %s", end, s)
		}
	}
	for _, s := range allStates {
		if s != state.StateAttached {
			assert.False(t, made[move{s, state.StateStarting}], "only a hand-back starts: %s", s)
		}
	}
	for _, d := range deadStates {
		for _, to := range join(busyStates, betweenStates[1:], one(state.StateAttached), one(state.StateStarting)) {
			assert.False(t, made[move{d, to}], "a dead agent is only resumed or ended: %s -> %s", d, to)
		}
	}
	for _, to := range betweenStates[1:] {
		assert.False(t, made[move{state.StateAttached, to}], "a hand-back resumes or rejoins: attached -> %s", to)
	}
}

// What the table allows and the machine never does is listed, so a change
// to either shows here. The table is looser than what the manager does.
func TestTheMovesTheTableAllowsButNoneMakes(t *testing.T) {
	t.Parallel()
	made := madeMoves(t)
	var unused []string
	for _, from := range allStates {
		for _, to := range allStates {
			if from != to && canMove(from, to) && !made[move{from, to}] {
				unused = append(unused, move{from, to}.String())
			}
		}
	}
	assert.ElementsMatch(t, []string{
		// A joined session the person quits stays attached, and its
		// hand-back resumes it; a handed-over one has no harness to exit.
		"attached -> exited",
	}, unused)
}
