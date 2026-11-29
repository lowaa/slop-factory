package agents

import (
	"slices"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// The groups the transition table is written in.
var (
	// busy is an agent in a turn: refining while its ticket is being
	// prepared, working once it is open.
	busy = []state.AgentState{state.StateRefining, state.StateWorking}
	// between is an agent between turns, waiting on someone or something,
	// or stalled.
	between = []state.AgentState{state.StateIdle, state.StateWaitingUser, state.StateDiscussion, state.StateWaitingMerge, state.StateStalled}
	// dead is an agent whose harness exited, until it is resumed.
	dead = []state.AgentState{state.StateExited, state.StateCrashed}
	// ends is an agent's last state.
	ends = []state.AgentState{state.StateReleased, state.StateDone}
)

// transitions is every move an agent's state may make. Staying in the
// state it has is not a move, and is always allowed.
//
//   - starting is entered only by a start (a new agent is created in it) and
//     by a hand-back resuming the conversation a person had.
//   - attached is reached from any live state with a conversation, and left
//     for the resumed conversation (starting), the joined session's own
//     state (busy or idle), a crash, or an end.
//   - a dead agent is only resumed (idle, told why) or ended.
//   - an ended agent never moves again.
var transitions = map[state.AgentState][]state.AgentState{
	state.StateStarting: join(busy, between, []state.AgentState{state.StateAttached}, dead, ends),
	state.StateAttached: join([]state.AgentState{state.StateStarting}, busy, []state.AgentState{state.StateIdle}, dead, ends),
	state.StateExited:   join([]state.AgentState{state.StateIdle}, ends),
	state.StateCrashed:  join([]state.AgentState{state.StateIdle}, ends),
	state.StateReleased: nil,
	state.StateDone:     nil,
}

func init() {
	live := join(busy, between, []state.AgentState{state.StateAttached}, dead, ends)
	for _, s := range join(busy, between) {
		transitions[s] = live
	}
}

func join(groups ...[]state.AgentState) []state.AgentState {
	var out []state.AgentState
	for _, g := range groups {
		out = append(out, g...)
	}
	return out
}

// canMove reports whether an agent may move from one state to the other.
func canMove(from, to state.AgentState) bool {
	next, known := transitions[from]
	return known && to.Valid() && (from == to || slices.Contains(next, to))
}
