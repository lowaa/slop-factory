package agents

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/agentspec"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/briefing"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubhook"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// errMisconfigured is a ticket whose agent spec can't run here.
var errMisconfigured = errors.New("agents: misconfigured")

// errEndedStarting is a start overtaken by its agent's end: its ticket was
// cancelled, say, before the agent had its kick-off.
var errEndedStarting = errors.New("agents: the agent was ended as it started")

// spawn starts an agent for t, which the scheduler found eligible. It runs
// on its own goroutine (goStart), under a context Stop cancels.
func (m *Manager) spawn(ctx context.Context, rows *teamflow.Rows, t *tickets.Ticket, pool state.Pool) {
	// Read again now this start holds the ticket's place: the scheduler's
	// list can predate a start that settled meanwhile, such as a failed one
	// that parked the ticket as misconfigured.
	t, err := m.opts.Tickets.Get(ctx, t.ID)
	if err != nil || !m.wantsAgent(ctx, rows, t) {
		return
	}
	spawnPool := m.poolFor(ctx, rows, t)
	if m.flow != nil {
		// The row can land between the pass and this spawn; check the pool
		// against what ticketing says now so a task never starts as a lead.
		spawnPool = m.poolFor(ctx, nil, t)
	}
	if m.background.note(t) || spawnPool != pool {
		// The start reserved a place at a different priority. Re-evaluate it.
		return
	}
	// Claimed before anything is made for it, so two of the user's
	// machines that both found it eligible don't both work it: the one the
	// system refuses leaves it.
	claimed, err := m.opts.Tickets.Claim(ctx, ident.UserPrincipal(), t.ID,
		&tickets.Machine{ID: m.opts.Machine, Provides: m.cfg().Host.Labels()})
	if err != nil {
		level := slog.LevelWarn
		if errors.Is(err, tickets.ErrClaimed) || errors.Is(err, tickets.ErrUnmetNeeds) {
			level = slog.LevelInfo
		}
		m.opts.Logger.Log(ctx, level, "agents: claiming a ticket", "ticket", t.ID, "err", err)
		return
	}
	if m.opts.RequireAssignment {
		if !m.wantsAgent(ctx, rows, claimed) {
			return
		}
		t = claimed
	}
	if err := m.spawnAgent(ctx, rows, t, pool); err != nil && !errors.Is(err, errMisconfigured) && !errors.Is(err, errEndedStarting) && !errors.Is(err, errStartTimedOut) {
		m.opts.Logger.Warn("agents: spawning", "ticket", t.ID, "err", err)
	}
}

func (m *Manager) spawnAgent(ctx context.Context, rows *teamflow.Rows, t *tickets.Ticket, pool state.Pool) error {
	// Read before recording the new agent, which becomes the latest.
	from, err := m.movedFrom(ctx, t.ID)
	if err != nil {
		return err
	}
	ar, err := m.prepareRole(ctx, rows, t)
	if err != nil {
		return err
	}
	m.spawning.RLock()
	c, err := m.createAgent(ctx, t, pool, from)
	m.spawning.RUnlock()
	if err != nil || c == nil {
		return err
	}
	if err := m.startWorkflowRole(ctx, rows, t, ar, c.id); err != nil {
		m.failStart(ctx, c.id, t, err)
		return err
	}
	if err := m.recordReviewBasis(ctx, rows, t.ID, c.id, ar.role); err != nil {
		m.failStart(ctx, c.id, t, err)
		return err
	}
	if ar.role != "" {
		if rErr := m.opts.State.WorkflowSessions.Add(ctx, c.id, t.ID, ar.role); rErr != nil {
			m.opts.Logger.Warn("agents: recording workflow session role", "agent", c.id, "ticket", t.ID, "err", rErr)
		}
	}
	_, err = m.launchAgent(ctx, t, pool, from, c, ar)
	if err != nil {
		return err
	}
	m.clearStartTimeouts(ctx, t.ID)
	// The agent has its kick-off, so its first call (a review, which waits
	// in awaitStart) can come before what follows is done. Nothing here may
	// wait on the agent's turn, or that call would hold the start up.
	id := c.id
	if from != nil {
		if err := m.storeWrite(func(ctx context.Context) error { return m.opts.State.Agents.HandoverComplete(ctx, id) }); err != nil {
			m.opts.Logger.Warn("agents: recording a completed handover", "agent", id, "err", err)
		}
	}
	// In step with whatever the ticket did while the agent started, and an
	// open ticket's work starts now: no event may come to say so.
	m.syncNowWithRows(ctx, rows, t.ID)
	return nil
}

// launchAgent starts c's harness with its workspace and briefing, adopts the
// live agent, announces it and sends the kick-off. It returns the live agent.
func (m *Manager) launchAgent(ctx context.Context, t *tickets.Ticket, pool state.Pool, from *state.Agent, c *created, ar *agentRole) (*agent, error) {
	id, h, spec, wts, token, blocked := c.id, c.h, c.spec, c.wts, c.token, c.blocked
	// A new agent's briefing is its own, so it has nothing to be told.
	ws, _, err := m.workspace(&workspaceArgs{ctx: ctx, id: id, ticket: t, spec: spec, wts: wts, token: token, role: ar.role, roleBrief: ar.brief, cwd: ar.cwd})
	if err != nil {
		m.failStart(ctx, id, t, err)
		return nil, err
	}
	var ref *harness.ConversationRef
	if r := ar.resume; r != nil && r.Harness == spec.Harness && r.ConversationID != "" {
		ref = &harness.ConversationRef{Harness: r.Harness, Driver: r.Driver, ID: r.ConversationID}
	}
	conv, err := h.Start(ctx, ws, ref)
	if err != nil {
		m.failStart(ctx, id, t, err)
		return nil, fmt.Errorf("agents: starting %s for ticket %s: %w", h.Name(), t.ID, err)
	}
	a, err := m.adopt(ctx, &agentArgs{id: id, ticket: t.ID, harness: spec.Harness, pool: pool, caps: h.Capabilities(),
		recorded: agentfsm.Persisted{State: state.StateStarting, BlockedTold: blocked}, sess: &started{conv: conv, caps: h.Capabilities(), dir: ws.Dir}})
	if err != nil {
		// Turned away by the drain's fence (adopt stopped the conversation):
		// a start cut short by the stop, so released and cleaned up without
		// parking the ticket, which a live record left behind would block.
		// One whose harness wouldn't stop keeps its record and worktrees:
		// cleaning up under it would delete what it is working in.
		if !errors.Is(err, errStillRunning) {
			m.failStart(ctx, id, t, err)
		}
		return nil, err
	}
	m.notify.event(ctx, EventSpawned, id, t.ID, &api.SpawnedPayload{Harness: spec.Harness, Driver: h.Driver()})
	pr := workflowPR(ar.wf)
	if from == nil {
		from = m.lateFrom(ctx, t.ID, id)
	}
	if err := m.kickOff(ctx, a, m.kickoffBodyRole(ctx, from, id, t, wts, roleKickInfo{role: ar.role, pr: pr})); err != nil {
		return nil, m.abortStart(ctx, a, t, err)
	}
	return a, nil
}

// created is an agent createAgent recorded, for spawnAgent to start.
type created struct {
	id      ident.AgentID
	h       harness.AIHarness
	spec    tickets.AgentSpec
	wts     []*worktree.Worktree
	token   string
	blocked bool
}

// createAgent records t's agent, and makes its worktrees, under the read
// side of spawning: a reload takes away no harness or repo it is using
// meanwhile (Reconfigure). Nil, with no error, is a start that waits: its
// harness is at its limit.
func (m *Manager) createAgent(ctx context.Context, t *tickets.Ticket, pool state.Pool, from *state.Agent) (*created, error) {
	// A switch or reload since scheduling may have changed the default,
	// the configured model, or which harnesses are held.
	spec, err := m.specFor(ctx, nil, t)
	var hold *errHeld
	if errors.As(err, &hold) {
		// The scheduler, kicked as this start settles, notes the hold.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if t.Background {
		if _, capped := m.limits.CappedUntil(spec.Harness); capped {
			return nil, nil
		}
	}
	h, ok := m.opts.Harnesses.Harness(spec.Harness)
	if err := agentspec.Validate(spec, m.cfg()); err != nil || !ok {
		if err == nil {
			err = fmt.Errorf("%w: harness %q has no implementation in this build", agentspec.ErrInvalid, spec.Harness)
		}
		return nil, m.misconfigure(ctx, t, err)
	}
	id, err := newAgentID(t.ID)
	if err != nil {
		return nil, err
	}
	token, hash, err := m.opts.Credentials.Issue()
	if err != nil {
		return nil, err
	}
	var predecessor ident.AgentID
	if from != nil {
		predecessor = from.ID
	}
	wts, err := m.createWorktrees(ctx, t, from != nil)
	if err != nil {
		return nil, err
	}
	blocked := len(t.BlockedBy) > 0
	if _, err := m.opts.State.Agents.Create(ctx, &state.NewAgent{
		// The configured name, not the implementation's: resume looks the
		// harness up by it.
		ID: id, Ticket: t.ID, Harness: spec.Harness, Driver: h.Driver(), Model: spec.Model, Effort: spec.Effort,
		Pool: pool, State: state.StateStarting, Reason: "spawned", TokenHash: hash,
		Worktrees: stateWorktrees(wts), HandoverFrom: predecessor,
		// The kick-off says so.
		BlockedTold: blocked,
	}); err != nil {
		return nil, err
	}
	return &created{id: id, h: h, spec: spec, wts: wts, token: token, blocked: blocked}, nil
}

func (m *Manager) createWorktrees(ctx context.Context, t *tickets.Ticket, handover bool) ([]*worktree.Worktree, error) {
	if len(t.Repos) == 0 {
		return nil, nil
	}
	wts, err := m.opts.Worktrees.Create(ctx, t.ID, t.Repos, t.Repos[0])
	if err == nil {
		return wts, nil
	}
	// A partially successful Create may have returned existing worktrees
	// still holding the predecessor's work.
	if !handover {
		m.reportCleanup(ctx, "", t.ID, m.opts.Worktrees.Cleanup(context.WithoutCancel(ctx), t.ID, wts))
	}
	if m.base.Err() != nil {
		return nil, fmt.Errorf("agents: creating worktrees for ticket %s: %w", t.ID, err)
	}
	if m.startTimedOut(ctx) {
		return nil, m.retryTimedOutStart(ctx, t, fmt.Errorf("creating worktrees: %w", err))
	}
	return nil, m.misconfigure(ctx, t, fmt.Errorf("creating worktrees: %w%s", err, brokenHint(t.ID, err)))
}

// kickOff gives a new agent its ticket. It goes through the inbox like any
// message, so a TUI agent that is pointed there finds it; and it is sent
// at once, on the slot the start holds, not one the delivery takes. A
// person already in the agent's TUI session holds it, as any message, for
// the next delivery: the machine hears of that as of any delivery. It runs
// on the spawn's goroutine, so it only reports: what the actor keeps of its
// deliveries (their retry log) is the actor's to change.
func (m *Manager) kickOff(ctx context.Context, a *agent, body string) error {
	s := a.session()
	out := m.deliver.kickOff(ctx, a, s, body)
	if out.kind == deliveryNone {
		return out.err
	}
	a.reportDelivery(s, out)
	return nil
}

// misconfigure parks a ticket whose spec can't run, and tells the user how
// to fix it: never a crashed agent. The move is conditional on t's status as
// read: a ticket moved since (the user opened it, or fixed and requeued it)
// is theirs, and is left for its next agent.
func (m *Manager) misconfigure(ctx context.Context, t *tickets.Ticket, cause error) error {
	ctx = context.WithoutCancel(ctx)
	status := t.Status
	// An in_progress ticket has no direct move to misconfigured, so step it
	// back to open first; releasing the claim is left until after the park.
	if status == tickets.StatusInProgress {
		open := tickets.StatusOpen
		if _, err := m.opts.Tickets.Update(ctx, ident.UserPrincipal(), t.ID, &tickets.TicketChange{Status: &open, IfStatus: &status}); err != nil {
			if handled := m.misconfigureError(ctx, t, cause, err); handled != nil {
				return handled
			}
		} else {
			status = open
		}
	}
	parked := false
	st := tickets.StatusMisconfigured
	_, err := m.opts.Tickets.Update(ctx, ident.UserPrincipal(), t.ID, &tickets.TicketChange{Status: &st, IfStatus: &status})
	if err != nil {
		if handled := m.misconfigureError(ctx, t, cause, err); handled != nil {
			return handled
		}
	} else {
		parked = true
	}
	if !parked {
		return fmt.Errorf("%w: ticket %s: %w", errMisconfigured, t.ID, cause)
	}
	// What this machine can't run, another of the user's may.
	if _, err := m.opts.Tickets.Release(ctx, ident.UserPrincipal(), t.ID, m.opts.Machine); err != nil {
		m.opts.Logger.Warn("agents: releasing a misconfigured ticket's claim", "ticket", t.ID, "err", err)
	}
	m.notify.event(ctx, EventMisconfigure, "", t.ID, &api.ErrorPayload{Error: cause.Error()})
	m.notify.tellUser(ctx, "", fmt.Sprintf("ticket %s won't be scheduled: %v. Fix it with `slop-bot ticket set %s ...`, "+
		"then `slop-bot ticket set %s --status preparing`.", t.ID, cause, t.ID, t.ID))
	return fmt.Errorf("%w: ticket %s: %w", errMisconfigured, t.ID, cause)
}

// misconfigureError handles a failed park update; nil means it was logged
// and the caller should carry on, otherwise the returned error stops here.
func (m *Manager) misconfigureError(ctx context.Context, t *tickets.Ticket, cause, err error) error {
	switch {
	case errors.Is(err, tickets.ErrStatusChanged):
		m.notify.tellUser(ctx, "", fmt.Sprintf("ticket %s's agent couldn't run: %v. The ticket changed meanwhile, so it wasn't parked as misconfigured.", t.ID, cause))
		return fmt.Errorf("%w: ticket %s: %w", errMisconfigured, t.ID, cause)
	case errors.Is(err, tickets.ErrUnreachable):
		// Not parked, so tried again once the system is back.
		m.opts.Logger.Warn("agents: a ticket's agent couldn't run, and its ticket can't be marked so now", "ticket", t.ID, "err", errors.Join(cause, err))
		return fmt.Errorf("%w: ticket %s: %w", errMisconfigured, t.ID, cause)
	case err != nil:
		m.opts.Logger.Warn("agents: marking a ticket misconfigured", "ticket", t.ID, "err", err)
	}
	return nil
}

// failStart releases an agent that never got going, keeping any worktrees
// it inherited. A harness that won't start is a spec that can't run here,
// so the ticket is parked as misconfigured rather than retried in a loop;
// a start cut short by the daemon stopping is retried on the next start,
// and one that ran out of time after a wait (retryTimedOutStart).
func (m *Manager) failStart(ctx context.Context, id ident.AgentID, t *tickets.Ticket, cause error) {
	stopped := m.base.Err() != nil
	timedOut := m.startTimedOut(ctx)
	ctx = context.WithoutCancel(ctx)
	m.notify.event(ctx, EventSpawnFailed, id, t.ID, &api.ErrorPayload{Error: cause.Error()})
	a, err := m.opts.State.Agents.Get(ctx, id)
	if err != nil {
		m.opts.Logger.Warn("agents: reading an agent that failed to start", "agent", id, "err", err)
		return
	}
	if stopped {
		m.releaseRecord(ctx, a, "the daemon stopped while it started")
		return
	}
	// Read again: a ticket that ended while its agent started has nothing
	// to fix, and its agent ends as any other's does. An end the agent was
	// given just before abortStart closed its machine was dropped with it.
	if now, err := m.opts.Tickets.Get(ctx, t.ID); err == nil && m.shouldEnd(now) {
		m.endRestored(ctx, a, func(at agentfsm.When) agentfsm.Event {
			return agentfsm.End{When: at, Reason: endReason(now.Status)}
		})
		return
	}
	if errors.Is(cause, tickets.ErrBlocked) {
		// A blocker arrived while it started. Nothing in the ticket is wrong:
		// it waits, and starts afresh once it is unblocked.
		m.releaseRecord(ctx, a, "the ticket became blocked while it started")
		if _, err := m.opts.Tickets.Release(ctx, ident.UserPrincipal(), t.ID, m.opts.Machine); err != nil {
			m.opts.Logger.Warn("agents: releasing a blocked ticket's claim", "ticket", t.ID, "err", err)
		}
		return
	}
	if timedOut {
		retry := m.countTimedOutStart(ctx, t, cause)
		m.releaseRecord(ctx, a, "failed to start: "+cause.Error())
		_ = m.settleTimedOutStart(ctx, retry)
		return
	}
	m.releaseRecord(ctx, a, "failed to start: "+cause.Error())
	_ = m.misconfigure(ctx, t, fmt.Errorf("its agent failed to start: %w", cause))
}

// abortStart is failStart for an agent whose harness started but couldn't
// be given its first message: its machine is closed, before it can take
// the harness's exit for a crash to recover from, and the harness stopped.
//
// One already ending is left to it: the end stops the conversation, which
// is what refused the message, and closing the machine would cut the end
// short, its cleanup and its finish never coming. It returns why there is
// no agent.
func (m *Manager) abortStart(ctx context.Context, a *agent, t *tickets.Ticket, cause error) error {
	stopCtx, cancel := withTimeout(context.WithoutCancel(ctx), m.opts.Clock, ForceStopGrace)
	defer cancel()
	a.handled(stopCtx)
	if st := a.status.Load(); st.Ending || st.Ended {
		return fmt.Errorf("%w: %w", errEndedStarting, cause)
	}
	_ = a.actor.Close(stopCtx)
	// Its pump went with the actor: the events are read to their end here.
	if err := stopLate(a.session().conv, m.opts.Clock); err != nil {
		m.opts.Logger.Error("agents: an agent that couldn't start wouldn't stop", "agent", a.id, "err", err)
	}
	m.forget(a.id)
	m.slots.drop(a)
	m.failStart(ctx, a.id, t, cause)
	return cause
}

// releaseRecord ends an agent this daemon runs no machine for, from its
// record, given up on before it got going: it is released, and its ticket
// left for its caller to decide on.
func (m *Manager) releaseRecord(ctx context.Context, rec *state.Agent, why string) {
	m.endRestored(ctx, rec, func(at agentfsm.When) agentfsm.Event {
		return agentfsm.GiveUp{When: at, Why: why, LeaveTicket: true, Keep: rec.HandoverFrom != ""}
	})
}

// endRestored restores rec's machine and gives it the event end makes,
// and returns once the agent's end has run: the caller (a start, the
// scheduler) goes on with the agent ended and cleanup complete.
func (m *Manager) endRestored(ctx context.Context, rec *state.Agent, end func(agentfsm.When) agentfsm.Event) {
	ctx = context.WithoutCancel(ctx)
	a, err := m.restore(rec, nil, nil)
	if err != nil {
		m.opts.Logger.Error("agents: restoring an agent to end it", "agent", rec.ID, "err", err)
		return
	}
	// Posted before the actor runs, so it is the machine's first event.
	a.post(end(a.now()))
	if !m.slots.keep(a, false) {
		// The stop has taken its final look (a start that outlived its
		// grace): it is ended all the same, on an actor of its own, or its
		// record would be left live for the next daemon to resume. Its
		// caller waits for it, as before the fence.
		a.run()
	}
	var ended bool
	if err := a.actor.Inspect(ctx, func(fsmView, *agentfsm.Ctx) {}); err == nil {
		ended = a.status.Load().Ended
	}
	if !ended {
		// Its machine kept it (it can't end from its record), or the stop
		// closed it first: nothing more will come of it here.
		m.opts.Logger.Warn("agents: an agent ended from its record didn't end", "agent", rec.ID)
		stopCtx, cancel := withTimeout(ctx, m.opts.Clock, ForceStopGrace)
		defer cancel()
		_ = a.actor.Close(stopCtx)
		return
	}
	select {
	case <-a.endDone:
	case <-a.actor.Done():
	}
}

// errFenced is a conversation that came up after the stop took its final
// look at the agents: nothing would stop it, so it isn't adopted.
var errFenced = errors.New("agents: the stop has finished, so the conversation was stopped")

// errStillRunning is a fenced conversation that wouldn't stop: its harness
// may still be working in the agent's worktrees.
var errStillRunning = errors.New("agents: a fenced conversation didn't stop")

// adopt makes a new agent's machine over the conversation it was started
// with, takes it on as live, and starts it; or, once the stop has taken
// its final look at the agents (fenced), stops the conversation and
// refuses (errFenced): a start that outlived the stop's grace mustn't
// leave a harness running after Stop, writing to stores the daemon has
// closed.
func (m *Manager) adopt(ctx context.Context, args *agentArgs) (*agent, error) {
	a, err := m.newAgent(args)
	if err != nil {
		_ = args.sess.conv.Stop(context.WithoutCancel(ctx), true)
		return nil, err
	}
	if err := m.takeOn(ctx, a, a.session()); err != nil {
		return nil, err
	}
	return a, nil
}

// takeOn takes a's conversation s on: state.db says which conversation it
// runs, and a is live, its actor started. Once the stop is fenced the
// conversation is stopped instead.
//
// The conversation is recorded first, before the actor can act on it: one
// that dies at once is resumed by its id. A fenced one keeps the record
// too, so the next start resumes it (or adopts a lasting session) rather
// than taking it for one that never started and cleaning up the worktrees
// a harness that wouldn't stop may still be in.
func (m *Manager) takeOn(ctx context.Context, a *agent, s *session) error {
	if err := m.storeWrite(func(ctx context.Context) error {
		return m.opts.State.Agents.SetConversation(ctx, a.id, s.conv.Ref().ID, s.dir)
	}); err != nil {
		m.opts.Logger.Warn("agents: recording the conversation id", "agent", a.id, "err", err)
	}
	if !m.slots.adopt(a) {
		if err := stopLate(s.conv, m.opts.Clock); err != nil {
			m.opts.Logger.Error("agents: a start outlived the stop, and its conversation wouldn't stop", "agent", a.id, "err", err)
			return fmt.Errorf("%w: %w: %w", errFenced, errStillRunning, err)
		}
		m.opts.Logger.Warn("agents: a start outlived the stop; its conversation was stopped", "agent", a.id)
		return errFenced
	}
	a.setSession(s)
	return nil
}

// restore makes the machine of an agent state.db records as running, from
// its record: in its recorded state, and in extra (a park, say), with what
// it declared. sess is a session it runs on from the start, taken back as
// it ran; nil is none.
func (m *Manager) restore(rec *state.Agent, sess *started, with func(c *agentfsm.Ctx), extra ...agentfsm.State) (*agent, error) {
	leaf, ok := agentfsm.FromAgentState(rec.State)
	switch {
	case rec.State != state.StateIdle:
	case rec.LimitWait:
		leaf = agentfsm.LimitWait
	case rec.NetworkRetryAt != nil:
		leaf = agentfsm.NetworkWait
	}
	if !ok {
		return nil, fmt.Errorf("agents: agent %s's recorded state %q isn't one it runs in", rec.ID, rec.State)
	}
	var caps harness.Capabilities
	if h, ok := m.opts.Harnesses.Harness(rec.Harness); ok {
		caps = h.Capabilities()
	}
	p := persistedOf(rec)
	return m.newAgent(&agentArgs{
		id: rec.ID, ticket: rec.Ticket, harness: rec.Harness, pool: rec.Pool, caps: caps, recorded: p,
		leaves: append([]agentfsm.State{leaf}, extra...), sess: sess, since: rec.StateSince, with: with,
	})
}

// persistedOf is what rec persists of its agent's machine.
func persistedOf(rec *state.Agent) agentfsm.Persisted {
	p := agentfsm.Persisted{
		State: rec.State, Decl: agentfsm.Declared(rec.Declared), Summary: rec.DeclaredSummary, HoldsSlot: rec.HoldsSlot, LimitWait: rec.LimitWait,
		Nudges: rec.Nudges, Recoveries: rec.Recoveries, BlockedTold: rec.BlockedTold, NetworkTries: rec.NetworkTries,
	}
	if rec.NetworkSince != nil {
		p.NetworkSince = *rec.NetworkSince
	}
	if rec.NetworkRetryAt != nil {
		p.NetworkRetryAt = *rec.NetworkRetryAt
	}
	if rec.ParkedAt != nil {
		p.ParkedAt = *rec.ParkedAt
	}
	return p
}

// stopLate forces a conversation no agent will own, within
// ForceStopGrace, and reports whether it is gone: its Stop succeeded and
// its events have ended. They are read to their end because their close,
// after Exited, is what says the session is gone; no driver waits for
// them to be read (harness.Conversation). A forced Stop can fail with the
// session still there (a kill that timed out), so only gone is safe to
// clean up after.
func stopLate(conv harness.Conversation, clk clock.Clock) error {
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for range conv.Events() {
		}
	}()
	ctx, cancel := withTimeout(context.Background(), clk, ForceStopGrace)
	defer cancel()
	if err := conv.Stop(ctx, true); err != nil {
		return err
	}
	select {
	case <-drained:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("its events didn't end: %w", ctx.Err())
	}
}

// started is a harness session the Manager started, new or resumed.
type started struct {
	conv harness.Conversation
	caps harness.Capabilities
	// dir is its cwd, recorded so a resume runs there too.
	dir string
	// notice is what a resumed agent kept on its old briefing must hear of
	// its permissions (briefing.Ensured.Notice); nil for none.
	notice *briefing.Notice
}

// workspaceArgs are what a workspace is made from.
type workspaceArgs struct {
	// ctx is the start or resume's own, so reading the parent ticket can't
	// outlive it; nil is a background context.
	ctx       context.Context
	id        ident.AgentID
	ticket    *tickets.Ticket
	spec      tickets.AgentSpec
	wts       []*worktree.Worktree
	token     string
	role      string
	roleBrief string
	// cwd is where the conversation started, for a resume; "" starts it in
	// the primary worktree, or the agent's own directory without one.
	cwd string
}

// workspace is everything the harness needs: the primary worktree as cwd
// (or the one its conversation started in), the briefing rendered outside
// the worktree, and the agent's token. notice is what of its permissions a
// resumed agent must be told, its briefing being the one it started with.
func (m *Manager) workspace(args *workspaceArgs) (ws *harness.Workspace, notice *briefing.Notice, err error) {
	id, t, spec, wts, token := args.id, args.ticket, args.spec, args.wts, args.token
	dir := m.opts.Paths.AgentDir(string(id))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, err
	}
	cfg := m.cfg()
	branches, err := m.opts.Worktrees.Prefix(context.Background(), t.ID)
	if err != nil {
		return nil, nil, err
	}
	parentIssue, parentUnreadable := m.parentForBriefing(args.ctx, t)
	data := &briefing.Data{
		Ticket: briefing.Ticket{
			ID: string(t.ID), Title: t.Title, AutoMerge: t.AutoMerge, Branches: branches,
			Issue: sharedIssue(t), ParentIssue: parentIssue,
		},
		ParentIssueUnreadable: parentUnreadable,
		Role:                  args.role,
		RoleBrief:             args.roleBrief,
		CLI:                   m.opts.CLI,
		Nudges:                cfg.Agents.Nudges,
		Autonomy:              m.autonomy(context.Background()),
		AgentsMaySetUrgent:    *cfg.AgentsMaySetUrgent,
		CLIReference:          m.opts.CLIReference,
		GitHubMarker:          githubhook.Marker(id),
	}
	for _, r := range cfg.Repos {
		data.Repos = append(data.Repos, briefing.Repo{Name: r.Name, Path: r.Path})
		if (len(t.Repos) == 0 || slices.Contains(t.Repos, r.Name)) && cfg.DebtEnabled(&r) {
			data.DebtRepos = append(data.DebtRepos, r.Name)
		}
	}
	env := make(map[string]string, len(m.cfg().Agents.Env)+1)
	for k, v := range m.cfg().Agents.Env {
		env[k] = v
	}
	env[api.AgentTokenEnv] = token
	ws = &harness.Workspace{
		Agent: id, Ticket: t.ID, Dir: dir, Model: spec.Model, Effort: spec.Effort,
		Env: env,
	}
	if hc := cfg.Harnesses[spec.Harness]; hc != nil {
		ws.Permissive = *hc.Permissive
		ws.APIKeyOptIn = hc.APIKeyOptIn
	}
	for _, w := range wts {
		data.Worktrees = append(data.Worktrees, briefing.Worktree{Repo: w.Repo, Path: w.Path, Branch: w.Branch, Primary: w.Primary})
		if w.Primary && args.cwd == "" {
			ws.Dir = w.Path
		} else if w.Path != args.cwd {
			ws.ExtraDirs = append(ws.ExtraDirs, w.Path)
		}
	}
	if args.cwd != "" {
		// Claude Code and pi find a session by its cwd's project: an agent
		// that gained its first worktree after it started is resumed where it
		// started, with that worktree as another directory.
		ws.Dir = args.cwd
	}
	// Ensure, not Write: a resumed conversation must keep the system-prompt
	// briefing bytes it started with, or every park/unpark discards the
	// model's KV cache. The briefing also carries the role instructions, so
	// re-rendering it on a resume would drop them for a non-dev agent.
	b, err := briefing.Ensure(dir, data, cfg.BriefingPath)
	if err != nil {
		return nil, nil, err
	}
	ws.Briefing, ws.BriefingFile = b.Text, b.Path
	return ws, b.Notice, nil
}

func kickoff(t *tickets.Ticket) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You've been assigned ticket %s: %q.\n\n", t.ID, t.Title)
	if t.Body != "" {
		fmt.Fprintf(&b, "%s\n\n", strings.TrimSpace(t.Body))
	}
	switch {
	case t.Status == tickets.StatusPreparing && len(t.BlockedBy) > 0:
		fmt.Fprintf(&b, "It is being prepared, and is blocked by %s. Refine it now; don't start the work "+
			"until slop-bot tells you its blockers are done.", refs(t.BlockedBy))
	case t.Status == tickets.StatusPreparing:
		b.WriteString("It is being prepared: refine it first (see your briefing), then do the work.")
	case t.Status == tickets.StatusDiscussion:
		b.WriteString("It is in discussion: the user has a decision on it to make. Don't carry on with " +
			"work that depends on it until they resolve the discussion.")
	case t.Status == tickets.StatusInProgress && len(t.BlockedBy) > 0:
		fmt.Fprintf(&b, "It is in progress, and blocked by %s: carry on with what doesn't need them "+
			"(see your briefing), and the rest once slop-bot tells you they're done.", refs(t.BlockedBy))
	case t.Status == tickets.StatusInProgress:
		b.WriteString("It is in progress: carry on with the work (see your briefing).")
	default:
		b.WriteString("It is open: do the work (see your briefing).")
	}
	return b.String()
}

// kickoffBody is the kick-off for agent id on t, with the handover from
// the moved agent from, if t's last agent was one.
type roleKickInfo struct {
	role string
	pr   string
}

func (m *Manager) kickoffBodyRole(ctx context.Context, from *state.Agent, id ident.AgentID, t *tickets.Ticket, wts []*worktree.Worktree, k roleKickInfo) string {
	body := kickoff(t)
	if k.role != "" {
		body = roleKickoff(k.role, t, k.pr)
	}
	if from != nil {
		body += "\n\n" + m.takeOverRole(ctx, from, id, t, wts, k.role)
	} else if note := hostHandover(t); note != "" {
		body += "\n\n" + note
	}
	return body
}

func refs(rs []tickets.TicketRef) string {
	ids := make([]string, len(rs))
	for i, r := range rs {
		ids[i] = string(r.ID)
	}
	return strings.Join(ids, ", ")
}

// worktreesOf rebuilds an agent's recorded worktrees. state.db keeps the
// repo's name, not its path: the path comes from this machine's repo
// lookup, which the worktree manager needs to run git in the repo.
func (m *Manager) worktreesOf(a *state.Agent) []*worktree.Worktree {
	out := make([]*worktree.Worktree, 0, len(a.Worktrees))
	for _, w := range a.Worktrees {
		wt := &worktree.Worktree{Ticket: a.Ticket, Repo: w.Repo, Path: w.Path, Branch: w.Branch, Primary: w.Primary}
		if r, ok := m.cfg().Repo(w.Repo); ok {
			wt.RepoPath = r.Path
		}
		out = append(out, wt)
	}
	return out
}

func stateWorktrees(wts []*worktree.Worktree) []state.Worktree {
	out := make([]state.Worktree, 0, len(wts))
	for _, w := range wts {
		out = append(out, state.Worktree{Repo: w.Repo, Path: w.Path, Branch: w.Branch, Primary: w.Primary})
	}
	return out
}

// resumeAll restarts, by conversation id, every agent that was running when
// the daemon last stopped, each on its own goroutine. An agent whose ticket
// finished meanwhile is ended instead; one whose harness had died is
// recovered; one that never got a conversation is released, and its ticket
// gets a new agent. Each has its machine again, in the state it recorded,
// which resumes it.
func (m *Manager) resumeAll(ctx context.Context) error {
	live, err := m.opts.State.Agents.ListLive(ctx)
	if err != nil {
		return err
	}
	checked, err := m.resumeTickets(ctx, live)
	if err != nil {
		return err
	}
	for _, a := range live {
		if t := checked[a.Ticket]; t != nil || a.MovedTo.Harness == "" {
			m.resumeOne(ctx, a, t)
			continue
		}
		m.starts.Go(func() { m.resumeMoved(a) })
	}
	return nil
}

// resumeOne brings one agent back, as resumeAll says. t is its ticket; nil
// when it couldn't be read.
func (m *Manager) resumeOne(ctx context.Context, a *state.Agent, t *tickets.Ticket) {
	ending := t != nil && t.Status.Terminal()
	if !ending && m.workedElsewhere(t) {
		m.dropLostPermissions(ctx, a)
		m.endTaken(ctx, a, t)
		return
	}
	if a.Mode == state.ModeAttached && !ending {
		m.dropLostPermissions(ctx, a)
		m.adoptAttached(ctx, a)
		return
	}
	resumes := !ending && a.ConversationID != "" && a.ParkedAt == nil
	// A session that outlived the daemon may have its requests pending
	// still: its resume settles their asks (settleAsks).
	if !resumes || !m.adoptable(a) {
		m.dropLostPermissions(ctx, a)
	}
	switch {
	case ending:
		m.endForTicket(ctx, a, t.Status)
	case a.MovedTo.Harness != "":
		m.endMoved(ctx, a)
	case a.ConversationID == "":
		m.releaseRecord(ctx, a, "it never started a conversation to resume")
	case a.ParkedAt != nil:
		m.adoptParked(ctx, a)
	default:
		m.resumeRecorded(ctx, a)
	}
}

// resumeMoved is resumeOne for an agent marked as moving whose ticket can't
// be read yet: only the ticket says whether the move went ahead, and so
// whether the agent goes on or makes way for its successor.
func (m *Manager) resumeMoved(a *state.Agent) {
	for {
		select {
		case <-m.opts.Clock.After(unreachableRetry):
		case <-m.base.Done():
			return
		}
		checked, err := m.resumeTickets(m.base, []*state.Agent{a})
		if err != nil {
			m.opts.Logger.Warn("agents: finishing a move cut short by a restart", "agent", a.ID, "err", err)
			continue
		}
		if t := checked[a.Ticket]; t != nil {
			m.resumeOne(m.base, a, t)
			return
		}
	}
}

// Check all remote owners before starting even one conversation. If the
// backend is offline, Start must not leave a partially resumed daemon.
func (m *Manager) resumeTickets(ctx context.Context, live []*state.Agent) (map[ident.TicketID]*tickets.Ticket, error) {
	checked := make(map[ident.TicketID]*tickets.Ticket, len(live))
	for _, a := range live {
		t, err := m.opts.Tickets.Get(ctx, a.Ticket)
		if err != nil {
			if m.opts.RequireAssignment || (a.MovedTo.Harness != "" && !errors.Is(err, tickets.ErrUnreachable)) {
				return nil, fmt.Errorf("checking assignment before resuming %s: %w", a.ID, err)
			}
			continue
		}
		// The ticket update commits a move. A crash after marking the
		// agent but before that update leaves its original session in charge.
		dest := a.MovedTo
		requested := tickets.AgentSpec{Harness: dest.Harness, Model: dest.Model, Effort: dest.Effort}
		if dest.Harness != "" && requested != t.Agent {
			if err := m.opts.State.Agents.SetMovedTo(ctx, a.ID, state.MoveTarget{}); err != nil {
				return nil, err
			}
			a.MovedTo = state.MoveTarget{}
		}
		m.background.note(t)
		// Before anything resumes: one that isn't the user's resumes
		// stopped. One whose ticket couldn't be read resumes as it was;
		// its first sync stops it if need be, and the merge guard refuses
		// its merges until the ticket can be read.
		if m.lostAssignment(t) && m.slots.setUnassigned(t.ID, true) {
			m.revokeMerge(ctx, t.ID)
		}
		checked[a.Ticket] = t
	}
	return checked, nil
}

// adoptable says rec's harness takes back sessions that outlived the
// daemon.
func (m *Manager) adoptable(rec *state.Agent) bool {
	h, ok := m.opts.Harnesses.Harness(rec.Harness)
	return ok && h.Features().Adopt != nil
}

// dropLostPermissions closes the permission asks rec had open when the
// daemon stopped: their requests went with its session. One left waiting
// on them was mid-turn, so it is resumed as busy, and told its turn may
// have been cut short, rather than left waiting on an ask that is gone.
func (m *Manager) dropLostPermissions(ctx context.Context, rec *state.Agent) {
	n, err := m.opts.State.Messages.ClosePermissionAsksOf(ctx, rec.ID, restartNote)
	if err != nil {
		m.opts.Logger.Warn("agents: closing a restored agent's permission asks", "agent", rec.ID, "err", err)
		return
	}
	if n == 0 || rec.State != state.StateWaitingUser {
		return
	}
	// Recorded, as the resume reads the record afresh.
	if _, err := m.opts.State.Agents.SetState(ctx, &state.Transition{Agent: rec.ID, To: state.StateWorking, Reason: lostPermissionReason}); err != nil {
		m.opts.Logger.Warn("agents: recording a restored agent as mid-turn", "agent", rec.ID, "err", err)
		return
	}
	rec.State = state.StateWorking
}

// lostPermissionReason is the recorded reason an agent waiting on a
// permission ask is mid-turn again after a restart.
const lostPermissionReason = "its permission request went with the session at a restart"

// resumeRecorded restores a's machine and resumes it, on a start of its
// own: a dead one is recovered, any other resumed with the note that a
// restart may have cut its turn short.
//
// One that was in a turn still has its slot, as after a hand-back: it is
// counted from here on, and its next turn (or the one its session is still
// in) spends it. Having to take one again, it could be queued behind others
// with its harness at work, and its slot given to a new agent.
func (m *Manager) resumeRecorded(ctx context.Context, rec *state.Agent) {
	a, err := m.restore(rec, nil, func(c *agentfsm.Ctx) {
		c.HoldsSlot = c.HoldsSlot || inTurn(rec.State)
	})
	if err != nil {
		m.opts.Logger.Error("agents: restoring an agent", "agent", rec.ID, "err", err)
		return
	}
	// Its machine's first event makes its record whole: one attached but
	// holding no lease (the daemon stopped mid hand-back) moves to
	// starting, to resume like any agent cut off mid-work.
	a.post(agentfsm.Restored{When: a.now()})
	dead := rec.State == state.StateCrashed || rec.State == state.StateExited
	// One being resumed holds its live place, as a start does.
	if !m.slots.keep(a, !dead) {
		m.opts.Logger.Warn("agents: not resuming an agent: the daemon is stopping", "agent", rec.ID)
		return
	}
	if dead {
		m.goStart(rec.Ticket, rec.Pool, admitHeld, func(ctx context.Context) { m.recover(ctx, rec.ID) })
		return
	}
	m.goStart(rec.Ticket, rec.Pool, admitHeld, func(ctx context.Context) {
		_, _ = a.resumeAndWait(ctx, agentfsm.Resume{When: a.now(), Note: restartedNote, AdoptOnly: m.slots.paused(rec.Ticket)})
	})
}

// inTurn reports whether an agent recorded in st held a slot by it. Not a
// stalled one, which may have stalled between turns.
func inTurn(st state.AgentState) bool {
	return st == state.StateStarting || st == state.StateRefining || st == state.StateWorking
}

// adoptAttached takes on an agent a person had attached when the daemon
// last stopped. It has no conversation of ours: it holds its slot and
// takes its verbs from the TUI until its CLI reconnects and hands it back,
// or its lease expires. A person joined to a TUI session that outlived the
// daemon has the session taken back as it runs, still attached.
func (m *Manager) adoptAttached(ctx context.Context, rec *state.Agent) {
	s, joined, err := m.recovery.adoptSession(ctx, rec)
	if err != nil {
		// Left with nothing running, as an attach without a session is:
		// the hand-back resumes it, or says why it can't.
		m.opts.Logger.Warn("agents: adopting an attached agent's session", "agent", rec.ID, "err", err)
	}
	if !joined {
		s = nil
	}
	var holder string
	if rec.Lease != nil {
		holder = rec.Lease.Holder
	}
	attached := rec.State == state.StateAttached
	a, err := m.restore(rec, s, func(c *agentfsm.Ctx) {
		c.Joined = joined
		if attached {
			c.Holder, c.Lease = holder, rec.Lease != nil
		}
	})
	if err != nil {
		m.opts.Logger.Error("agents: restoring an attached agent", "agent", rec.ID, "err", err)
		return
	}
	if !attached {
		// The daemon stopped between taking the lease and moving the state:
		// its machine moves it, taking the lease on.
		a.post(agentfsm.Restored{When: a.now(), Lease: rec.Lease != nil, Holder: holder})
	}
	if joined {
		// Refused once fenced: its session is then stopped.
		_ = m.takeOn(ctx, a, a.session())
		return
	}
	if !m.slots.keep(a, true) {
		m.opts.Logger.Warn("agents: not taking on an attached agent: the daemon is stopping", "agent", rec.ID)
	}
}

// agentRole is what the team workflow decides about a new agent before it
// is created: its role briefing, a dev conversation to resume and where
// that conversation started.
type agentRole struct {
	wf     *tickets.Workflow
	role   string
	brief  string
	cwd    string
	resume *state.Agent
}

// Workflow event dispatch: the branches mirror the chart and read as one list.
//
//gocognit:ignore
func (m *Manager) prepareRole(ctx context.Context, rows *teamflow.Rows, t *tickets.Ticket) (*agentRole, error) {
	wf, role, err := m.workflowFor(ctx, rows, t)
	if err != nil {
		return nil, err
	}
	ar := &agentRole{wf: wf, role: role}
	if role == "" || wf == nil {
		return ar, nil
	}
	ar.brief = briefing.RoleBrief(role, m.opts.CLI, string(t.ID), m.roleInstructions(role))
	ar.resume, ar.cwd = m.roleResume(ctx, t.ID, wf, role)
	return ar, nil
}

func (m *Manager) roleResume(ctx context.Context, id ident.TicketID, wf *tickets.Workflow, role string) (*state.Agent, string) {
	if role != briefing.RoleDev && role != briefing.RoleLead {
		return nil, ""
	}
	prevID := teamflow.Owner(wf, role)
	if prevID == "" && m.opts.State.WorkflowSessions != nil {
		prevID, _ = m.opts.State.WorkflowSessions.LatestForRole(ctx, id, role)
	}
	if prevID == "" {
		return nil, ""
	}
	prev, err := m.opts.State.Agents.Get(ctx, prevID)
	if err != nil || prev.ConversationID == "" {
		return nil, ""
	}
	return prev, prev.ConversationDir
}

// recordReviewBasis keeps the heads a reviewer is given when it starts, so
// its approval names only what it read.
func (m *Manager) recordReviewBasis(ctx context.Context, rows *teamflow.Rows, ticket ident.TicketID, agent ident.AgentID, role string) error {
	if role != briefing.RoleReview || m.flow == nil || m.opts.State == nil || m.opts.State.ReviewBases == nil {
		return nil
	}
	cur, err := m.flow.OfRows(ctx, rows, ticket)
	if err != nil {
		return err
	}
	if cur == nil {
		return nil
	}
	return m.opts.State.ReviewBases.Save(ctx, ticket, agent, reviewedHeads(cur))
}

// startWorkflowRole appoints the new agent to the role the chart's stage
// needs (a system event) and, when the stage is waiting to start, records
// that the agent has started as its own principal. The chart row moves in
// ticketing, never in slop-bot state.
func (m *Manager) startWorkflowRole(ctx context.Context, rows *teamflow.Rows, t *tickets.Ticket, ar *agentRole, id ident.AgentID) error {
	if m.flow == nil || ar == nil || ar.role == "" {
		return nil
	}
	wf, err := m.flow.OfRows(ctx, rows, t.ID)
	if err != nil || wf == nil {
		return err
	}
	wf, err = m.appointWorkflowRole(ctx, rows, t.ID, ar.role, id, wf)
	if err != nil || wf == nil {
		return err
	}
	ev := startWorkflowEvent(wf, ar.role, id)
	if ev == nil {
		return nil
	}
	by := ident.AgentPrincipal(id, t.ID)
	if res, err := m.flow.Change(ctx, by, t.ID, &tickets.WorkflowChange{Event: ev}); err != nil {
		if errors.Is(err, tickets.ErrWorkflowRefused) {
			if cur, gErr := m.flow.OfRows(ctx, rows, t.ID); gErr == nil && cur != nil && workflowRoleWorking(cur) {
				return nil
			}
		}
		return err
	} else if res != nil {
		rows.Put(res.Workflow)
	}
	return nil
}

func (m *Manager) appointWorkflowRole(ctx context.Context, rows *teamflow.Rows, id ident.TicketID, role string, agent ident.AgentID, wf *tickets.Workflow) (*tickets.Workflow, error) {
	if owner := teamflow.Owner(wf, role); owner == agent && owner != "" {
		return wf, nil
	}
	ticketRole := tickets.RoleDev
	switch role {
	case briefing.RoleLead:
		ticketRole = tickets.RoleLead
	case briefing.RoleReview:
		ticketRole = tickets.RoleReviewer
	}
	ev := tickets.WorkflowAppoint{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}},
		Role:              ticketRole, Agent: agent,
	}
	res, err := m.flow.Change(ctx, ident.UserPrincipal(), id, &tickets.WorkflowChange{Event: ev})
	if err != nil {
		return nil, err
	}
	if res != nil {
		rows.Put(res.Workflow)
	}
	if ticketRole == tickets.RoleLead {
		m.syncChildLeads(ctx, id, agent)
	}
	return m.flow.OfRows(ctx, rows, id)
}

func startWorkflowEvent(wf *tickets.Workflow, role string, id ident.AgentID) tickets.WorkflowEvent {
	base := tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: id}}
	epic := wf.Ctx.Kind == tickets.WorkflowEpic
	switch {
	case role == briefing.RoleDev && !epic && startsDevStage(wf.Stage):
		return tickets.WorkflowStartWork{WorkflowEventBase: base}
	case role == briefing.RoleReview && !epic && wf.Stage == tickets.StageInReview:
		return tickets.WorkflowReviewerStart{WorkflowEventBase: base}
	case role == briefing.RoleLead && epic && startsLeadStage(wf.Stage):
		return tickets.WorkflowStartWork{WorkflowEventBase: base}
	default:
		return nil
	}
}

func startsDevStage(stage tickets.Stage) bool {
	return stage == tickets.StageDevReady || stage == tickets.StageChangesRequested
}

func startsLeadStage(stage tickets.Stage) bool {
	return stage == tickets.StageLeadIntake || stage == tickets.StageChangesRequested
}

// syncChildLeads records a new lead on the epic's open task children, so
// the lead can act on them as the chart's parent-lead rule expects.
func (m *Manager) syncChildLeads(ctx context.Context, epic ident.TicketID, lead ident.AgentID) {
	if m.flow == nil {
		return
	}
	all, err := tickets.ListAll(ctx, m.opts.Tickets, &tickets.Query{})
	if err != nil {
		m.opts.Logger.Warn("agents: listing an epic's children for the new lead", "epic", epic, "err", err)
		return
	}
	for _, child := range all {
		if child.Parent != epic {
			continue
		}
		wf, err := m.flow.Of(ctx, child.ID)
		if err != nil || wf == nil || wf.Ctx.Kind != tickets.WorkflowTask || wf.Ctx.Lead == lead {
			continue
		}
		_, err = m.flow.Change(ctx, ident.UserPrincipal(), child.ID, &tickets.WorkflowChange{
			Event: tickets.WorkflowAppoint{
				WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}},
				Role:              tickets.RoleLead, Agent: lead,
			},
		})
		if err != nil && !errors.Is(err, tickets.ErrWorkflowRefused) {
			m.opts.Logger.Warn("agents: recording the new lead on a child", "child", child.ID, "lead", lead, "err", err)
		}
	}
}
