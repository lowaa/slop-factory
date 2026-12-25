package agents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/hosts"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// schedule runs until Stop: on every kick and every ticket event it gives
// waiting agents their slots, starts agents for eligible tickets, and keeps
// tickets' statuses in step with their agents.
func (m *Manager) schedule() {
	reconcile := m.opts.Clock.NewTicker(ReconcileEvery)
	defer reconcile.Stop()
	l := &schedulerLoop{
		m: m, feed: m.opts.Tickets.Events(), reconcile: reconcile,
		syncs: &syncState{pending: map[ident.TicketID]bool{}, failed: map[ident.TicketID]bool{}},
	}
	if m.runLoop != nil {
		m.runLoop(l)
		return
	}
	l.run()
}

// schedulerLoop is what the scheduler goroutine waits on, and what it does
// about each before the evaluation that ends a pass.
type schedulerLoop struct {
	m         *Manager
	feed      <-chan tickets.TicketEvent
	reconcile clock.Ticker
	syncs     *syncState
}

// run makes a pass for whatever comes, as it comes.
func (l *schedulerLoop) run() {
	m, ctx := l.m, l.m.base
	for {
		select {
		case <-m.stop:
			return
		case <-m.kick:
		case <-m.wake:
			m.wake = nil
		case <-l.syncs.retry:
			l.retrySyncs(ctx)
		case <-l.reconcile.C():
			m.reconcile(ctx, l.syncs)
		case ev, ok := <-l.feed:
			if !ok {
				l.feed = nil
				continue
			}
			l.fed(ctx, ev)
		}
		m.evaluate(ctx)
	}
}

func (l *schedulerLoop) retrySyncs(ctx context.Context) {
	l.syncs.retry = nil
	l.syncs.due()
	l.m.syncPending(ctx, l.syncs)
}

// take records a ticket event and notes its ticket for the pass's sync.
func (l *schedulerLoop) take(ctx context.Context, ev tickets.TicketEvent) {
	l.m.recordTicketEvent(ctx, ev)
	l.syncs.add(ev)
}

// fed syncs ev's ticket, with whatever else the feed has ready: a burst of
// events about a few tickets is one sync each and one evaluation, not one
// per event, which over a remote system would be a round trip each.
func (l *schedulerLoop) fed(ctx context.Context, ev tickets.TicketEvent) {
	l.take(ctx, ev)
	if !l.syncs.drain(l.feed, func(ev tickets.TicketEvent) { l.m.recordTicketEvent(ctx, ev) }) {
		l.feed = nil
	}
	l.m.syncPending(ctx, l.syncs)
}

// feedDrainMax bounds one pass's drain, so a feed that never runs dry
// still lets the scheduler save its cursor and serve its other cases.
const feedDrainMax = 256

// How a failed sync is tried again, and how often every live agent is
// synced whatever the feed brought.
const (
	syncRetryFirst = time.Second
	// SyncRetryMax caps the backoff between a failed sync's retries.
	SyncRetryMax = time.Minute
	// ReconcileEvery is how often every live agent is synced with its
	// ticket: the feed is the fast path, this the catch-all for an event
	// a backend lost or never sent.
	ReconcileEvery = 5 * time.Minute
)

// EventSyncFailed is a ticket whose agent couldn't be brought in step with
// it, to be tried again.
const EventSyncFailed = string(api.EventSyncFailed)

// syncState is the scheduler goroutine's own record of the feed: tickets
// still to sync, those whose sync failed and wait for their retry, and the
// newest cursor not yet saved. The cursor is saved only once neither has
// any, so a restart replays every event whose sync hadn't got through: the
// feed is at-least-once only if a failure doesn't move it on.
type syncState struct {
	pending map[ident.TicketID]bool
	// failed wait for the retry timer, with its backoff: other tickets'
	// events don't retry them early. An event for one does, or a
	// reconcile.
	failed  map[ident.TicketID]bool
	cursor  tickets.Cursor
	unsaved bool
	// acked is the last cursor the server was told of (ackFeed).
	acked   tickets.Cursor
	backoff time.Duration
	retry   <-chan time.Time
}

// add notes ev's ticket as pending, and its cursor as the newest unsaved.
func (s *syncState) add(ev tickets.TicketEvent) {
	s.pending[ev.Ticket] = true
	s.cursor, s.unsaved = ev.Cursor, true
}

// drain adds what the feed has ready, up to feedDrainMax, without waiting,
// and reports whether the feed is still open. each, when given, sees every
// drained event too.
func (s *syncState) drain(feed <-chan tickets.TicketEvent, each ...func(tickets.TicketEvent)) bool {
	for range feedDrainMax {
		select {
		case ev, ok := <-feed:
			if !ok {
				return false
			}
			s.add(ev)
			for _, fn := range each {
				fn(ev)
			}
		default:
			return true
		}
	}
	return true
}

// due makes the failed syncs pending again, for their retry.
func (s *syncState) due() {
	for id := range s.failed {
		s.pending[id] = true
		delete(s.failed, id)
	}
}

// syncPending syncs every pending ticket, then saves the cursor if nothing
// is left pending or failed, or arms a retry with backoff for the ones that
// failed. The failures are recorded last, so whoever sees one sees the
// pass's outcome.
func (m *Manager) syncPending(ctx context.Context, s *syncState) {
	failed := map[ident.TicketID]error{}
	for id := range s.pending {
		delete(s.pending, id)
		if err := m.sync(ctx, id); err != nil {
			failed[id] = err
			s.failed[id] = true
			continue
		}
		delete(s.failed, id)
	}
	m.notices.settle(ctx) // a ticket's change may be the user's decision
	if len(s.failed) == 0 {
		s.backoff, s.retry = 0, nil
		if s.unsaved {
			if err := m.opts.State.Cursors.Set(ctx, m.opts.CursorKey, string(s.cursor)); err != nil {
				m.opts.Logger.Warn("agents: saving the ticket feed cursor", "err", err)
			} else {
				s.unsaved = false
			}
		}
		return
	}
	if ctx.Err() != nil || len(failed) == 0 {
		// Stopping (the cursor stays where it was, for the next start), or
		// nothing new failed: the retry already armed stands.
		return
	}
	if s.retry == nil {
		s.backoff = min(max(2*s.backoff, syncRetryFirst), SyncRetryMax)
		s.retry = m.opts.Clock.After(s.backoff)
	}
	for id, err := range failed {
		if errors.Is(err, tickets.ErrUnreachable) {
			continue // health and status say so, once, and not for each ticket
		}
		m.opts.Logger.Warn("agents: keeping an agent in step with its ticket", "ticket", id, "err", err, "retry_in", s.backoff)
		m.event(ctx, EventSyncFailed, "", id, &api.SyncFailedPayload{Error: err.Error(), RetryIn: s.backoff.String()})
	}
}

// reconcile syncs every live agent with its ticket, as if each ticket had
// sent an event.
func (m *Manager) reconcile(ctx context.Context, s *syncState) {
	live, err := m.opts.State.Agents.ListLive(ctx)
	if err != nil {
		if ctx.Err() == nil {
			m.opts.Logger.Warn("agents: listing live agents to reconcile", "err", err)
		}
		return
	}
	for _, a := range live {
		s.pending[a.Ticket] = true
	}
	m.reconcileWorktreeBranches(ctx)
	m.syncPending(ctx, s)
	m.ackFeed(ctx, s)
}

// ackFeed tells a server that keeps the feed's events for each host which of
// them this one is done with.
func (m *Manager) ackFeed(ctx context.Context, s *syncState) {
	srv, ok := m.opts.Tickets.(interface {
		Handled(ctx context.Context, upTo tickets.Cursor) error
	})
	if !ok || s.unsaved || s.cursor == "" || s.cursor == s.acked {
		return
	}
	if err := srv.Handled(ctx, s.cursor); err != nil {
		m.opts.Logger.Debug("agents: telling the ticket server what is handled", "err", err)
		return
	}
	s.acked = s.cursor
}

// sync keeps a ticket's live agent in step with the ticket as it now is,
// whatever event brought it here: the feed is at-least-once, and an event
// says only that something changed, so every step compares with what the
// agent already has. A finished ticket ends its agent, running or not; a
// running agent hears when its ticket's blockers change, gets worktrees for
// repos added since it started, and its work starts once the ticket is open
// and unblocked.
//
// It fails when it couldn't read what it compares, so the caller can try
// again: what goes wrong after that (a notice that didn't send) is logged.
func (m *Manager) sync(ctx context.Context, ticket ident.TicketID) error {
	return m.syncWithRows(ctx, m.readWorkflowRows(ctx, false), ticket)
}

func (m *Manager) syncWithRows(ctx context.Context, rows *teamflow.Rows, ticket ident.TicketID) error {
	unlock, err := m.syncLocks.Lock(ctx, ticket)
	if err != nil {
		return err
	}
	defer unlock()
	// One read of the ticket serves every step below: over a remote system
	// each is a round trip.
	t, err := m.syncTicket(ctx, ticket)
	switch {
	case errors.Is(err, tickets.ErrNotFound):
		t = nil
		m.slots.setUnassigned(ticket, false)
	case err != nil:
		return err
	case t.Status.Terminal():
		m.background.forget(t.ID)
		// A stop for its assignment ends with it: reopened, its next agent
		// starts afresh.
		m.slots.setUnassigned(t.ID, false)
		if err := m.endedTicket(ctx, t); err != nil {
			return err
		}
	}
	a, err := m.opts.State.Agents.LiveForTicket(ctx, ticket)
	switch {
	case errors.Is(err, state.ErrNotFound):
		return nil
	case err != nil:
		return err
	case t == nil:
		// Never there to compare with: a retry would only hold the feed
		// cursor back for good.
		m.opts.Logger.Warn("agents: a live agent's ticket isn't in the ticketing system", "agent", a.ID, "ticket", ticket)
		return nil
	}
	if m.leftToItself(a.ID) {
		return nil
	}
	if t.Status.Terminal() {
		m.endForTicket(ctx, a, t.Status)
		return nil
	}
	if m.syncAssignment(ctx, a, t) {
		return nil
	}
	if t, err = m.syncShared(ctx, a, t); err != nil || t == nil {
		return err
	}
	m.syncPriority(t)
	r, running := m.runner(a.ID)
	// An agent being started or recovered is synced once that settles.
	if !running {
		m.syncParked(ctx, a, t)
		return nil
	}
	m.syncBlocked(r, t)
	m.syncWorktrees(r, a, t)
	m.startWork(ctx, rows, a, t, "a ticket's")
	return nil
}

// startWork puts a's ticket in progress when the agent's work has started:
// an unblocked open ticket, or a workflow ticket in preparing whose role has
// started its working stage.
func (m *Manager) startWork(ctx context.Context, rows *teamflow.Rows, a *state.Agent, t *tickets.Ticket, whose string) {
	if !m.ticketStartedWork(ctx, rows, t) {
		return
	}
	if _, err := m.advanceTo(ctx, ident.AgentPrincipal(a.ID, a.Ticket), t.ID, tickets.StatusInProgress, ""); err != nil {
		m.opts.Logger.Debug("agents: starting "+whose+" work", "ticket", t.ID, "err", err)
	}
}

// ticketStartedWork reports whether a live agent's ticket should move to
// in_progress: an unblocked open ticket, or a workflow ticket in preparing
// whose role has started its working stage.
func (m *Manager) ticketStartedWork(ctx context.Context, rows *teamflow.Rows, t *tickets.Ticket) bool {
	if len(t.BlockedBy) > 0 {
		return false
	}
	if m.flow != nil {
		if wf, err := m.flow.OfRows(ctx, rows, t.ID); err == nil && wf != nil {
			// The chart moves a workflow ticket's status with its stage.
			return false
		}
		if rows != nil {
			if wf, err := m.flow.Of(ctx, t.ID); err == nil && wf != nil {
				return false
			}
		}
	}
	return t.Status == tickets.StatusOpen
}

// leftToItself reports whether agent id is finishing (its own done
// included) or ending already: a sync leaves it to that.
func (m *Manager) leftToItself(id ident.AgentID) bool {
	a, ok := m.agentOf(id)
	if !ok {
		return false
	}
	st := a.status.Load()
	return st.Finishing || st.Ending
}

// syncNow is sync for a start that has just brought an agent up: a failure
// is only logged, since the scheduler's periodic pass syncs it again.
func (m *Manager) syncNow(ctx context.Context, ticket ident.TicketID) {
	m.syncNowWithRows(ctx, nil, ticket)
}

func (m *Manager) syncNowWithRows(ctx context.Context, rows *teamflow.Rows, ticket ident.TicketID) {
	if err := m.syncWithRows(ctx, rows, ticket); err != nil && ctx.Err() == nil {
		m.opts.Logger.Warn("agents: keeping a started agent in step with its ticket", "ticket", ticket, "err", err)
	}
}

// endForTicket ends the agent of a ticket that is done or cancelled, by
// whoever: its machine cuts its turn off, since the work is no longer
// wanted. One this daemon runs no machine for (its ticket ended while the
// daemon was down) is ended from its record, unless a start for it is in
// flight, which sees the ticket ended itself.
func (m *Manager) endForTicket(ctx context.Context, a *state.Agent, st tickets.Status) {
	m.endNow(ctx, a, agentfsm.End{Forced: true, Reason: endReason(st)})
}

// endNow gives a its end, as endForTicket says.
func (m *Manager) endNow(ctx context.Context, a *state.Agent, end agentfsm.End) {
	if ag, ok := m.agentOf(a.ID); ok {
		end.When = ag.now()
		ag.post(end)
		return
	}
	if !m.isStarting(a.Ticket) {
		m.endRestored(ctx, a, func(at agentfsm.When) agentfsm.Event {
			return agentfsm.End{When: at, Reason: end.Reason, Keep: end.Keep}
		})
	}
}

// shouldEnd reports whether t has nothing more for an agent here to do:
// it has ended, or isn't the user's. Only an ended one ends its agent; one
// that isn't the user's has it stopped (syncAssignment).
func (m *Manager) shouldEnd(t *tickets.Ticket) bool {
	return t.Status.Terminal() || m.lostAssignment(t)
}

// A remote issue scan already wrote a snapshot before emitting the event.
// Don't turn one page of issues into a request for every issue and comment.
func (m *Manager) syncTicket(ctx context.Context, id ident.TicketID) (*tickets.Ticket, error) {
	if src, ok := m.opts.Tickets.(interface {
		Snapshot(context.Context, ident.TicketID) (*tickets.Ticket, error)
	}); ok {
		return src.Snapshot(ctx, id)
	}
	return m.opts.Tickets.Get(ctx, id)
}

func endReason(st tickets.Status) string {
	if !st.Terminal() {
		return "the ticket is no longer assigned to slop-bot's user"
	}
	if st == tickets.StatusDone {
		return agentfsm.EndMarkedDone
	}
	return agentfsm.EndCancelled
}

// syncBlocked tells the agent when its ticket's blockers change between
// some and none, as a notice from slop-bot, not the user: it mustn't carry
// the user's authority, or answer the agent's questions.
func (m *Manager) syncBlocked(r *agent, t *tickets.Ticket) {
	blocked := len(t.BlockedBy) > 0
	if blocked == r.status.Load().BlockedTold {
		return
	}
	var text string
	switch {
	case blocked && t.Status == tickets.StatusPreparing:
		text = fmt.Sprintf("Your ticket is now blocked by %s. Carry on refining it, but don't start the work: "+
			"end your turn when the refining is done, and slop-bot tells you when the blockers are.", refs(t.BlockedBy))
	case blocked:
		text = fmt.Sprintf("Your ticket is now blocked by %s: stop the work at a safe point and end your turn. "+
			"slop-bot tells you when the blockers are done.", refs(t.BlockedBy))
	case t.Status == tickets.StatusPreparing:
		text = "Your ticket's blockers are done: finish refining it, then do the work."
	default:
		text = "Your ticket's blockers are done: carry on with the work."
	}
	// Its machine tells it, once, by what it last told it: one that drops
	// the change (it has ended, or its actor closed) leaves it untold, for
	// the next sync to offer again.
	r.post(agentfsm.BlockersChanged{When: r.now(), Any: blocked, Notice: text})
}

// syncWorktrees has a running agent's machine make a worktree for each repo
// added to its ticket since it started (agent.syncWorktrees).
func (m *Manager) syncWorktrees(r *agent, a *state.Agent, t *tickets.Ticket) {
	have := map[string]bool{}
	for _, w := range a.Worktrees {
		have[w.Repo] = true
	}
	if slices.ContainsFunc(t.Repos, func(repo string) bool { return !have[repo] }) {
		r.post(agentfsm.ReposAdded{When: r.now()})
	}
}

func (m *Manager) serveWaiting(r *agent) {
	st := r.status.Load()
	if !st.LimitWait && st.NetworkRetryAt.IsZero() {
		r.post(agentfsm.SlotServed{When: r.now()})
		return
	}
	if st.LimitWait {
		if until, held := m.limits.HeldUntil(r.harness); held {
			m.wakeAt(until)
			return
		}
	}
	// watchNetwork wakes the scheduler for a network retry not yet due.
	if !m.slots.canRetry(r) {
		return
	}
	if st.LimitWait {
		r.post(agentfsm.LimitCleared{When: r.now()})
		return
	}
	r.post(agentfsm.NetworkRetry{When: r.now()})
}

func (m *Manager) evaluate(ctx context.Context) {
	if m.slots.stopping() {
		return
	}
	if m.slots.hostDraining() {
		m.drainHost(ctx)
		return
	}
	m.wakeAt(m.slots.pauseAgents())
	m.autoMove(ctx)
	m.watchNetwork(ctx)
	m.watchOverfull(ctx)
	var background []ident.AgentID
	for _, id := range m.slots.waiting() {
		if a, ok := m.agentOf(id); ok && m.background.has(a.ticket) {
			background = append(background, id)
			continue
		}
		m.serve(id)
	}
	turns, spare := m.backgroundCapacity()
	rows := m.readWorkflowRows(ctx, false)
	full := fullPools{}
	pending, normalWaits := m.offerNormal(ctx, rows, full, len(turns) > 0)
	m.requestYields(turns, normalWaits)
	m.parkBackground()
	// A pass may have listed tickets for the urgent pool while normal
	// slots were full. A slot freed during that read belongs to a fresh
	// pass, which will see normal tickets filed in the meantime.
	if !spare || normalWaits > 0 || len(m.kick) > 0 {
		return
	}
	for _, id := range background {
		if m.canServeBackground(id) {
			m.serve(id)
		}
	}
	for _, o := range pending {
		m.offerStart(ctx, rows, full, o.t, o.moved)
	}
}

// fullPools are the pools that have refused a ticket in this pass. One stays
// full to the rest of the pass, which offers tickets in priority order: a
// slot freed part way through would otherwise go to a ticket behind the one
// refused. The next pass offers it from the top.
type fullPools map[state.Pool]bool

// offer is a ticket to start an agent for; moved, its next agent.
type offer struct {
	t     *tickets.Ticket
	moved bool
}

// readWorkflowRows reads the workflow rows once for a scheduler pass, so
// each ticket isn't a GetWorkflow call to the ticket server.
func (m *Manager) readWorkflowRows(ctx context.Context, includeFinished bool) *teamflow.Rows {
	if m.flow == nil {
		return &teamflow.Rows{}
	}
	rows, err := m.flow.ReadRows(ctx, includeFinished)
	if err != nil {
		// Keep the last known value: one failed read must not hide the role
		// pools from the next pass.
		m.opts.Logger.Debug("agents: reading workflow rows for a pass", "err", err)
		return &teamflow.Rows{}
	}
	if !includeFinished {
		m.workflowInUse.Store(len(rows.All()) > 0)
	}
	return rows
}

// Even a full pool needs to know about new work when a background
// turn could make room for it.
func (m *Manager) offerNormal(ctx context.Context, rows *teamflow.Rows, full fullPools, canYield bool) (pending []offer, waits int) {
	if !canYield && !m.couldStartNew() {
		return nil, 0
	}
	ts, moved := m.eligible(ctx, rows)
	for _, t := range ts {
		if t.Background {
			pending = append(pending, offer{t: t, moved: moved[t.ID]})
			continue
		}
		if m.offerStart(ctx, rows, full, t, moved[t.ID]) && m.poolFor(ctx, rows, t) == state.PoolNormal {
			waits++
		}
	}
	return pending, waits
}

func (m *Manager) serve(id ident.AgentID) {
	if r, ok := m.runner(id); ok {
		m.serveWaiting(r)
		return
	}
	m.unparkWhenServed(id)
	m.dropStray(id)
}

// offerStart starts t's agent if its pool has room and its harness isn't
// held, and reports whether t still waits for a slot: one held by its
// harness's plan limit doesn't, since a slot wouldn't start it.
func (m *Manager) offerStart(ctx context.Context, rows *teamflow.Rows, full fullPools, t *tickets.Ticket, moved bool) (waits bool) {
	pool := m.poolFor(ctx, rows, t)
	// Noted before admits, which reads it: a background ticket queues
	// behind everyone.
	m.background.note(t)
	spec, err := m.specFor(ctx, rows, t)
	var hold *errHeld
	if errors.As(err, &hold) {
		m.wakeAt(hold.until)
		m.noteHeld(ctx, t, hold)
		return false
	}
	if err != nil {
		m.opts.Logger.Warn("agents: resolving the ticket's harness", "ticket", t.ID, "err", err)
		return false
	}
	// New work never jumps an agent already queued for a slot, even
	// when a slot has freed since the queue was served (goStart checks
	// again, as it claims the place).
	slotPool := m.slotPool(pool)
	if full[slotPool] {
		return true
	}
	if !m.slots.admits(pool, t.ID) {
		full[slotPool] = true
		if m.slotRefused != nil {
			m.slotRefused(t.ID)
		}
		return true
	}
	if t.Background {
		if until, capped := m.limits.CappedUntil(spec.Harness); capped {
			m.wakeAt(until)
			return false
		}
	}
	m.limits.Unheld(t.ID)
	// Off the scheduler goroutine: git and a harness's handshake can be
	// slow, and must not hold up every other ticket's events.
	admit := admitNew
	if moved {
		admit = admitSuccessor
	}
	if m.goStart(t.ID, pool, admit, func(ctx context.Context) { m.spawn(ctx, rows, t, pool) }) {
		return false
	}
	// goStart asks again, and a slot taken since is as much a refusal. One
	// refused for its own start in flight isn't: that start holds its slot.
	if !m.isStarting(t.ID) {
		full[slotPool] = true
	}
	return true
}

// poolFor is the pool t's agent starts in. With the team workflow on,
// lead, dev and reviewer agents each have their own pool; without it the
// ordinary urgent and normal pools are unchanged.
func (m *Manager) poolFor(ctx context.Context, rows *teamflow.Rows, t *tickets.Ticket) state.Pool {
	if p, ok := m.workflowPool(ctx, rows, t); ok {
		return p
	}
	if t.Urgent && m.cfg().UrgentPool() {
		return state.PoolUrgent
	}
	return state.PoolNormal
}

func (m *Manager) workflowPool(ctx context.Context, rows *teamflow.Rows, t *tickets.Ticket) (state.Pool, bool) {
	if m.flow == nil {
		return state.PoolNormal, false
	}
	wf, err := m.flow.OfRows(ctx, rows, t.ID)
	if err != nil {
		return state.PoolNormal, false
	}
	if wf == nil {
		return state.PoolNormal, false
	}
	switch teamflow.AgentRoleFor(wf) {
	case teamflow.RoleLead:
		return state.PoolLead, true
	case teamflow.RoleDev:
		return state.PoolDev, true
	case teamflow.RoleReview:
		return state.PoolReview, true
	default:
		return state.PoolNormal, false
	}
}

// schedulerRoleFor is the role the scheduler starts on this ticket itself.
func schedulerRoleFor(wf *tickets.Workflow) string {
	return teamflow.AgentRoleFor(wf)
}

// eligible is every ticket an agent should be started for: assigned to
// slop-bot's user, being prepared or open, or moved to another harness
// mid-work, with no live agent, and needing nothing this host lacks.
// Blockers gate the work, not the refinement: a blocked open ticket waits.
//
// Those that need something come first, oldest first, then the rest: a
// ticket that can run on few hosts shouldn't wait here behind those that
// can run anywhere. Only within a priority: urgent tickets have their own
// pool, and evaluate starts background ones last.
//
// A cordoned host starts none but the next agents of moved tickets, which it
// also says apart (moved).
func (m *Manager) eligible(ctx context.Context, rows *teamflow.Rows) (ts []*tickets.Ticket, moved map[ident.TicketID]bool) {
	user := m.opts.User
	cordoned := m.slots.hostCordoned()
	ts, err := tickets.ListAll(ctx, m.opts.Tickets, &tickets.Query{
		Statuses: []tickets.Status{tickets.StatusPreparing, tickets.StatusOpen, tickets.StatusInProgress, tickets.StatusDiscussion},
		Assignee: &user,
	})
	if err != nil {
		if ctx.Err() == nil {
			m.opts.Logger.Warn("agents: listing tickets", "err", err)
		}
		if errors.Is(err, tickets.ErrUnreachable) {
			// Nothing else may come to say it is back.
			m.wakeAt(m.opts.Clock.Now().Add(unreachableRetry))
		}
		return nil, nil
	}
	// The order of these reads matters, as agents start and end between
	// them. Starting before taken: a start that settles in between has
	// recorded its agent by then, so a ticket neither starting nor taken has
	// none. Taken before moved: an agent that ends in between still has its
	// ticket, until the pass its end brings. The other way round, a moved
	// ticket would seem to have neither an agent nor a move, and its claim be
	// let go with its successor still to start.
	starting := map[ident.TicketID]bool{}
	for _, t := range ts {
		starting[t.ID] = m.isStarting(t.ID)
	}
	taken, err := m.taken(ctx, ts...)
	if err != nil {
		return nil, nil
	}
	ts = slices.DeleteFunc(ts, func(t *tickets.Ticket) bool { return taken[t.ID] })
	ts = slices.DeleteFunc(ts, func(t *tickets.Ticket) bool { return m.abandonExhaustedReview(ctx, rows, t) })
	retries := m.startRetries(ctx, ts)
	ts = slices.DeleteFunc(ts, func(t *tickets.Ticket) bool { return retries[t.ID] })
	moved, err = m.moved(ctx, rows, ts, cordoned)
	if err != nil {
		return nil, nil
	}
	ts = slices.DeleteFunc(ts, func(t *tickets.Ticket) bool {
		if !m.strandedHere(t, moved[t.ID]) {
			return !m.isWorkable(ctx, rows, t, moved[t.ID]) || (cordoned && !moved[t.ID])
		}
		if !starting[t.ID] {
			m.letGo(ctx, t)
		}
		return true
	})
	slices.SortStableFunc(ts, func(a, b *tickets.Ticket) int { return needsRank(a) - needsRank(b) })
	return ts, moved
}

// ticketAgents is what the scheduler asks of the agents tickets have had
// (state.Agents).
type ticketAgents interface {
	Taken(ctx context.Context, ts []ident.TicketID) (map[ident.TicketID]bool, error)
	Moved(ctx context.Context, ts []ident.TicketID) (map[ident.TicketID]bool, error)
}

func needsRank(t *tickets.Ticket) int {
	if len(t.Needs) > 0 {
		return 0
	}
	return 1
}

// meets reports whether this host has everything t needs.
func (m *Manager) meets(t *tickets.Ticket) bool {
	return hosts.Lacks(t, m.cfg(), func(name string) bool {
		_, ok := m.opts.Harnesses.Harness(name)
		return ok
	}) == ""
}

// strandedHere reports whether this machine holds the claim of a ticket that
// waits to be started and can no longer start here: its needs changed, or
// this host's config did, after the claim. A moved ticket isn't stranded:
// its work is in worktrees here, so its next agent starts here whatever it
// needs now.
func (m *Manager) strandedHere(t *tickets.Ticket, moved bool) bool {
	waits := t.Status == tickets.StatusPreparing || t.Status == tickets.StatusOpen
	return waits && t.ClaimedBy == m.opts.Machine && !moved && !m.meets(t)
}

// letGo releases a stranded claim, so a host that provides what the ticket
// needs can take it. A failure is tried again at the next pass.
func (m *Manager) letGo(ctx context.Context, t *tickets.Ticket) {
	if _, err := m.opts.Tickets.Release(ctx, ident.UserPrincipal(), t.ID, m.opts.Machine); err != nil && ctx.Err() == nil {
		m.opts.Logger.Warn("agents: releasing a ticket this host can't start", "ticket", t.ID, "err", err)
	}
}

// wantsAgent reports whether t, as read, should have an agent started:
// workable here, with no live agent, and not taken over by a person.
func (m *Manager) wantsAgent(ctx context.Context, rows *teamflow.Rows, t *tickets.Ticket) bool {
	if m.flow != nil {
		if wf, err := m.flow.OfRows(ctx, rows, t.ID); err == nil && wf != nil && schedulerRoleFor(wf) == "" {
			// A workflow row with no startable role is waiting on a person
			// or a hand-over, not on another agent here.
			return false
		}
	}
	moved, err := m.moved(ctx, rows, []*tickets.Ticket{t}, false)
	if err != nil || !m.isWorkable(ctx, rows, t, moved[t.ID]) || m.lostAssignment(t) {
		return false
	}
	taken, err := m.taken(ctx, t)
	return err == nil && !taken[t.ID]
}

// moved is which of ts were moved to another harness with no agent started
// there yet: work an agent stopped for its successor to carry on. Only those
// it decides something for are asked about: ones in progress or in
// discussion, which nothing else would start, and ones claimed here that
// need what this host lacks (strandedHere); or all of them, for a cordoned
// host, where it decides whether any may start.
func (m *Manager) moved(ctx context.Context, rows *teamflow.Rows, ts []*tickets.Ticket, all bool) (map[ident.TicketID]bool, error) {
	var ids []ident.TicketID
	for _, t := range ts {
		if all || t.Status == tickets.StatusInProgress || t.Status == tickets.StatusDiscussion || m.strandedHere(t, false) {
			ids = append(ids, t.ID)
			continue
		}
		if t.Status == tickets.StatusOpen && m.opts.State != nil && m.flow != nil {
			if wf, err := m.flow.OfRows(ctx, rows, t.ID); err == nil && wf != nil {
				ids = append(ids, t.ID)
			}
		}
	}
	if len(ids) == 0 {
		return map[ident.TicketID]bool{}, nil
	}
	moved, err := m.ticketAgents.Moved(ctx, ids)
	if err != nil && ctx.Err() == nil {
		m.opts.Logger.Warn("agents: checking tickets for moves", "err", err)
	}
	return moved, err
}

// blockedStart reports whether t's blockers would refuse its role's start.
// Such a start fails, gives back its claim and kicks the scheduler, whose
// next pass claims and starts it again, for as long as the blocker stands.
// A rowless ticket is outside the workflow: the default only applies to new
// tickets, never converting an existing one. One already in progress doesn't
// move, nor one in discussion, which keeps its status while the workflow moves on.
func (m *Manager) blockedStart(ctx context.Context, rows *teamflow.Rows, t *tickets.Ticket) bool {
	if m.flow == nil || len(t.BlockedBy) == 0 || t.Status == tickets.StatusInProgress || t.Status == tickets.StatusDiscussion {
		return false
	}
	wf, err := m.flow.OfRows(ctx, rows, t.ID)
	if err != nil {
		return false
	}
	if wf == nil {
		return false
	}
	_, starts := startWorkflowEvent(wf, teamflow.AgentRoleFor(wf), "").(tickets.WorkflowStartWork)
	return starts
}

// isWorkable is workable plus workflow exceptions: a submitted review
// hand-off may start its reviewer while the ticket is still blocked, because
// blockers gate the implementation/merge, not a second pair of eyes; and a
// task review whose reviewer ended without recording a verdict is workable
// again so the scheduler starts a fresh reviewer. A blocked ticket whose
// role's start would move it to in_progress (a dev at dev_ready, a lead at
// lead_intake, epics included) must not start an agent or hold a worker
// slot: blockers refuse that move, so for now a lead doesn't refine a
// blocked epic either.
func (m *Manager) isWorkable(ctx context.Context, rows *teamflow.Rows, t *tickets.Ticket, moved bool) bool {
	if m.blockedStart(ctx, rows, t) {
		return false
	}
	return m.workable(t, moved) || m.reviewNeedsAgent(ctx, rows, t, moved)
}

// reviewNeedsAgent is the review-handoff exception: a submitted review may
// start its reviewer while the ticket is still blocked, and a review-stage
// ticket that lost its reviewer is workable again so a fresh one starts.
func (m *Manager) reviewNeedsAgent(ctx context.Context, rows *teamflow.Rows, t *tickets.Ticket, moved bool) bool {
	if t.ClaimedBy != "" && t.ClaimedBy != m.opts.Machine {
		return false
	}
	if m.flow == nil {
		return false
	}
	if t.Status != tickets.StatusInProgress && !(moved && t.Status == tickets.StatusOpen && len(t.BlockedBy) > 0) {
		return false
	}
	wf, err := m.flow.OfRows(ctx, rows, t.ID)
	if err != nil || wf == nil || !reviewWorkflow(wf) {
		return false
	}
	return !wf.Ctx.ReviewAbandoned && wf.Ctx.ReviewAttempts < tickets.ReviewAttemptLimit
}

func reviewWorkflow(wf *tickets.Workflow) bool {
	return wf != nil && wf.Ctx.Kind == tickets.WorkflowTask && teamflow.RoleFor(wf) == teamflow.RoleReview &&
		(wf.Stage == tickets.StageInReview || wf.Stage == tickets.StageReviewing)
}

func (m *Manager) reviewStage(ctx context.Context, rows *teamflow.Rows, t *tickets.Ticket) bool {
	if m.flow == nil {
		return false
	}
	wf, err := m.flow.OfRows(ctx, rows, t.ID)
	return err == nil && reviewWorkflow(wf)
}

// abandonExhaustedReview stops a review round that used up its reviewer
// attempts without a verdict, records that in shared workflow state and
// tells the user once with the ticket and PR context.
func (m *Manager) abandonExhaustedReview(ctx context.Context, rows *teamflow.Rows, t *tickets.Ticket) bool {
	if m.flow == nil || (t.ClaimedBy != "" && t.ClaimedBy != m.opts.Machine) {
		return false
	}
	wf, err := m.flow.OfRows(ctx, rows, t.ID)
	if err != nil || !reviewExhausted(wf) {
		return false
	}
	res, err := m.flow.Change(ctx, ident.UserPrincipal(), t.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowReviewAbandon{
			WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}},
		},
	})
	if err != nil {
		m.reviewAbandonFailed(ctx, rows, t.ID, err)
		return false
	}
	if res != nil && res.Workflow != nil {
		rows.Put(res.Workflow)
		wf = res.Workflow
	}
	m.tellUser(ctx, "", reviewAbandonedMessage(t, wf))
	return true
}

func reviewExhausted(wf *tickets.Workflow) bool {
	return reviewWorkflow(wf) && !wf.Ctx.ReviewAbandoned && wf.Ctx.ReviewAttempts >= tickets.ReviewAttemptLimit
}

func (m *Manager) reviewAbandonFailed(ctx context.Context, rows *teamflow.Rows, id ident.TicketID, err error) {
	if errors.Is(err, tickets.ErrWorkflowRefused) {
		if cur, gErr := m.flow.Of(ctx, id); gErr == nil && cur != nil {
			rows.Put(cur)
		}
		return
	}
	if ctx.Err() == nil {
		m.opts.Logger.Warn("agents: recording an abandoned review", "ticket", id, "err", err)
	}
}

func reviewAbandonedMessage(t *tickets.Ticket, wf *tickets.Workflow) string {
	prs := make([]string, 0, len(wf.Ctx.PRs))
	for _, pr := range wf.Ctx.PRs {
		if pr.Head != "" {
			prs = append(prs, fmt.Sprintf("%s@%s", pr.ID, pr.Head))
		} else if pr.ID != "" {
			prs = append(prs, pr.ID)
		}
	}
	prText := "no PR recorded"
	if len(prs) > 0 {
		prText = strings.Join(prs, ", ")
	}
	return fmt.Sprintf("slop-bot stopped reviewing ticket %s (%s, PRs: %s): the replacement reviewer also recorded no verdict, so it will not launch another reviewer and the ticket is not approved. Comment on the ticket to ask for another review.", t.ID, wf.Stage, prText)
}

// workable reports whether t, as read, is work for an agent on this
// machine: being prepared, open and unblocked, or moved mid-work (a moved
// ticket's blockers are its new agent's to hear of). It requires what this
// host provides, unless the ticket was moved here, which parked its
// worktrees on this machine.
func (m *Manager) workable(t *tickets.Ticket, moved bool) bool {
	switch {
	case t.Status == tickets.StatusInProgress || t.Status == tickets.StatusDiscussion:
		if !moved {
			return false
		}
	case t.Status != tickets.StatusPreparing && t.Status != tickets.StatusOpen:
		return false
	case t.Status == tickets.StatusOpen && len(t.BlockedBy) > 0:
		return false
	}
	return (t.ClaimedBy == "" || t.ClaimedBy == m.opts.Machine) && (moved || m.meets(t))
}

// taken is which of ts have an agent already, live or taken over by a
// person with `attach --no-resume`, in one query for all of them.
func (m *Manager) taken(ctx context.Context, ts ...*tickets.Ticket) (map[ident.TicketID]bool, error) {
	ids := make([]ident.TicketID, len(ts))
	for i, t := range ts {
		ids[i] = t.ID
	}
	taken, err := m.ticketAgents.Taken(ctx, ids)
	if err != nil && ctx.Err() == nil {
		m.opts.Logger.Warn("agents: checking tickets for agents", "err", err)
	}
	return taken, err
}

// admits reports whether new normal work may start in pool now.
func (m *Manager) admits(pool state.Pool) bool { return m.slots.admits(pool, "") }

// couldStartNew reports whether any pool would admit new work now.
func (m *Manager) couldStartNew() bool {
	if m.admits(state.PoolNormal) || (m.cfg().UrgentPool() && m.admits(state.PoolUrgent)) {
		return true
	}
	for _, p := range m.rolePools() {
		if m.admits(p) {
			return true
		}
	}
	return false
}

// rolePools are the team workflow's pools while a workflow default (global or
// a repo's) is on or a pass has seen workflow rows.
func (m *Manager) rolePools() []state.Pool {
	if !m.cfg().WorkflowDefaultsOn() && !m.workflowInUse.Load() {
		return nil
	}
	return []state.Pool{state.PoolLead, state.PoolDev, state.PoolReview}
}

// poolLimit is pool's max_active from the limits in force.
func (m *Manager) poolLimit(pool state.Pool) int {
	limits := m.concurrency()
	switch pool {
	case state.PoolUrgent:
		return limits.Urgent.MaxActive
	case state.PoolLead:
		return limits.Leads.MaxActive
	case state.PoolDev:
		return limits.Devs.MaxActive
	case state.PoolReview:
		return limits.Reviewers.MaxActive
	default:
		return limits.MaxActive
	}
}

// slotPool is the pool whose slots an agent of pool takes. With the urgent
// pool off (urgent.max_active: 0) that is the normal one, for an agent
// recorded as urgent before the config changed too, which would otherwise
// wait for a slot that can never free.
func (m *Manager) slotPool(pool state.Pool) state.Pool {
	if pool == state.PoolUrgent && !m.cfg().UrgentPool() {
		return state.PoolNormal
	}
	return pool
}

func (m *Manager) autonomy(ctx context.Context) bool {
	on, ok, err := m.opts.State.Settings.Autonomy(ctx)
	if err != nil || !ok {
		return m.cfg().Autonomy.Enabled
	}
	return on
}
