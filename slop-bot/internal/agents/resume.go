package agents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/briefing"
	"github.com/lowaa/slop-factory/slop-bot/internal/hosts"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// resume runs the machine's ResumeConv: the agent's conversation brought
// back by id, or a session that outlived the daemon taken back as it runs
// (e.Adopt: a recovery, an unpark or a restart, whose start already holds
// the ticket's start place). A hand-back's resume holds that place itself,
// as a start does, waiting out one in flight; and the session it replaces
// (a joined one the person quit) must have gone before the new one starts
// under its name. It is bounded, and cancelled by Stop, as a start is.
//
// Resumed is posted before the new conversation's events are pumped: the
// machine drops them until then.
func (a *agent) resume(ctx context.Context, w *agentWork, e agentfsm.ResumeConv) (agentfsm.Event, bool) {
	d := a.deps
	failed := func(err error) (agentfsm.Event, bool) {
		if d.base.Err() != nil {
			// Cut short by the daemon stopping, not a failure of the agent's:
			// the machine hears so ahead of it, if the stop's own word hasn't
			// come, and leaves the agent for the next start.
			a.post(agentfsm.StopBegun{When: a.now()})
		}
		return agentfsm.ResumeFailed{When: a.now(), Gen: e.Gen, Err: resumeFailure(e, err), Keep: errors.Is(err, hosts.ErrElsewhere)}, true
	}
	unbounded, end := context.WithCancel(ctx)
	defer end()
	defer context.AfterFunc(d.base, end)()
	ctx, cancel := withTimeout(unbounded, d.clock, d.startTimeout)
	defer func() { cancel() }()
	if !e.Adopt {
		// The start's own bound, from when its place was had: waiting out
		// a start in flight doesn't spend the resume's.
		startCtx, done, err := d.host.claimStart(ctx, a.ticket, a.pool)
		if err != nil {
			return failed(err)
		}
		defer done()
		ctx = startCtx
		if old := a.session(); old != nil {
			select {
			case <-old.exited:
			case <-ctx.Done():
				return failed(fmt.Errorf("its old session hasn't gone: %w", ctx.Err()))
			}
		}
	}
	rec, err := a.deps.stores.records.Get(ctx, a.id)
	if err != nil {
		return failed(err)
	}
	var (
		s       *started
		adopted bool
	)
	if e.Adopt {
		s, adopted, err = a.adoptConv(unbounded, rec, e.AdoptOnly)
		// It may have waited past the bound: what is left has one of its own.
		cancel()
		ctx, cancel = withTimeout(unbounded, d.clock, d.startTimeout)
	} else {
		s, err = d.recovery.start(ctx, rec)
	}
	if err != nil {
		return failed(err)
	}
	if s == nil {
		a.pausedDead(ctx, rec, e)
		return agentfsm.ResumeFailed{When: a.now(), Gen: e.Gen, NoSession: true}, true
	}
	sess := newSession(s, e.Gen)
	if err := d.host.takeOn(ctx, a, sess); err != nil {
		return failed(err)
	}
	was := ""
	// A harness whose protocol reports the id (Codex, pi) could hand back a
	// different one; the next restart must resume the one now running.
	if got := s.conv.Ref().ID; !e.Adopt && got != rec.ConversationID {
		d.logger.Warn("agents: the conversation id changed across an attach", "agent", a.id, "was", rec.ConversationID, "now", got)
		was = rec.ConversationID
	}
	if e.Adopt {
		lost := a.settleAsks(ctx, s.conv, adopted)
		_ = a.resumeNote(ctx, rec.State, adopted, e.Note, lost)
	}
	a.tellChanged(ctx, s.notice)
	ev := agentfsm.Resumed{When: a.now(), Gen: e.Gen, Adopted: adopted, ConversationWas: was}
	ev.InTurn, ev.Refining = a.takenBackInTurn(ctx, s.conv, adopted)
	a.post(ev)
	// In step with whatever its ticket did meanwhile (repos added while a
	// person had it, say, which its machine couldn't take with nothing
	// running): after Resumed, which its machine must have first, a dead
	// agent dropping what it hears.
	d.host.syncNow(ctx, a.ticket)
	a.pump(w, sess, e.Gen)
	return nil, false
}

// adoptConv takes the agent's session back, or starts one that resumes its
// conversation. A ticket that can't be read says nothing of the agent: it
// waits, for as long as that takes, and isn't given up on. Each try has a
// start's time.
func (a *agent) adoptConv(ctx context.Context, rec *state.Agent, adoptOnly bool) (s *started, adopted bool, err error) {
	try := func() (*started, bool, error) {
		ctx, cancel := withTimeout(ctx, a.deps.clock, a.deps.startTimeout)
		defer cancel()
		return a.deps.recovery.resumeConv(ctx, rec, adoptOnly)
	}
	for wait := time.Duration(0); ; {
		s, adopted, err = try()
		if !errors.Is(err, tickets.ErrUnreachable) || !a.whenReachable(ctx, &wait) {
			return s, adopted, err
		}
	}
}

// pausedDead leaves an agent with no process as it is, its host draining:
// what its resume would have told it waits for the resume it gets later, and
// queues it for that. A dead agent restored for its recovery takes its live
// place here, as its adopted conversation would have.
func (a *agent) pausedDead(ctx context.Context, rec *state.Agent, e agentfsm.ResumeConv) {
	lost := a.settleAsks(ctx, nil, false)
	a.deps.slots.keep(a, true)
	if a.resumeNote(ctx, rec.State, false, e.Note, lost) {
		a.deps.slots.enqueue(a)
	}
}

// takenBackInTurn reports whether conv is a session taken back as it ran,
// mid-turn, and whether that turn refines the ticket.
func (a *agent) takenBackInTurn(ctx context.Context, conv harness.Conversation, adopted bool) (inTurn, refining bool) {
	t, ok := conv.(harness.TurnTeller)
	if !adopted || !ok || !t.InTurn() {
		return false, false
	}
	return true, a.refining(ctx)
}

// resumeFailure is why a resume failed, as the machine records it. A
// hand-back's is the failure itself; any other gives the agent up, saying
// when.
func resumeFailure(e agentfsm.ResumeConv, err error) string {
	if !e.Adopt {
		return err.Error()
	}
	switch e.Note {
	case restartedNote:
		return notResumed(" after a restart", err)
	case recoveredNote:
		return notResumed("", err)
	}
	return notResumed(" after it was parked", err)
}

// resumeNote tells a resumed agent why its last turn may have been cut
// short: a session taken back as it ran, that whatever it told slop-bot
// meanwhile was lost; one resumed by id, the note it was resumed with. An
// unparked agent (no note) was between turns: nothing was cut short. One
// resumed by id that lost a permission request it waited on (lostAsk) was
// mid-turn, whatever its record says. It reports whether it told it.
func (a *agent) resumeNote(ctx context.Context, was state.AgentState, adopted bool, note string, lostAsk bool) (told bool) {
	_, cutShort := resumedState(was)
	cutShort = cutShort || (lostAsk && !adopted)
	switch {
	case adopted && cutShort:
		note = adoptedNote
	case !adopted && note != "" && (cutShort || note == recoveredNote):
	default:
		return false
	}
	// Queued before the resume says it has landed, whose delivery takes
	// it; one that can't be is the outbox's.
	if op := a.noticeOp(note); !a.pay(ctx, op) {
		a.hand(op)
	}
	return true
}

// resumedState is the state a resumed agent starts in, and whether its
// last turn may have been cut short. A waiting agent goes on waiting; a
// dead one is idle until it is told it was resumed.
func resumedState(was state.AgentState) (state.AgentState, bool) {
	switch was {
	case state.StateWaitingUser, state.StateDiscussion, state.StateWaitingMerge, state.StateIdle:
		return was, false
	case state.StateCrashed, state.StateExited:
		return state.StateIdle, true
	}
	return was, true
}

// resumeAndWait gives the agent ev (a Resume, or the SlotServed that
// unparks it) and waits for the resume it starts to settle, on the
// caller's goroutine: a start, which holds the ticket's start place
// meanwhile.
// tellChanged tells the resumed agent what changed of its permissions since
// its briefing was frozen (briefing.Ensure), if anything did. It is queued
// before the resume says it has landed, as resumeNote's is, and only then
// recorded as told: a resume cut short before it tells it again.
func (a *agent) tellChanged(ctx context.Context, notice *briefing.Notice) {
	if notice == nil {
		return
	}
	if op := a.noticeOp(notice.Text); !a.pay(ctx, op) {
		a.hand(op)
	}
	if err := notice.Told(); err != nil {
		// The agent was told; a lost record only has it told again.
		a.deps.logger.Warn("agents: recording a permission notice as told", "agent", a.id, "err", err)
	}
}

func (a *agent) resumeAndWait(ctx context.Context, ev agentfsm.Event) (*agentStatus, error) {
	// Given whatever ctx says: the resume it starts runs on the agent's
	// work, bounded, and cancelled by Stop, as a start is.
	if err := a.fire(context.WithoutCancel(ctx), ev); err != nil {
		return a.status.Load(), err
	}
	// Waited for past ctx's own bound, as the start must hold the ticket's
	// place until the resume has settled (the resume's bound starts after
	// the start's), but not past Stop: the stop then waits on the agent
	// itself, which its fence shuts down, not on the start too, which
	// would spend its grace twice over.
	wait, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	defer context.AfterFunc(a.deps.base, cancel)()
	st, err := a.await(wait, func(st *agentStatus) bool { return !st.Resuming || st.Ended })
	// And until the event that settled it is done: its delivery, which
	// takes the slot this start holds, comes after the status.
	a.handled(wait)
	if err == nil && st.Ended {
		a.awaitEnd(ctx)
	}
	return st, err
}

// fireToEnd gives the agent ev, which ends it, and waits for its end's work
// (its cleanup, and the ticket of one given up on), so the start the
// caller holds keeps the ticket's place until the ticket is settled.
func (a *agent) fireToEnd(ctx context.Context, ev agentfsm.Event) {
	if err := a.fire(ctx, ev); err != nil {
		return
	}
	if st := a.status.Load(); st.Ended {
		a.awaitEnd(ctx)
	}
}

// awaitEnd waits for an ended agent's end work to be done.
func (a *agent) awaitEnd(ctx context.Context) {
	select {
	case <-a.endDone:
	case <-a.actor.Done():
	case <-ctx.Done():
	}
}

// recover resumes an agent whose harness died, up to recoveryLimit times in
// a row; past that (its machine's count), or when the resume fails,
// slop-bot gives up on it.
func (m *Manager) recover(ctx context.Context, id ident.AgentID) {
	a, ok := m.agentOf(id)
	if !ok {
		if a, ok = m.restoreDead(ctx, id); !ok {
			return
		}
	}
	v := m.recovery.verdict(ctx, id)
	switch v.kind {
	case recoverEnd:
		a.fireToEnd(ctx, agentfsm.End{When: a.now(), Reason: v.why})
	case recoverResume:
		_, _ = a.resumeAndWait(ctx, agentfsm.Resume{When: a.now(), Note: v.note, Recovery: true, AdoptOnly: m.slots.paused(a.ticket)})
	}
}

// restoreDead restores the machine of agent id from its record, for its
// recovery, when this daemon runs none for it: nothing to restore for one
// that isn't there or has ended.
func (m *Manager) restoreDead(ctx context.Context, id ident.AgentID) (*agent, bool) {
	rec, err := m.opts.State.Agents.Get(ctx, id)
	if err != nil || rec.EndedAt != nil {
		return nil, false
	}
	a, err := m.restore(rec, nil, nil)
	if err != nil {
		m.opts.Logger.Error("agents: restoring an agent to recover", "agent", id, "err", err)
		return nil, false
	}
	if !m.slots.keep(a, false) {
		return nil, false
	}
	return a, true
}

// afterGiveUp parks the ticket of an agent slop-bot gave up on, so a new
// agent isn't started straight into the same failure, or tells the user
// it has no agent. The user decides what next.
// It fails, for its owed retry, only on the ticket's read: misconfigure
// tells the user itself, whatever came of it, and its conditional update,
// tried again on a ticket that moved since, would undo the user's move.
func (m *Manager) afterGiveUp(ctx context.Context, id ident.AgentID, ticket ident.TicketID, why string) error {
	t, err := m.opts.Tickets.Get(ctx, ticket)
	if err != nil {
		return err
	}
	if m.workedElsewhere(t) {
		m.notify.tellUser(ctx, id, fmt.Sprintf("agent %s was released: %s. Ticket %s is worked on %s. "+
			"`slop-bot worktrees` lists what it left here.", id, why, t.ID, hosts.Other(t, m.opts.Machine)))
		return nil
	}
	if t.Status == tickets.StatusPreparing || t.Status == tickets.StatusOpen {
		_ = m.misconfigure(ctx, t, fmt.Errorf("its agent %s was released: %s", id, why))
		return nil
	}
	if m.flow != nil {
		if wf, wErr := m.flow.Of(ctx, ticket); wErr == nil && reviewWorkflow(wf) {
			return nil
		}
	}
	m.notify.tellUser(ctx, id, fmt.Sprintf("agent %s (ticket %s) was released: %s. Ticket %s is %s with no agent: "+
		"`slop-bot ticket set %s --status open` starts a new one.", id, t.ID, why, t.ID, t.Status, t.ID))
	return nil
}

// syncWorktrees gives the agent a worktree for each repo added to its
// ticket since it started (the machine's SyncWorktrees), and says where
// they are. Its cwd can't move, so a new worktree is primary only for an
// agent that had none, and even then a resume runs where the conversation
// started (see workspace). It runs scoped to the agent being live: an end
// cancels it, and cleans up only once it has stopped.
func (a *agent) syncWorktrees(ctx context.Context, gen int) (agentfsm.Event, bool) {
	a.worktreeMu.Lock()
	defer a.worktreeMu.Unlock()
	d := a.deps
	// Every way out says the sync is over, so the next can run: one that
	// couldn't read is tried again by the scheduler's next sync.
	done := agentfsm.WorktreesSynced{When: a.now(), Gen: gen}
	rec, err := a.deps.stores.records.Get(ctx, a.id)
	if err != nil {
		return done, true
	}
	t, err := a.deps.stores.tickets.Get(ctx, a.ticket)
	if err != nil {
		return done, true
	}
	have := map[string]bool{}
	primary := false
	for _, w := range rec.Worktrees {
		have[w.Repo] = true
		primary = primary || w.Primary
	}
	if !slices.ContainsFunc(t.Repos, func(repo string) bool { return !have[repo] }) {
		return done, true
	}
	ctx, cancel := withTimeout(ctx, d.clock, d.startTimeout)
	defer cancel()
	// Create is idempotent, so it is handed every repo, in the ticket's
	// order, and only the new ones are recorded.
	wts, err := d.worktrees.Create(ctx, t.ID, t.Repos, t.Repos[0])
	var added []*worktree.Worktree
	for _, w := range wts {
		if have[w.Repo] {
			continue
		}
		w.Primary = w.Primary && !primary
		primary = primary || w.Primary
		if err := a.deps.stores.records.AddWorktree(ctx, a.id, &state.Worktree{Repo: w.Repo, Path: w.Path, Branch: w.Branch, Primary: w.Primary}); err != nil {
			d.logger.Warn("agents: recording a worktree", "agent", a.id, "repo", w.Repo, "err", err)
			continue
		}
		added = append(added, w)
	}
	if err != nil {
		a.hand(a.userNoteOp(fmt.Sprintf("couldn't make the worktrees for ticket %s's new repos: %v", t.ID, err), false))
	}
	if len(added) == 0 {
		return done, true // over, with nothing to say
	}
	text := "Your ticket now also touches these repos. Work in their worktrees, never in the main checkouts:"
	for _, w := range added {
		text += fmt.Sprintf("\n- %s: %s (branch %s)", w.Repo, w.Path, w.Branch)
	}
	done.Notice = text
	return done, true
}
