package agents

import (
	"context"
	"sync/atomic"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// agentEventKind is every kind of thing a runner's actor reacts to. Each
// arrives as an agentEvent, through dispatch: from the conversation, from
// the actor's own timers, or posted to its mailbox by the scheduler, a
// start or an API call.
type agentEventKind int

const (
	// From the conversation.

	// evHarness is one of the conversation's events (harness).
	evHarness agentEventKind = iota + 1

	// From the actor's timers.

	// evStallDue is stall_after with no activity.
	evStallDue
	// evRedeliverDue is a delivery held for a person in the session, due
	// to be tried again.
	evRedeliverDue
	// evRewriteDue is a state record that failed, due to be written again.
	evRewriteDue

	// Posted to the mailbox.

	// evDeliver is a delivery of whatever is pending (the slot queue
	// served, a start, a hand-back, a test).
	evDeliver
	// evTell is a tell queued for the agent (interrupt to stop its turn).
	evTell
	// evNotice is a notice from slop-bot queued for the agent (a sync).
	evNotice
	// evKickOff is a new agent's first message (ticket).
	evKickOff
	// evBeginAttach is an attach beginning (holder, agent).
	evBeginAttach
	// evRejoin is a joined session handed back (decl, summary, why).
	evRejoin
	// evReposAdded is repos added to the agent's ticket (ticket).
	evReposAdded
	// evRecordFailed is a state record that couldn't be written.
	evRecordFailed
)

// agentEvent is one trigger for the actor: its kind, and what that kind
// carries. ctx is the context of whoever raised it, for the work it does.
type agentEvent struct {
	kind agentEventKind
	ctx  context.Context

	harness   *harness.Event
	interrupt bool
	ticket    *tickets.Ticket
	holder    string
	agent     *state.Agent
	decl      declared
	summary   string
	why       string

	// done, when set, gets what the event came to, once it has been
	// handled: a call waits on it.
	done chan agentResult
	// stage settles a call given up on against its handling: whichever of
	// withdraw and begin comes first wins.
	stage atomic.Int32
}

const (
	eventQueued int32 = iota
	eventBegun
	eventWithdrawn
)

// withdraw takes back an event not yet begun, reporting whether it did.
func (ev *agentEvent) withdraw() bool { return ev.stage.CompareAndSwap(eventQueued, eventWithdrawn) }

// begin claims an event for handling, reporting false for one withdrawn.
func (ev *agentEvent) begin() bool { return ev.stage.CompareAndSwap(eventQueued, eventBegun) }

// agentResult is what an event came to, for a caller waiting on it.
type agentResult struct {
	// handled is a delivery that had something to handle.
	handled bool
	err     error
	// dropped is an event a runner let go of didn't act on: to its caller,
	// as if the actor had gone.
	dropped bool
}

// eventHandler is what one kind of event does, on the actor.
type eventHandler func(r *runner, ctx context.Context, ev *agentEvent) agentResult

// eventHandlers is what each kind of event does. It is filled in by init:
// the handlers reach, through the runner's work, the actor that dispatches
// to them, which a package-level initialiser can't refer back to.
var eventHandlers map[agentEventKind]eventHandler

func init() {
	eventHandlers = map[agentEventKind]eventHandler{
		evHarness: func(r *runner, ctx context.Context, ev *agentEvent) agentResult {
			r.handle(ctx, ev.harness)
			return agentResult{}
		},
		evStallDue: func(r *runner, ctx context.Context, _ *agentEvent) agentResult {
			r.stalled(ctx, r.m.opts.Config.Agents.StallAfter.D())
			return agentResult{}
		},
		evRedeliverDue: func(r *runner, ctx context.Context, _ *agentEvent) agentResult {
			r.redeliverHeld(ctx)
			return agentResult{}
		},
		evRewriteDue: func(r *runner, ctx context.Context, _ *agentEvent) agentResult {
			if r.flushRecord(ctx) {
				r.rewriteBackoff = 0
			} else {
				r.armRewrite()
			}
			return agentResult{}
		},
		evDeliver: func(r *runner, ctx context.Context, _ *agentEvent) agentResult {
			r.deliverAsked.Store(false)
			return agentResult{handled: r.m.deliverPending(ctx, r)}
		},
		evTell: func(r *runner, ctx context.Context, ev *agentEvent) agentResult {
			r.m.tellArrived(ctx, r, ev.interrupt)
			return agentResult{}
		},
		evNotice: func(r *runner, ctx context.Context, _ *agentEvent) agentResult {
			r.m.deliverNow(ctx, r)
			return agentResult{}
		},
		evKickOff: func(r *runner, ctx context.Context, ev *agentEvent) agentResult {
			return agentResult{err: r.m.kickOffOnActor(ctx, r, ev.ticket)}
		},
		evBeginAttach: func(r *runner, _ context.Context, ev *agentEvent) agentResult {
			return agentResult{err: r.m.beginAttachOnActor(r, ev.agent, ev.holder)}
		},
		evRejoin: func(r *runner, ctx context.Context, ev *agentEvent) agentResult {
			r.m.rejoinOnActor(ctx, r, ev.decl, ev.summary, ev.why)
			return agentResult{}
		},
		evReposAdded: func(r *runner, ctx context.Context, ev *agentEvent) agentResult {
			r.m.syncWorktrees(ctx, r, ev.ticket)
			return agentResult{}
		},
		evRecordFailed: func(r *runner, _ context.Context, _ *agentEvent) agentResult {
			r.armRewrite()
			return agentResult{}
		},
	}
}

// dispatch handles one event, on the actor.
func (r *runner) dispatch(ev *agentEvent) {
	if !ev.begin() {
		return
	}
	// A runner let go of (replaced, or forgotten) acts on nothing more that
	// is posted to it: its own events and timers still run to its end.
	if ev.kind >= evDeliver && r.goneFor.Load() {
		if ev.done != nil {
			ev.done <- agentResult{dropped: true}
		}
		return
	}
	ctx := ev.ctx
	if ctx == nil {
		ctx = r.ctx
	}
	res := eventHandlers[ev.kind](r, ctx, ev)
	if ev.done != nil {
		ev.done <- res
	}
}
