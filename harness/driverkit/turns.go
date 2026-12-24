package driverkit

import "github.com/lowaa/slop-factory/harness"

// Turns is a conversation's turn bracket and lifecycle, as
// harness.Conversation promises them: at most one turn runs, a TurnStarted
// goes out once per turn and a TurnEnded only for a turn that started, a
// Stop waits for the running turn to settle, and from a Stop's start, or the
// exit, Send and Interrupt are refused.
//
// A turn can run before it is announced: a driver opens one when it hands
// the harness a message, as the harness's own turn start is still on its
// way, and a graceful Stop landing in between would otherwise see no turn
// and end the session over it.
//
// Turns has no lock of its own: its owner's guards it, and every method is
// called with that lock held. A driver changes the turns together with
// state of its own (the events it queues, the messages it holds) in one
// step, which a lock inside Turns would split.
type Turns struct {
	running   bool
	announced bool
	// started counts announced turns, so a driver that opened a turn can
	// tell whether the harness's start for it has come (and maybe gone).
	started uint64
	// fed says a message went into the running turn, or opened it: a turn
	// that has had one is the agent's, not one to forget (Forget).
	fed bool
	// settled is closed while no turn runs, and replaced as one opens, so a
	// Stop can wait for "not in a turn" without polling.
	settled  chan struct{}
	stopping bool
	gone     bool
}

// NewTurns starts with no turn running.
func NewTurns() *Turns {
	t := &Turns{settled: make(chan struct{})}
	close(t.settled)
	return t
}

// Running says a turn is running, announced or not.
func (t *Turns) Running() bool { return t.running }

// Announced says the running turn's TurnStarted went out.
func (t *Turns) Announced() bool { return t.announced }

// Started is how many turns have been announced.
func (t *Turns) Started() uint64 { return t.started }

// Settled is closed once the turn running when it was called ends, or
// already, with none running. A turn can follow without the caller's doing
// (a message the harness held), so a waiter checks Running again.
func (t *Turns) Settled() <-chan struct{} { return t.settled }

// Open marks a turn running without announcing it.
func (t *Turns) Open() {
	if !t.running {
		t.running = true
		t.settled = make(chan struct{})
	}
}

// Feed opens a turn if none runs, and marks it as having had a message.
func (t *Turns) Feed() {
	t.Open()
	t.fed = true
}

// Forget ends the running turn if it is announced and no message went into
// it, reporting whether it did: the consumer saw nothing of it, and the
// harness reported a turn start for something that wasn't one. The caller
// queues its TurnEnded (harness.TurnForgotten) in the same step. A Stop
// under way doesn't refuse it: its wait for the turn to settle would
// otherwise wait on a turn that never ends.
func (t *Turns) Forget() bool {
	if !t.running || !t.announced || t.fed || t.gone {
		return false
	}
	t.End()
	return true
}

// Announce marks the running turn announced, opening one if none runs. It
// reports false when the turn was announced already: the caller drops its
// TurnStarted.
func (t *Turns) Announce() bool {
	if t.announced {
		return false
	}
	t.Open()
	t.announced = true
	t.started++
	return true
}

// End ends the running turn. ended says one was running: without one, the
// caller drops its TurnEnded. announced says its TurnStarted went out: a
// turn that ends unannounced either ends quietly or gets its TurnStarted
// now, as the driver's protocol decides.
func (t *Turns) End() (ended, announced bool) {
	if !t.running {
		return false, false
	}
	announced = t.announced
	t.running, t.announced, t.fed = false, false, false
	close(t.settled)
	return true, announced
}

// BeginStop refuses Send and Interrupt from now on (Refusal), so nothing
// reaches a session about to lose it.
func (t *Turns) BeginStop() { t.stopping = true }

// Stopping says a Stop has begun and not been cancelled.
func (t *Turns) Stopping() bool { return t.stopping }

// CancelStop takes Send and Interrupt again, after a Stop gave up and left
// the session running.
func (t *Turns) CancelStop() { t.stopping = false }

// Exit ends any turn, without a TurnEnded (the Exited event says it), and
// refuses everything from now on. The caller queues its Exited in the same
// step: a consumer that reads Exited and calls Send at once then gets
// harness.ErrExited, never a write to a session that has gone.
func (t *Turns) Exit() {
	t.End()
	t.gone = true
}

// Gone says Exit was called.
func (t *Turns) Gone() bool { return t.gone }

// Refusal is why Send and Interrupt are refused, or nil: the session has
// exited (harness.ErrExited), or a Stop has begun (harness.ErrStopping).
func (t *Turns) Refusal() error {
	if t.gone {
		return harness.ErrExited
	}
	if t.stopping {
		return harness.ErrStopping
	}
	return nil
}
