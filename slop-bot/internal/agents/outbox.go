package agents

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentstore"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// owed is a write (or a read) one of the machine's effects asked for: a
// notice queued, the user told, a record logged. One that fails is never
// dropped: the agent's outbox holds it and tries it again until it lands.
type owed struct {
	what string
	do   func(ctx context.Context) error
	// then, if set, is the event the machine is given once a retry has
	// landed: a notice queued late is delivered by a Tell.
	then func() agentfsm.Event
	// landed, if set, is the event the machine is given once the write
	// lands, at once or on a retry: what it records only once it has.
	landed func() agentfsm.Event
	// later is a retry from the start, never tried at once: what failed
	// a moment ago (a delivery's read) is tried after the backoff, and its
	// then is always given.
	later bool
	// retry tracks this op's failed tries so its log says so once per
	// wait, not on every pass.
	retry retryLog
}

// outbox holds an agent's owed writes that failed, in the order the machine
// asked for them, and tries them again on the actor with a backoff, as the
// store does its record. A write asked for while others are owed waits its
// turn behind them, so a parked mark, or a record, never lands before the
// one it follows. Its ops are the actor's; handed are given it by the
// agent's goroutines, for the actor to take up after their event.
type outbox struct {
	ops   []*owed
	wait  time.Duration
	armed bool

	mu     sync.Mutex
	handed []*owed
}

// owe runs op now, on the actor, unless writes are owed already, which it
// then joins. One that fails is owed, and tried again later.
func (a *agent) owe(ctx context.Context, w *agentWork, op *owed) { a.oweAll(ctx, w, op) }

// oweAll is owe of ops, in order: once one fails, it and those after it are
// owed, untried. It reports whether all of them landed now.
func (a *agent) oweAll(ctx context.Context, w *agentWork, ops ...*owed) bool {
	o := &a.outbox
	for i, op := range ops {
		if len(o.ops) == 0 && !op.later && a.pay(ctx, op) {
			a.postLanded(op)
			continue
		}
		o.ops = append(o.ops, ops[i:]...)
		a.retryOwed(w)
		return false
	}
	return true
}

// hand gives op to the outbox from a goroutine of the agent's (its work):
// the actor takes it up after the event that work returns, or at the end.
func (a *agent) hand(op *owed) {
	o := &a.outbox
	o.mu.Lock()
	defer o.mu.Unlock()
	o.handed = append(o.handed, op)
}

// takeHanded takes up the ops handed to the outbox, on the actor.
func (a *agent) takeHanded(ctx context.Context, w *agentWork) {
	o := &a.outbox
	o.mu.Lock()
	ops := o.handed
	o.handed = nil
	o.mu.Unlock()
	for _, op := range ops {
		a.owe(ctx, w, op)
	}
}

// pay tries op once, and reports whether it is settled: landed, or refused
// for good, as a write for an agent that has ended or gone since is (no
// retry would get through, and an ended actor waits on what it owes).
func (a *agent) pay(ctx context.Context, op *owed) bool {
	err := op.do(ctx)
	switch {
	case err == nil:
		return true
	case errors.Is(err, state.ErrEnded) || errors.Is(err, state.ErrNotFound):
		a.deps.logger.Warn("agents: "+op.what+"; refused for good", "agent", a.id, "err", err)
		return true
	}
	op.retry.fail(a.deps.logger, a.deps.clock.Now(), op.what, a.id, err)
	return false
}

// retryOwed schedules the next try of what is owed, after a backoff that
// grows with each failure in a row.
func (a *agent) retryOwed(w *agentWork) {
	o := &a.outbox
	if o.armed || len(o.ops) == 0 {
		return
	}
	o.wait = o.step(o.wait)
	o.armed = true
	w.Later(o.wait, func(ctx context.Context, _ fsmView, _ *agentfsm.Ctx, w *agentWork) {
		o.armed = false
		a.payOwed(ctx, w)
	})
}

// payOwed tries what is owed, in order, until one fails again; each that
// lands gives the machine its event. An agent owing nothing more may stop.
func (a *agent) payOwed(ctx context.Context, w *agentWork) {
	o := &a.outbox
	for len(o.ops) > 0 {
		op := o.ops[0]
		if !a.pay(ctx, op) {
			a.retryOwed(w)
			return
		}
		o.ops = o.ops[1:]
		a.postLanded(op)
		if op.then != nil {
			a.post(op.then())
		}
	}
	o.wait = 0
	a.maybeStop()
}

// step is the wait before the next try, after one of wait: the store's
// backoff, the first, then doubling to the cap.
func (o *outbox) step(wait time.Duration) time.Duration {
	b := agentstore.DefaultBackoff
	return min(max(2*wait, b.First), b.Max)
}

// owes reports whether the agent owes a write. Ask it on the actor.
func (a *agent) owes() bool {
	o := &a.outbox
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.ops) > 0 || len(o.handed) > 0
}

// flushOwed tries what is owed once more, in order, as the daemon stops:
// the first that still fails, and those after it, are logged and left
// undone. Call it once the actor is done.
func (a *agent) flushOwed(ctx context.Context) {
	o := &a.outbox
	o.mu.Lock()
	ops := append(o.ops, o.handed...)
	o.ops, o.handed = nil, nil
	o.mu.Unlock()
	for i, op := range ops {
		if err := op.do(ctx); err != nil {
			for _, op := range ops[i:] {
				a.deps.logger.Error("agents: "+op.what+"; left undone as the daemon stops", "agent", a.id, "err", err)
			}
			return
		}
	}
}

func (a *agent) postLanded(op *owed) {
	if op.landed != nil {
		a.post(op.landed())
	}
}
