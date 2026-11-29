package agentfsm

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"sync"
	"testing"

	"github.com/lowaa/go-fsm"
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

type move struct{ from, to state.AgentState }

func (m move) String() string { return fmt.Sprintf("%s -> %s", m.from, m.to) }

// madeMoves explores the machine as fsmtest.Exhaust does, from a start and
// from a restore into each recorded state (a daemon restart), and returns
// every Activity move a microstep made. It is computed once: the tests
// below only read it.
var exploredMoves = sync.OnceValues(func() (map[move]bool, error) {
	def, err := NewDefinition()
	if err != nil {
		return nil, err
	}
	return exploreMoves(def)
})

func madeMoves(t *testing.T) map[move]bool {
	t.Helper()
	made, err := exploredMoves()
	require.NoError(t, err)
	return made
}

type explored struct {
	snap *fsm.Snapshot[State]
	ctx  *agentCtx
}

func exploreMoves(def *Definition) (map[move]bool, error) {
	made := map[move]bool{}
	hook := func(_ context.Context, c *fsm.Commit[State, Event, *agentCtx]) error {
		from, okFrom := def.LeafIn(c.From, Activity)
		to, okTo := def.LeafIn(c.To, Activity)
		if okFrom && okTo && from != to {
			made[move{persisted[from], persisted[to]}] = true
		}
		return nil
	}
	seen := map[string]bool{}
	var queue []explored
	push := func(m *machine) {
		snap := m.Snapshot()
		leaves := make([]string, len(snap.Leaves))
		for i, s := range snap.Leaves {
			leaves[i] = s.String()
		}
		sort.Strings(leaves)
		k := fmt.Sprint(leaves, ctxKey(m.Context()))
		if !seen[k] {
			seen[k] = true
			queue = append(queue, explored{snap: snap, ctx: m.Context().Clone()})
		}
	}
	m := def.New(newCtx(), nil)
	if _, err := m.Start(context.Background(), Spawned{now()}); err != nil {
		return nil, err
	}
	push(m)
	for s := range persisted {
		snap, err := def.Complete(&fsm.Snapshot[State]{Leaves: []State{s}})
		if err != nil {
			return nil, err
		}
		m, err := def.Restore(newCtx(), snap, nil)
		if err != nil {
			return nil, err
		}
		push(m)
	}
	for len(queue) > 0 {
		it := queue[0]
		queue = queue[1:]
		for _, ev := range append(staticEvents(), genEvents(it.ctx)...) {
			m, err := def.Restore(it.ctx.Clone(), it.snap, nil)
			if err != nil {
				return nil, err
			}
			m.OnCommit(hook)
			res, err := m.Fire(context.Background(), ev)
			if err != nil {
				return nil, fmt.Errorf("%T in %v: %w", ev, it.snap.Leaves, err)
			}
			if err := invariants(def, it.ctx, it.snap, m, ev, res.Effects); err != nil {
				return nil, fmt.Errorf("%T in %v: %w", ev, it.snap.Leaves, err)
			}
			push(m)
		}
	}
	return made, nil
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
