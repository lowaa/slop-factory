// Package agentfsm is an agent's state machine as a go-statechart definition:
// three parallel regions, their events, guards and effects. Activity is what
// the agent does or waits on, and is what state.db records; Lifecycle is an
// attach, a finish, a park, a daemon stop or an end under way; Turn is the
// conversation's turn, and the fetch of the facts its end settles on. It is
// pure: the owner runs the effects and posts their outcomes back as events.
package agentfsm

import (
	"fmt"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// State is one of the machine's states. It starts at 1: go-statechart reads the
// zero value as "no parent".
type State int

// The states, in the order of the tree.
const (
	Agent State = iota + 1

	Activity
	Live
	Starting
	Busy
	Refining
	Working
	// AwaitingPermission is a turn held up on its harness asking whether a
	// tool call may run, put to the user as an ask.
	AwaitingPermission
	// BusyChoice picks Refining or Working by the ticket's status.
	BusyChoice
	// BeforeChoice picks the Between leaf a dropped turn goes back to.
	BeforeChoice
	Between
	Idle
	WaitingUser
	Discussion
	WaitingMerge
	// HarnessWait is a turn that failed for want of the harness's API, which
	// slop-bot tries again itself: LimitWait once the plan allows, NetworkWait
	// once its retry is due.
	HarnessWait
	LimitWait
	NetworkWait
	Stalled
	Attached
	Dead
	Exited
	Crashed
	Ended
	Released
	Done

	Lifecycle
	// Overridable is every Lifecycle state a daemon stop overtakes.
	Overridable
	LifeLive
	Attaching
	Finishing
	Parking
	Parked
	Stopping
	Ending
	// EndUnderWay is an end whose work (the worktrees, the records) the
	// owner hasn't finished; Over is that work done.
	EndUnderWay
	Over

	Turn
	NoTurn
	Turning
	Settling

	stateEnd
)

var stateNames = [...]string{
	Agent: "Agent", Activity: "Activity", Live: "Live", Starting: "Starting", Busy: "Busy",
	Refining: "Refining", Working: "Working", AwaitingPermission: "AwaitingPermission", BusyChoice: "BusyChoice", BeforeChoice: "BeforeChoice", Between: "Between", Idle: "Idle",
	WaitingUser: "WaitingUser", Discussion: "Discussion", WaitingMerge: "WaitingMerge", Stalled: "Stalled", HarnessWait: "HarnessWait", LimitWait: "LimitWait", NetworkWait: "NetworkWait",
	Attached: "Attached", Dead: "Dead", Exited: "Exited", Crashed: "Crashed", Ended: "Ended",
	Released: "Released", Done: "Done", Lifecycle: "Lifecycle",
	Overridable: "Overridable", LifeLive: "LifeLive", Attaching: "Attaching", Finishing: "Finishing",
	Parking: "Parking", Parked: "Parked", Stopping: "Stopping", Ending: "Ending", EndUnderWay: "EndUnderWay", Over: "Over", Turn: "Turn",
	NoTurn: "NoTurn", Turning: "Turning", Settling: "Settling",
}

func (s State) String() string {
	if s > 0 && s < stateEnd {
		return stateNames[s]
	}
	return fmt.Sprintf("State(%d)", int(s))
}

// persisted maps each Activity leaf to what state.db records. It is a table,
// never the enum's order, so reordering the states can't change a stored
// value.
var persisted = map[State]state.AgentState{
	Starting:    state.StateStarting,
	Refining:    state.StateRefining,
	Working:     state.StateWorking,
	Idle:        state.StateIdle,
	WaitingUser: state.StateWaitingUser,
	// The user's wording for both: the agent needs their input. A daemon
	// restart restores it as WaitingUser, between turns: its request went
	// with the session (the restart closes its ask and says the turn was
	// cut short).
	AwaitingPermission: state.StateWaitingUser,
	Discussion:         state.StateDiscussion,
	WaitingMerge:       state.StateWaitingMerge,
	Stalled:            state.StateStalled,
	// agent_runs tells these from an ordinary idle: limit_wait, and
	// network_retry_at.
	LimitWait:   state.StateIdle,
	NetworkWait: state.StateIdle,
	Attached:    state.StateAttached,
	Exited:      state.StateExited,
	Crashed:     state.StateCrashed,
	Released:    state.StateReleased,
	Done:        state.StateDone,
}

var fromPersisted = func() map[state.AgentState]State {
	out := make(map[state.AgentState]State, len(persisted))
	for s, a := range persisted {
		if s != AwaitingPermission && s != LimitWait && s != NetworkWait {
			out[a] = s
		}
	}
	return out
}()

// ToAgentState is what state.db records for an Activity leaf. ok is false
// for any other state.
func ToAgentState(s State) (a state.AgentState, ok bool) {
	a, ok = persisted[s]
	return a, ok
}

// FromAgentState is the Activity leaf for a recorded state. ok is false for
// a value state.db shouldn't hold.
func FromAgentState(a state.AgentState) (s State, ok bool) {
	s, ok = fromPersisted[a]
	return s, ok
}
