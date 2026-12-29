package agents

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// SweepLeases runs one expiry sweep now, so a test needn't wait for the
// sweeper's tick to know it has run.
func (m *Manager) SweepLeases(ctx context.Context) { m.sweep.sweepLeases(ctx) }

// RemindAsks runs one ask-reminder sweep now, as SweepLeases does.
func (m *Manager) RemindAsks(ctx context.Context) { m.sweep.remindAsks(ctx) }

// IsParked reports whether the agent is parked to free a process.
func (m *Manager) IsParked(id ident.AgentID) bool { return m.isParked(id) }

// HeldRetry is heldRetry, for a test to move the clock by.
const HeldRetry = heldRetry

// Render is what an agent reads for msgs.
func Render(msgs []state.Message) string { return render(msgs) }

// RemovalAdvice is how the user is told to remove a kept worktree.
func RemovalAdvice(ticket ident.TicketID, res *worktree.CleanupResult) string {
	return removalAdvice(ticket, res)
}

// EventPayload is what the event log records of a harness event.
// EventPayload is the payload an event is logged with, as a reader of the
// log decodes it.
func EventPayload(ev *harness.Event) map[string]any {
	b, err := json.Marshal(eventPayload(ev))
	if err != nil {
		panic(err)
	}
	out := map[string]any{}
	if err := json.Unmarshal(b, &out); err != nil {
		panic(err)
	}
	return out
}

// OnStartBusy makes f run whenever a start on the caller's goroutine (a
// hand-back's resume) finds its ticket's start place taken. Set it before
// starting what it watches.
func (m *Manager) OnStartBusy(f func(ident.TicketID)) { m.startBusy = f }

// OnReopened makes f run in NoticeComment once it has reopened a finished
// ticket, or an abandoned review round, and before it arms the ticket's last
// agent: the moment a scheduler pass can come at.
func (m *Manager) OnReopened(f func()) { m.afterReopen = f }

// OnSlotRefused makes f run on the scheduler's goroutine whenever a pass
// finds no slot for a ticket, before it offers the next one.
func (m *Manager) OnSlotRefused(f func(ident.TicketID)) { m.slotRefused = f }

// DeliverPending runs one delivery for id's runner, as a tell, the
// scheduler or a turn's end does: the seam a test fails the inbox read
// through, with a ctx that has ended. It reports false for no runner.
func (m *Manager) DeliverPending(ctx context.Context, id ident.AgentID) bool {
	r, ok := m.runner(id)
	if !ok {
		return false
	}
	s := r.session()
	msgs, err := m.deliver.pending(ctx, r)
	if err != nil || len(msgs) == 0 {
		return false
	}
	out := m.deliver.deliver(ctx, r, s, msgs)
	r.delivered(s, out)
	return out.handled()
}

// Handled waits until agent id has handled every event it was given before
// the call, as its record has them: what a test reads of state.db after
// seeing an effect can lag the event that records it. That includes what its
// harness said, which is logged before the agent's machine is given it. It
// reports false for no agent.
func (m *Manager) Handled(ctx context.Context, id ident.AgentID) bool {
	a, ok := m.agentOf(id)
	if ok {
		_ = a.inPump.wait(ctx)
		a.handled(ctx)
	}
	return ok
}

// StartsSettled is closed once no start (a spawn, a resume, a recovery) is
// in flight: for a test of a drain, whose cancel each must return with.
func (m *Manager) StartsSettled() <-chan struct{} {
	done := make(chan struct{})
	go func() {
		m.starts.Wait()
		close(done)
	}()
	return done
}

// RevokeMerge is revokeMerge, so a test can make its write fail without a
// ticket's whole life around it.
func (m *Manager) RevokeMerge(ctx context.Context, ticket ident.TicketID) { m.revokeMerge(ctx, ticket) }

// EnqueueNotice queues a notice for the running agent id, reporting whether
// it was queued.
func (m *Manager) EnqueueNotice(ctx context.Context, id ident.AgentID, text string) bool {
	if _, ok := m.runner(id); !ok {
		return false
	}
	return m.enqueueNotice(ctx, id, text)
}

// Recover is recover: the harness of agent id died.
func (m *Manager) Recover(ctx context.Context, id ident.AgentID) { m.recover(ctx, id) }

// CancelBase is what Stop does first to the starts in flight, without
// draining anything.
func (m *Manager) CancelBase() { m.cancelBase() }

// AdvanceTo is advanceTo.
func (m *Manager) AdvanceTo(ctx context.Context, by ident.Principal, id ident.TicketID, target tickets.Status) error {
	_, err := m.advanceTo(ctx, by, id, target, "")
	return err
}

// SpawnAgent is spawnAgent.
func (m *Manager) SpawnAgent(ctx context.Context, t *tickets.Ticket, pool state.Pool) error {
	return m.spawnAgent(ctx, nil, t, pool)
}

// Sync is sync: it keeps the ticket's agent in step with it, now.
func (m *Manager) Sync(ctx context.Context, ticket ident.TicketID) error { return m.sync(ctx, ticket) }

// ReconcilePass runs one periodic reconcile pass now, as the scheduler's
// ticker does.
func (m *Manager) ReconcilePass(ctx context.Context) {
	m.reconcile(ctx, m.newTicketFeed())
}

// RecoverWhenStartSettles holds ticket's start place until hold is closed,
// and asks for agent id, whose harness just died, to be recovered meanwhile:
// the recovery has to wait for that start (recoverAfter) and runs when it
// settles. It reports whether the place was free to hold.
func (m *Manager) RecoverWhenStartSettles(id ident.AgentID, ticket ident.TicketID, hold <-chan struct{}) bool {
	held := m.goStart(ticket, state.PoolNormal, admitHeld, func(context.Context) { <-hold })
	m.slots.goRecover(&agent{id: id, ticket: ticket, pool: state.PoolNormal})
	return held
}

// Admits reports whether a new ticket's start, found by a scheduler pass
// that listed the ticket already, would go ahead now.
func (m *Manager) Admits(ticket ident.TicketID) bool {
	return m.goStart(ticket, state.PoolNormal, admitNew, func(context.Context) {})
}

// UnparkWhenServed is unparkWhenServed, as a scheduler pass that read the
// queue already would call it.
func (m *Manager) UnparkWhenServed(id ident.AgentID) { m.unparkWhenServed(id) }

// ParksAsked is how many parks with no start waiting on them are under way:
// what a drain has asked for.
func (m *Manager) ParksAsked() (n int) {
	m.slots.do(func(p *pool) { n = p.parking })
	return n
}

// WaitStarts waits until no start is in flight: each one, and any a
// settling one began (its place is taken before the old one is given back).
// It waits on the starts' own places, not on m.starts: the scheduler may
// begin a start at any moment, and a WaitGroup's Add from zero must not run
// alongside its Wait.
func (m *Manager) WaitStarts() {
	for {
		var settled chan struct{}
		m.slots.do(func(p *pool) {
			for _, place := range p.starting {
				settled = place.settled
				break
			}
		})
		if settled == nil {
			return
		}
		<-settled
	}
}

// WaitStart waits until no start is in flight for ticket.
func (m *Manager) WaitStart(ctx context.Context, ticket ident.TicketID) error {
	for {
		var settled chan struct{}
		m.slots.do(func(p *pool) {
			if place, ok := p.starting[ticket]; ok {
				settled = place.settled
			}
		})
		if settled == nil {
			return nil
		}
		select {
		case <-settled:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// SlotSchedulerStopped reports whether the slotScheduler refuses requests.
func (m *Manager) SlotSchedulerStopped() bool { return !m.slots.do(func(*pool) {}) }

// StepScheduler has the scheduler make a pass only when the func it returns
// asks for one, and waits for it to end: kicks, timers and ticket events
// wait for the next. Set it before Start.
func (m *Manager) StepScheduler() (pass func(context.Context) error) {
	steps := make(chan chan struct{})
	m.runLoop = func(l *schedulerLoop) { l.step(steps) }
	return func(ctx context.Context) error {
		done := make(chan struct{})
		select {
		case steps <- done:
		case <-m.done:
			return errors.New("the scheduler has stopped")
		case <-ctx.Done():
			return ctx.Err()
		}
		return waitCtx(ctx, done)
	}
}

// step is run, but for when a pass comes. A pass takes everything that is
// due, in run's own steps, and evaluates once.
func (l *schedulerLoop) step(steps <-chan chan struct{}) {
	m, ctx := l.m, l.m.base
	var waiting []tickets.TicketEvent
	for {
		select {
		case <-m.stop:
			return
		case ev, ok := <-l.events:
			if !ok {
				l.events = nil
				continue
			}
			waiting = append(waiting, ev)
		case done := <-steps:
			l.due(ctx, waiting)
			waiting = nil
			m.evaluate(ctx)
			close(done)
		}
	}
}

// due handles the kick, the timers that have fired and the ticket events
// waiting for a pass.
func (l *schedulerLoop) due(ctx context.Context, waiting []tickets.TicketEvent) {
	m := l.m
	select {
	case <-m.kick:
	default:
	}
	select {
	case <-m.wake:
		m.wake = nil
	default:
	}
	select {
	case <-l.feed.Retry():
		l.feed.RetryFailed(ctx)
	default:
	}
	select {
	case <-l.reconcile.C():
		m.reconcile(ctx, l.feed)
	default:
	}
	for _, ev := range waiting {
		l.take(ctx, ev)
	}
	if len(waiting) > 0 {
		l.feed.SyncPending(ctx)
	}
}

// SchedulerPass waits for a pass of the scheduler begun since the call to
// end. The kick channel holds one: that a third fits means the second was
// read, so the pass the first began is over. A stepped scheduler doesn't
// read kicks: use StepScheduler's func.
func (m *Manager) SchedulerPass(ctx context.Context) error {
	for range 3 {
		select {
		case m.kick <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// WakeTime is when the scheduler last meant to look again by itself. Only
// once Stop has returned: it is the scheduler goroutine's own.
func (m *Manager) WakeTime() time.Time { return m.wakeTime }

// KicksPending is how many kicks wait for the scheduler: at most one.
func (m *Manager) KicksPending() int { return len(m.kick) }

// ParkStopsBeforeItIsRead has each park wait, once its agent has had
// ParkChosen, until the agent's process has stopped and its machine has
// published Parked, before the park reads what came of it: the order a
// slow reader sees.
func (m *Manager) ParkStopsBeforeItIsRead() {
	m.parkChosen = func(id ident.AgentID) {
		a, ok := m.slots.agentOf(id)
		if !ok {
			return
		}
		_, _ = a.await(m.base, func(st *agentStatus) bool { return st.Parked || !st.Parking })
	}
}

// SpawningFenced reports whether a start holds the fence a reconfigure
// waits on (Reconfigure).
func (m *Manager) SpawningFenced() bool {
	if m.spawning.TryLock() {
		m.spawning.Unlock()
		return false
	}
	return true
}

// CheckWaitingReviews completes one poll, including any inbox writes.
func (m *Manager) CheckWaitingReviews(ctx context.Context) { m.checkWaitingReviews(ctx) }

// ReadWorkflowRowsForTest reads one workflow row snapshot for a test.
func (m *Manager) ReadWorkflowRowsForTest(ctx context.Context, includeFinished bool) *teamflow.Rows {
	return m.readWorkflowRows(ctx, includeFinished)
}

// WorkflowForForTest looks up a ticket's workflow row for a test.
func (m *Manager) WorkflowForForTest(ctx context.Context, rows *teamflow.Rows, t *tickets.Ticket) (*tickets.Workflow, string, error) {
	return m.workflowFor(ctx, rows, t)
}

// TicketStartedWorkForTest checks a ticket's started-work rule for a test.
func (m *Manager) TicketStartedWorkForTest(ctx context.Context, rows *teamflow.Rows, t *tickets.Ticket) bool {
	return m.ticketStartedWork(ctx, rows, t)
}

func AddWorkflowPRsForTest(open map[string]string, wf *tickets.Workflow) {
	addWorkflowPRs(open, wf, nil)
}

// EmptyTurnAfter is emptyTurnAfter, for a test to move the clock by.
const EmptyTurnAfter = emptyTurnAfter

// AdvanceToWithCommentForTest is advanceTo with a closing comment.
func (m *Manager) AdvanceToWithCommentForTest(ctx context.Context, by ident.Principal, id ident.TicketID, target tickets.Status, comment string) error {
	_, err := m.advanceTo(ctx, by, id, target, comment)
	return err
}

// EndAgentForTest ends a live agent through its actor, as a forced end.
func (m *Manager) EndAgentForTest(ctx context.Context, id ident.AgentID, reason string) error {
	a, err := m.opts.State.Agents.Get(ctx, id)
	if err != nil {
		return err
	}
	m.endNow(ctx, a, agentfsm.End{Forced: true, Reason: reason})
	return nil
}

// IsStarting reports whether a start of ticket's agent is in flight.
func (m *Manager) IsStarting(ticket ident.TicketID) bool { return m.isStarting(ticket) }

// LeaveHostAs runs id's move off this host from the pause on, with the
// departure as it was taken up.
func (m *Manager) LeaveHostAs(ctx context.Context, id ident.AgentID, d state.Departure) error {
	rec, err := m.opts.State.Agents.Get(ctx, id)
	if err != nil {
		return err
	}
	r, _ := m.agentOf(id)
	_, err = m.leaveHost(ctx, &leaving{m: m, r: r, rec: rec, departure: &d})
	return err
}
