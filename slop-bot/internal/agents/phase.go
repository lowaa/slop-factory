package agents

import "slices"

// lifePhase is where a runner is in its life, beside its agent state (what
// the agent is doing, which state.db records): whether it is running as
// usual, or being taken over, finished, parked, drained or ended. Each is
// one runner field moved by the table below, where they were once five
// flags that any caller could set.
type lifePhase int

const (
	// live is running as usual.
	live lifePhase = iota
	// attaching is a person's attach stopping the conversation: the turn's
	// end mustn't start another, and the exit isn't a crash.
	attaching
	// finishing is the agent's own done being carried out: the ticket's
	// move to done is its, not a person's, so a sync leaves it be.
	finishing
	// parking is the agent being stopped to free a process: it takes no
	// slot, and a message for it queues it to be resumed.
	parking
	// draining is a daemon stop under way: no new turn starts, and an exit
	// is expected, not a crash.
	draining
	// ending is the agent being finished for good, so it is ended once.
	ending
)

var lifePhaseNames = [...]string{"live", "attaching", "finishing", "parking", "draining", "ending"}

func (p lifePhase) String() string { return lifePhaseNames[p] }

// lifeMoves is every move a runner's life may make.
//
//   - an attach, a done, or a park begins only from live, and goes back to
//     it when it is given up;
//   - a drain overtakes anything but an end, and an end overtakes anything;
//   - a drained or ended runner never runs again: its conversation is
//     resumed, if at all, by a runner of its own.
var lifeMoves = map[lifePhase][]lifePhase{
	live:      {attaching, finishing, parking, draining, ending},
	attaching: {live, draining, ending},
	finishing: {live, draining, ending},
	parking:   {live, draining, ending},
	draining:  {ending},
	ending:    nil,
}

func canEnter(from, to lifePhase) bool {
	return from == to || slices.Contains(lifeMoves[from], to)
}

// stopping reports whether the runner's process is on its way out, so its
// exit is expected and its turn's end starts nothing.
func (p lifePhase) stopping() bool { return p == parking || p == draining || p == ending }

// quiet reports whether a turn's end must start nothing new.
func (p lifePhase) quiet() bool { return p.stopping() || p == attaching }

// turnPhase is where a runner is in a turn.
type turnPhase int

const (
	// noTurn: between turns, the agent holds no slot unless it carries
	// one.
	noTurn turnPhase = iota
	// turning: in a turn, or about to be (a slot was taken for one), so it
	// is counted in its pool.
	turning
	// settling: a turn's end being acted on. What follows (a delivery, a
	// nudge) isn't visible until it is done, so it mustn't be parked.
	settling
)
