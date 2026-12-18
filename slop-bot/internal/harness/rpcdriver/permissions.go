package rpcdriver

import (
	"context"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

// Permissions is a codec whose harness asks for permission mid-turn
// (harness.PermissionAsked), and waits on the answer. The conversation
// runs its calls and Decode one at a time, each with the delivery of what
// it returns, so an answer's PermissionClosed is queued before anything
// the harness does after reading the answer.
type Permissions interface {
	// Answer writes the answer to the pending request a.ID and returns its
	// PermissionClosed, or harness.ErrNoRequest if it isn't pending.
	Answer(w *Wire, a *harness.PermissionAnswer) ([]harness.Event, error)
	// DenyAll denies every pending request, giving the agent reason, and
	// returns their PermissionClosed. A write that fails (the harness has
	// gone) still closes the request.
	DenyAll(w *Wire, reason string) []harness.Event
	// Pending are the ids of the requests awaiting an answer.
	Pending() []string
}

// Reasons the driver denies a request nobody answered.
const (
	// stopping is a Stop's: unanswered, the request would hold the turn a
	// graceful Stop waits on for ever.
	stopping = "slop-bot stopped this session before anyone answered"
	// gone is the exit's: the request went with the process.
	gone = "the session ended before anyone answered"
)

// AnswerPermission implements harness.Permitter: harness.ErrNoRequest from
// a codec that asks for none.
func (c *Conversation) AnswerPermission(_ context.Context, a *harness.PermissionAnswer) error {
	p := c.perms
	if p == nil {
		return harness.ErrNoRequest
	}
	err := harness.ErrStopping
	c.permitted(func() []harness.Event {
		if c.detached {
			return nil // the next daemon's to answer
		}
		var evs []harness.Event
		evs, err = p.Answer(c.wire, a)
		return evs
	})
	return err
}

// denyAll denies whatever is pending, for reason.
func (c *Conversation) denyAll(reason string) {
	if p := c.perms; p != nil {
		c.permitted(func() []harness.Event {
			if c.detached {
				return nil
			}
			return p.DenyAll(c.wire, reason)
		})
	}
}

// denyStopping denies what a line left pending once a Stop has begun: its
// own DenyAll came before the request, which a graceful Stop would
// otherwise wait on for ever. permMu is held.
func (c *Conversation) denyStopping() (resend bool) {
	c.mu.Lock()
	stopped := c.turns.Stopping()
	c.mu.Unlock()
	if !stopped || c.perms == nil {
		return false
	}
	return c.deliver(c.perms.DenyAll(c.wire, stopping))
}

// permitted runs a Permissions call and delivers its events under permMu,
// then resends what they leave held, outside it, as dispatch does.
func (c *Conversation) permitted(call func() []harness.Event) {
	c.permMu.Lock()
	resend := c.deliver(call())
	c.permMu.Unlock()
	if resend {
		c.resend()
	}
}
