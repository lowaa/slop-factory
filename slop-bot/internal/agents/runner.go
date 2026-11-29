package agents

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// declared is what an agent said, during a turn, it is doing at the turn's
// end: the explicit states that matter most come from the agent, not from
// inference.
type declared string

const (
	declNone     declared = ""
	declAsk      declared = "ask"
	declDiscuss  declared = "discuss"
	declMerge    declared = "ready_to_merge"
	declDone     declared = "done"
	declContinue declared = "continue"
)

// runner is one live agent's actor. Its goroutine (run) owns the
// conversation: it takes the harness's events and every command for the
// agent (a delivery, a tell's interrupt, a verb's declaration, an attach
// beginning, a notice) from one mailbox, one at a time, so no two of them
// interleave and none acts on a runner that has gone. Slow work (stopping
// the conversation for an attach, a park, an end or a drain) runs off it,
// and the actor goes on taking events meanwhile.
//
// An attach stops the conversation and leaves the runner in place, holding
// the agent's slot and taking its verbs from inside the TUI, its actor then
// taking commands alone; the hand-back replaces it with a runner on the
// resumed conversation.
type runner struct {
	m       *Manager
	id      ident.AgentID
	ticket  ident.TicketID
	harness string
	pool    state.Pool
	// conv is nil for an agent that was attached when the daemon started:
	// its conversation is the person's TUI, not ours.
	conv harness.Conversation
	caps harness.Capabilities

	// mail is the actor's mailbox; ctx is its own, the parent of everything
	// it does, cancelled once it has stopped.
	mail   *mailbox
	ctx    context.Context
	cancel context.CancelFunc
	// retired is closed when the slotScheduler lets go of the runner: an
	// actor with no conversation left runs until then.
	retired   chan struct{}
	retireOne sync.Once
	// goneFor is the runner let go of for good (letGo).
	goneFor atomic.Bool
	// deliverAsked is a delivery posted and not yet run (deliverSoon).
	deliverAsked atomic.Bool

	// wtMu makes a new repo's worktree and the end's cleanup one at a time:
	// one made as the cleanup runs would be left behind.
	wtMu sync.Mutex
	// moveMu makes each state move, its record and its announcement, one
	// step: see setStateIf. It is taken before mu, never under it.
	moveMu sync.Mutex
	// mu guards what the actor shares: the slotScheduler counts and parks
	// runners by it, and an attach waits on it.
	mu sync.Mutex
	st state.AgentState
	// since is when the agent entered st: who has waited longest, for
	// parking.
	since   time.Time
	life    lifePhase
	turn    turnPhase
	decl    declared
	summary string
	// attachHolder is who is attaching, for a second attach's refusal.
	attachHolder string
	// holdsSlot carries an attached agent's slot into its first turn after
	// the hand-back, so it can't lose it to new work in between.
	holdsSlot bool
	// adoptedSession is a TUI session that outlived a daemon restart and was
	// taken back as it ran: a person may be in it, so it is never parked.
	adoptedSession bool
	// personIn is a person found in its TUI session when a park tried to
	// stop it: it isn't parked again until its next turn.
	personIn bool
	// joinable says a person attaches by joining conv's session (a TUI),
	// which runs on through the attach instead of stopping.
	joinable bool
	// redeliver is when a delivery held for a person in the session is
	// tried again (nil when none is); only the actor touches it. retrying
	// says one is due, for those off the actor.
	redeliver <-chan time.Time
	retrying  bool
	// joinedExit and rejoined settle which came first for a joined session:
	// its exit (the hand-back resumes it) or its hand-back (an exit is then
	// a crash). See runner.joined.
	joinedExit, rejoined bool
	// dirty is a state memory has that its record couldn't be given; the
	// actor writes it again (rewrite, after rewriteBackoff), and so does
	// the drain, until it goes.
	dirty          bool
	recorded       state.AgentState
	rewrite        <-chan time.Time
	rewriteBackoff time.Duration
	// exited is closed when the conversation's events end; stopped, when
	// the actor has stopped taking commands.
	exited  chan struct{}
	stopped chan struct{}
}

// newRunner is a runner whose actor hasn't started (see start).
func newRunner(m *Manager, a *adoption) *runner {
	since := a.since
	if since.IsZero() {
		since = m.opts.Clock.Now()
	}
	r := &runner{m: m, id: a.id, ticket: a.ticket, harness: a.harness, pool: a.pool, st: a.st, since: since,
		decl: a.decl, summary: a.summary, holdsSlot: a.holdsSlot,
		mail: newMailbox(), retired: make(chan struct{}), exited: make(chan struct{}), stopped: make(chan struct{}),
		recorded: a.st}
	if a.started != nil {
		r.conv, r.caps = a.conv, a.caps
	} else {
		close(r.exited) // nothing of ours runs
	}
	r.ctx, r.cancel = context.WithCancel(context.WithoutCancel(m.base))
	return r
}

// enter moves the runner's life to to, if the table allows it from where
// it is, and reports whether it did. Call it holding mu.
func (r *runner) enterLocked(to lifePhase) bool {
	if !canEnter(r.life, to) {
		return false
	}
	r.life = to
	return true
}

func (r *runner) enter(to lifePhase) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.enterLocked(to)
}

// leave gives up from (an attach, a done, a park), back to live: unless
// something has overtaken it (a drain, an end), which stands.
func (r *runner) leave(from lifePhase) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.leaveLocked(from)
}

func (r *runner) leaveLocked(from lifePhase) {
	if r.life == from {
		r.life = live
	}
}

func (r *runner) phase() lifePhase {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.life
}

func (r *runner) isEnding() bool {
	p := r.phase()
	return p == ending || p == finishing
}

func (r *runner) isStopping() bool { return r.phase().stopping() }

func (r *runner) inTurn() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.turn == turning
}

// active reports whether the runner holds a slot: in a turn, starting, or
// attached (a person is working it). Waiting agents keep their process but
// not a slot.
func (r *runner) active() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.turn == turning || r.life == attaching || r.holdsSlot || r.st == state.StateStarting || r.st == state.StateAttached
}

// call has the actor handle ev and waits for what it came to, or for ctx.
// It reports false, ev not handled, once the actor has stopped: the runner
// has gone, and what was for it is the next one's. Only code off the actor
// calls it.
func (r *runner) call(ctx context.Context, ev *agentEvent) (agentResult, bool) {
	ev.ctx = ctx
	ev.done = make(chan agentResult, 1)
	if !r.mail.post(ev) {
		return agentResult{}, false
	}
	select {
	case res := <-ev.done:
		return res, !res.dropped
	case <-r.stopped:
		// Stopped with ev still queued: it is never handled.
		select {
		case res := <-ev.done:
			return res, !res.dropped
		default:
			return agentResult{}, false
		}
	case <-ctx.Done():
		// Withdrawn, unless the actor has begun it: a caller told it failed
		// mustn't find it done later (an attach beginning, say, with
		// nobody left to carry it on). Begun, it is waited for.
		if ev.withdraw() {
			return agentResult{}, false
		}
		res := <-ev.done
		return res, !res.dropped
	}
}

// post queues ev for the actor without waiting, reporting false once the
// actor has stopped. Its ctx, if unset, is the actor's own.
func (r *runner) post(ev *agentEvent) bool { return r.mail.post(ev) }

// letGo is the runner let go of for good (forgotten, or replaced): it
// acts on nothing more posted to it, and retires.
func (r *runner) letGo() {
	r.goneFor.Store(true)
	r.retire()
}

// retire tells the actor the slotScheduler has let go of the runner. One
// with a conversation still running stops once it has exited.
func (r *runner) retire() { r.retireOne.Do(func() { close(r.retired) }) }

// keepsTaking reports whether the actor goes on taking commands once its
// conversation has gone: an attached agent's does, until the hand-back
// replaces it, since its verbs come from the person's TUI.
func (r *runner) keepsTaking() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.st == state.StateAttached || r.life == attaching
}

// stopConv stops the conversation for good, if this runner has one. A TUI
// driver won't type its quit while a person is in the session; the agent
// is ending regardless (its ticket is done or gone), so the session is
// killed instead, or the stop would wait for the person forever.
func (r *runner) stopConv(ctx context.Context, force bool) {
	if r.conv == nil {
		return
	}
	if err := r.conv.Stop(ctx, force); errors.Is(err, harness.ErrAttached) {
		r.m.opts.Logger.Info("agents: ending a session a person is in", "agent", r.id)
		_ = r.conv.Stop(ctx, true)
	}
}

func (r *runner) state() state.AgentState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.st
}

// setState moves the agent and records it. A no-op when it's already there.
func (r *runner) setState(ctx context.Context, to state.AgentState, reason string) {
	r.setStateIf(ctx, func(state.AgentState) bool { return true }, to, reason)
}

// setStateIf is setState while ok holds of the current state, and reports
// whether it held. A move worked out from a slower read (the ticket's
// status, the agent's open asks) must not clobber one made meanwhile: an
// attach landing then would be undone, and its hand-back find the agent not
// attached.
//
// Moves are one at a time per agent (moveMu), each recorded before it is
// made in memory, so state.db's history is in the order the agent moved:
// two moves racing could otherwise land in the store the other way round,
// leaving it at the one memory had left. A move the transition table
// forbids is refused, and logged as the bug it is. A record that fails is
// logged, and the move is still made and announced: the agent's life goes
// on, and its next move, written unconditionally, puts the record right.
func (r *runner) setStateIf(ctx context.Context, ok func(state.AgentState) bool, to state.AgentState, reason string) bool {
	// Run last, once moveMu is let go: the rewrite takes it again.
	var offActor bool
	defer func() {
		if offActor {
			r.rewriteOffActor(ctx)
		}
	}()
	r.moveMu.Lock()
	defer r.moveMu.Unlock()
	from := r.state()
	switch {
	case !ok(from):
		return false
	case from == to:
		return true
	case !canMove(from, to):
		r.m.opts.Logger.Error("agents: refusing a move the agent's states don't allow", "agent", r.id, "was", from, "to", to, "why", reason)
		return false
	}
	_, err := r.m.states.SetState(ctx, &state.Transition{Agent: r.id, To: to, Reason: reason})
	if err != nil {
		r.m.opts.Logger.Warn("agents: recording a state", "agent", r.id, "to", to, "err", err)
	}
	r.mu.Lock()
	r.st, r.since = to, r.m.opts.Clock.Now()
	r.dirty = err != nil
	if err == nil {
		r.recorded = to
	}
	r.mu.Unlock()
	// An idle or parked agent may not move again for a long time, and a
	// restart meanwhile would start it from the stale record: the actor
	// writes it again until it goes. One whose actor has stopped (an ended
	// agent's last move, after its conversation has exited and its actor
	// with it) is written again here, once it is announced, a bounded
	// number of times.
	offActor = err != nil && (r.hasExited() || !r.post(&agentEvent{kind: evRecordFailed}))
	r.m.event(ctx, EventState, r.id, r.ticket, &api.StatePayload{From: string(from), To: string(to), Reason: reason})
	if to.Ends() {
		r.m.retain(ctx, r.id)
	}
	r.m.Kick()
	return true
}

// How a state record that failed is written again.
const (
	rewriteFirst = time.Second
	rewriteMax   = time.Minute
)

// armRewrite has the actor write a dirty record again, backing off between
// tries. Call it on the actor.
func (r *runner) armRewrite() {
	if r.rewrite != nil {
		return
	}
	r.rewriteBackoff = min(max(2*r.rewriteBackoff, rewriteFirst), rewriteMax)
	r.rewrite = r.m.opts.Clock.After(r.rewriteBackoff)
}

// rewriteOffActor writes a failed record again for a runner whose actor
// has stopped, backing off between tries, until it goes, rewriteTries run
// out, or the daemon stops (whose drain has flushed what it could).
func (r *runner) rewriteOffActor(ctx context.Context) {
	ctx = context.WithoutCancel(ctx)
	backoff := time.Duration(0)
	for range rewriteTries {
		backoff = min(max(2*backoff, rewriteFirst), rewriteMax)
		wait := r.m.opts.Clock.After(backoff)
		if f := r.m.rewriteWaiting.Load(); f != nil {
			(*f)(r.id)
		}
		select {
		case <-wait:
		case <-r.m.stop:
			r.flushRecord(ctx)
			return
		}
		if r.flushRecord(ctx) {
			return
		}
	}
}

func (r *runner) isDirty() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.dirty
}

// hasExited reports whether the conversation's events have ended.
func (r *runner) hasExited() bool {
	select {
	case <-r.exited:
		return true
	default:
		return false
	}
}

// rewriteTries bounds rewriteOffActor: past it the record stays as it was,
// and the next start goes by it.
const rewriteTries = 8

// flushRecord writes the state memory has to a record that failed to take
// it, and reports whether the record is now right.
func (r *runner) flushRecord(ctx context.Context) bool { return r.flushRecordErr(ctx) == nil }

// flushRecordErr is flushRecord, saying why a record stays unwritten.
func (r *runner) flushRecordErr(ctx context.Context) error {
	r.moveMu.Lock()
	defer r.moveMu.Unlock()
	r.mu.Lock()
	dirty, st, recorded := r.dirty, r.st, r.recorded
	r.mu.Unlock()
	if !dirty {
		return nil
	}
	// Only over the state this runner last recorded: a record moved on
	// since is a newer runner's (a recovery's, a hand-back's), not to be
	// put back.
	try, cancel := context.WithTimeout(ctx, storeWriteTimeout)
	defer cancel()
	_, err := r.m.states.SetState(try, &state.Transition{Agent: r.id, From: recorded, To: st, Reason: "recorded again after a failed write"})
	if errors.Is(err, state.ErrConflict) || errors.Is(err, state.ErrEnded) {
		r.mu.Lock()
		r.dirty = false
		r.mu.Unlock()
		return nil
	}
	if err != nil {
		r.m.opts.Logger.Warn("agents: recording a state again", "agent", r.id, "to", st, "err", err)
		return err
	}
	r.mu.Lock()
	r.dirty, r.recorded = false, st
	r.mu.Unlock()
	if f := r.m.rewritten.Load(); f != nil {
		(*f)(r.id)
	}
	return nil
}

// declare records what the agent says it is doing at the end of this turn.
func (r *runner) declare(d declared, summary string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.decl, r.summary = d, summary
}

// consume clears the declaration a turn end acted on, unless the agent has
// made a new one since it was read.
func (r *runner) consume(d declared) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.decl == d {
		r.decl, r.summary = declNone, ""
	}
}

// run is the actor: it takes the conversation's events and its mailbox's
// commands until the conversation has exited and nothing is left for it to
// take (see keepsTaking), or, for one that keeps taking, until it is
// retired. Stall detection runs on the injected clock, re-armed by every
// event; a stall_after of 0 turns it off, and its channel is then nil,
// never ready.
func (r *runner) run() {
	defer func() {
		r.mail.close()
		// A failed record whose rewrite was queued, or not yet due, when
		// the conversation ended: tried once more now, bounded. Past that
		// the next start goes by the record as it is.
		if r.isDirty() {
			flush, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), ForceStopGrace)
			if err := r.flushRecordErr(flush); err != nil {
				r.m.opts.Logger.Error("agents: a state record that failed to write is left as it was", "agent", r.id, "to", r.state(), "err", err)
			}
			cancel()
		}
		r.cancel()
		close(r.stopped)
	}()
	l := &actorLoop{r: r, retired: r.retired, stallAfter: r.m.opts.Config.Agents.StallAfter.D()}
	if r.conv != nil {
		l.events = r.conv.Events()
	}
	l.armStall()
	for !l.done() {
		l.step()
	}
}

// actorLoop is what run waits on: the conversation's events while it has
// them, the mailbox, the runner's retirement, and the actor's timers.
type actorLoop struct {
	r          *runner
	events     <-chan harness.Event
	retired    <-chan struct{}
	stall      <-chan time.Time
	stallAfter time.Duration
}

func (l *actorLoop) armStall() {
	l.stall = nil
	if l.stallAfter != 0 && l.events != nil {
		l.stall = l.r.m.opts.Clock.After(l.stallAfter)
	}
}

// done reports whether the actor has nothing left to take.
func (l *actorLoop) done() bool {
	return l.events == nil && (l.retired == nil || !l.r.keepsTaking())
}

// step waits for one thing to happen, and dispatches what it brings.
func (l *actorLoop) step() {
	r := l.r
	select {
	case ev, ok := <-l.events:
		if !ok {
			l.events, l.stall, r.redeliver = nil, nil, nil
			close(r.exited)
			return
		}
		l.armStall()
		r.dispatch(&agentEvent{kind: evHarness, harness: &ev})
	case <-r.mail.ready:
		for _, ev := range r.mail.take() {
			r.dispatch(ev)
		}
	case <-l.retired:
		l.retired = nil
	case <-l.stall:
		l.armStall()
		r.dispatch(&agentEvent{kind: evStallDue})
	case <-r.redeliver:
		r.redeliver = nil
		r.dispatch(&agentEvent{kind: evRedeliverDue})
	case <-r.rewrite:
		r.rewrite = nil
		r.dispatch(&agentEvent{kind: evRewriteDue})
	}
}

// stalled is the clock saying a turn has gone quiet. A person in a joined
// session is the one at work: quiet isn't stalled.
func (r *runner) stalled(ctx context.Context, after time.Duration) {
	if st := r.state(); r.active() && st != state.StateStalled && st != state.StateAttached {
		r.setState(ctx, state.StateStalled, fmt.Sprintf("no activity for %s", after))
		r.m.tellUser(ctx, r.id, fmt.Sprintf("agent %s (ticket %s) has gone quiet for %s mid-turn: `slop-bot events` shows its last activity, "+
			"and `slop-bot tell --interrupt %s ...` stops the turn and steers it.", r.id, r.ticket, after, r.id))
	}
}

func (r *runner) handle(ctx context.Context, ev *harness.Event) {
	// A limit is recorded before its event, so whoever sees the event (a
	// test, `status`) finds it in effect.
	if ev.Kind == harness.LimitReport && ev.Limit != nil {
		r.m.reportLimit(ctx, r, ev.Limit)
	}
	// Likewise a completed turn resets the recovery count before its event:
	// it shows the harness works again after a recovery. A failed one
	// doesn't: a resume that can't find its session reports one (Claude Code
	// does) just before it exits, and counting that as working would resume
	// the agent for ever.
	if ev.Kind == harness.TurnEnded && ev.Outcome == harness.TurnCompleted {
		if err := r.m.opts.State.Agents.ResetRecoveries(ctx, r.id); err != nil {
			r.m.opts.Logger.Debug("agents: resetting recoveries", "agent", r.id, "err", err)
		}
	}
	// The conversation's own events go in the log first, so `slop-bot watch`
	// shows a turn ending before the state it leads to. Ready and Exited
	// aren't the conversation: the states say them.
	if ev.Kind != harness.Ready && ev.Kind != harness.Exited {
		r.m.event(ctx, string(api.HarnessEvent(string(ev.Kind))), r.id, r.ticket, eventPayload(ev))
	}
	switch ev.Kind {
	case harness.TurnStarted:
		r.turnStarted(ctx)
	case harness.ToolStarted, harness.ToolEnded, harness.Text:
		r.activeAgain(ctx)
	case harness.TurnEnded:
		r.mu.Lock()
		// Settling until turnEnded returns: what it does next (a delivery,
		// a nudge) isn't visible until then, so it mustn't be parked.
		r.turn = settling
		r.mu.Unlock()
		r.turnEnded(ctx, ev)
		r.mu.Lock()
		if r.turn == settling {
			r.turn = noTurn
		}
		r.mu.Unlock()
		r.m.Kick()
	case harness.Exited:
		r.exitedWith(ctx, ev)
	}
}

// turnStarted is the conversation's turn starting: the agent is working
// (or refining), unless a person holds it.
func (r *runner) turnStarted(ctx context.Context) {
	r.mu.Lock()
	r.turn, r.personIn = turning, false
	r.mu.Unlock()
	// A person's turn in a joined session leaves the agent attached.
	if r.state() != state.StateAttached {
		r.setStateIf(ctx, notAttached, r.workingState(ctx), "turn started")
	}
}

// activeAgain is a stalled agent's conversation showing life.
func (r *runner) activeAgain(ctx context.Context) {
	if r.state() == state.StateStalled {
		r.setStateIf(ctx, isStalled, r.workingState(ctx), "active again")
	}
}

func notAttached(s state.AgentState) bool { return s != state.StateAttached }
func isStalled(s state.AgentState) bool   { return s == state.StateStalled }

// workingState is refining while the ticket is still being prepared, and
// working once it's open.
func (r *runner) workingState(ctx context.Context) state.AgentState {
	t, err := r.m.opts.Tickets.Get(ctx, r.ticket)
	if err == nil && (t.Status == tickets.StatusPreparing || t.Status == tickets.StatusDiscussion) {
		return state.StateRefining
	}
	return state.StateWorking
}

func (r *runner) turnEnded(ctx context.Context, ev *harness.Event) {
	// The declaration is read here, not cleared when a turn starts: the
	// agent's CLI call can land before this goroutine has even seen the
	// turn start. It is cleared only once acted on, so messages that
	// pre-empt it with another turn don't lose it.
	r.mu.Lock()
	decl, summary, stopping := r.decl, r.summary, r.life.quiet()
	// Joined by a person (a TUI attach): the person is driving, and what
	// the agent declared is acted on at the hand-back, as after a hand-over.
	joined := r.st == state.StateAttached
	r.mu.Unlock()
	if joined {
		return
	}
	if decl == declDone {
		err := r.m.finish(ctx, r, summary)
		if err == nil {
			return
		}
		r.consume(declDone)
		decl = declNone
		r.m.enqueueNotice(ctx, r, fmt.Sprintf("`done` didn't go through: %v. The ticket isn't finished: carry on, "+
			"or say what you're waiting for.", err))
	}
	// Draining for a daemon stop or an attach: start nothing new. The agent
	// keeps its state and what it declared, so a resume knows it was
	// mid-work and says so, and an ask still stands after the hand-back.
	if stopping {
		return
	}
	// Messages that arrived during a turn the harness couldn't steer go now,
	// as the next turn.
	if r.m.deliverPending(ctx, r) {
		return
	}
	r.consume(decl)
	r.settle(ctx, decl, ev)
}

// settle is the state a turn leaves the agent in when nothing is waiting
// to be delivered. What it waits on is read from where that is recorded
// (its open asks, its ticket), not only from this turn's declaration: a
// declaration made in an earlier turn still holds, and one already
// answered doesn't.
//
// Its reads leave room for a person to join the session (a TUI attach) in
// the meantime, so each move is made only if the agent isn't attached.
func (r *runner) settle(ctx context.Context, decl declared, ev *harness.Event) {
	asks, err := r.m.opts.State.Messages.OpenAsksFrom(ctx, r.id)
	if err == nil && len(asks) > 0 {
		r.setStateIf(ctx, notAttached, state.StateWaitingUser, "asked the user")
		return
	}
	t, err := r.m.opts.Tickets.Get(ctx, r.ticket)
	if err == nil && t.Status == tickets.StatusDiscussion {
		r.setStateIf(ctx, notAttached, state.StateDiscussion, "raised a discussion")
		return
	}
	if decl == declMerge {
		r.setStateIf(ctx, notAttached, state.StateWaitingMerge, "ready to merge")
		return
	}
	switch {
	case ev.Outcome == harness.TurnInterrupted:
		// A person interrupted it: wait for them, don't nudge.
		r.setStateIf(ctx, notAttached, state.StateIdle, "interrupted")
	case ev.Outcome == harness.TurnFailed:
		if r.setStateIf(ctx, notAttached, state.StateStalled, "turn failed: "+ev.Text) {
			r.m.tellUser(ctx, r.id, fmt.Sprintf("agent %s (ticket %s): its turn failed: %s", r.id, r.ticket, ev.Text))
		}
	case err == nil && len(t.BlockedBy) > 0:
		// Told to wait for its blockers, it does: slop-bot wakes it when
		// they are done.
		r.setStateIf(ctx, notAttached, state.StateIdle, "waiting on its ticket's blockers")
	default:
		r.m.nudge(ctx, r)
	}
}

func (r *runner) exitedWith(ctx context.Context, ev *harness.Event) {
	// Whatever ends here, the messages the session held are the next one's.
	r.requeue(ctx, r.conv.Undelivered())
	r.mu.Lock()
	stopping := r.life.quiet()
	// Not if a hand-back has claimed the session (joined): it is no longer
	// the person's, and this exit a crash like any other.
	joined := r.st == state.StateAttached && !r.rejoined
	r.joinedExit = joined
	r.mu.Unlock()
	if stopping {
		return
	}
	if joined {
		// The person quit the TUI they joined. The agent stays attached,
		// its runner with nothing running, like one handed over: the
		// hand-back, when the person's tmux client ends with the session,
		// resumes the conversation.
		r.m.event(ctx, EventJoinedExit, r.id, r.ticket, &api.JoinedExitPayload{Exit: ev.ExitCode})
		return
	}
	// A runner already let go of (a hand-back that gave up waiting for this
	// exit recovered the agent itself) has nothing more to do: forgetting
	// the agent by its id now would drop the runner that replaced it.
	if cur, ok := r.m.runner(r.id); !ok || cur != r {
		return
	}
	to := state.StateExited
	if ev.ExitCode != 0 {
		to = state.StateCrashed
	}
	r.setState(ctx, to, fmt.Sprintf("exit %d", ev.ExitCode))
	msg := fmt.Sprintf("agent %s (ticket %s) exited with status %d", r.id, r.ticket, ev.ExitCode)
	if ev.Err != nil {
		msg += ": " + ev.Err.Error()
	}
	r.m.tellUser(ctx, r.id, msg+"; slop-bot is resuming it")
	r.m.forget(r.id)
	r.m.goRecover(r)
}

// shutdown lets go of the conversation for a daemon stop. One whose session
// outlives the daemon (a TUI's) is let go of as it is, mid-turn or with a
// person in it, for the next daemon to adopt; any other finishes its turn
// and stops, resumable by id.
//
// It is bounded: once ctx is done, a conversation not yet stopped is
// forced (its graceful stop may not return at all, if the harness ignores
// it), and one that still hasn't exited ForceStopGrace later is reported,
// so the daemon never waits on a harness for ever.
func (r *runner) shutdown(ctx context.Context) error {
	r.enter(draining)
	// Whatever the stop comes to, a record that failed is tried once more,
	// bounded: the next start goes by it.
	defer func() {
		flush, cancel := context.WithTimeout(context.WithoutCancel(ctx), ForceStopGrace)
		defer cancel()
		r.flushRecord(flush)
	}()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		if lasting, ok := r.conv.(harness.Lasting); ok {
			select {
			case <-r.exited:
			default:
				_ = lasting.Close()
				r.requeue(ctx, r.conv.Undelivered())
			}
		} else {
			r.stopConv(ctx, false)
		}
		<-r.exited
	}()
	select {
	case <-stopped:
		return nil
	case <-ctx.Done():
	}
	if r.conv != nil {
		force, cancel := context.WithTimeout(context.WithoutCancel(ctx), ForceStopGrace)
		defer cancel()
		go func() { _ = r.conv.Stop(force, true) }()
	}
	select {
	case <-r.exited:
		return nil
	case <-r.m.opts.Clock.After(ForceStopGrace):
		r.m.opts.Logger.Error("agents: a conversation didn't exit when forced to stop", "agent", r.id)
		return fmt.Errorf("agents: agent %s's conversation didn't exit when forced to stop", r.id)
	}
}

// requeue queues again the messages an ended or let-go conversation held,
// which were marked delivered when it took them, so the next session
// delivers them.
func (r *runner) requeue(ctx context.Context, held []*harness.Message) {
	if len(held) == 0 {
		return
	}
	var ids []int64
	for _, msg := range held {
		ids = append(ids, msg.IDs...)
	}
	if err := r.m.opts.State.Messages.Requeue(context.WithoutCancel(ctx), ids); err != nil {
		r.m.opts.Logger.Warn("agents: queueing held messages again", "agent", r.id, "err", err)
	}
}

func eventPayload(ev *harness.Event) *api.HarnessPayload {
	p := &api.HarnessPayload{Tool: ev.Tool, Outcome: string(ev.Outcome)}
	if ev.Usage != nil {
		p.InputTokens, p.OutputTokens = ev.Usage.InputTokens, ev.Usage.OutputTokens
	}
	if ev.Text != "" {
		// The log is for following what an agent does, not its full
		// output: that is the transcript's.
		p.Text, p.Truncated = transcript.Cut(ev.Text, eventTextLimit)
	}
	if ev.Limit != nil {
		p.UsedPercent, p.Window, p.ResetsAt = ev.Limit.UsedPercent, ev.Limit.Window, ev.Limit.ResetsAt
	}
	return p
}

// eventTextLimit bounds the text an event carries.
const eventTextLimit = 2000
