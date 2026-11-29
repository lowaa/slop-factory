package agents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/lowaa/slop-factory/go-clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// Attach errors.
var (
	// ErrNotAttached is a hand-back, heartbeat or reconnect from a holder
	// whose attach has already been handed back.
	ErrNotAttached = errors.New("agents: the agent isn't attached by you")
	// ErrNoHandOver is a conversation whose harness has no TUI to hand over to.
	ErrNoHandOver = errors.New("agents: this agent can't be handed over to a TUI")
	// ErrStopping is a start or hand-back refused because the daemon is
	// stopping: worth retrying against the next one.
	ErrStopping = errors.New("slop-bot is stopping")
)

// errStoppingStart refuses a start on the caller's goroutine once Stop has
// begun. It is also ErrNoLiveAgent: the agent isn't run until the next
// start.
var errStoppingStart = fmt.Errorf("%w: %w; the agent resumes when it starts again", ErrNoLiveAgent, ErrStopping)

// handBackNote is what the agent reads first after a person had its
// conversation.
const handBackNote = "A person worked with you directly in your session. Continue the ticket from here."

// AttachRequest is `slop-bot attach`.
type AttachRequest struct {
	// Target is an agent id, or a ticket id for its live agent.
	Target string
	// Holder names the attached CLI: it is who the lease is held by, and
	// what a second attach is told.
	Holder string
	// Now interrupts the running turn instead of waiting for it to end.
	Now bool
	// NoResume releases the agent to the person: slop-bot stops running it.
	NoResume bool
}

// Attachment is what the attaching person needs.
type Attachment struct {
	// Agent is the agent as it was before the attach: its state and note.
	Agent *state.Agent
	Title string
	// Held are the messages waiting for the hand-back.
	Held []state.Message
	// Command runs the harness's TUI on the conversation, with a fresh agent
	// token so `slop-bot ask/done` work from inside it. Nil on a reattach.
	Command *harness.LaunchSpec
	// Released is set for NoResume: there is no hand-back.
	Released bool
	// Join says the person joins the agent's running session (Command is
	// a tmux attach): detaching hands it back, and quitting the harness
	// ends the session, which slop-bot then resumes.
	Join bool
}

// HandBackOutcome is what became of an agent when its attach ended.
type HandBackOutcome string

// Hand-back outcomes.
const (
	// Resumed: slop-bot is running the conversation again.
	Resumed HandBackOutcome = "resumed"
	// Finished: the agent called done from the TUI.
	Finished HandBackOutcome = "finished"
	// Ended: the agent ended during the attach (its ticket was cancelled).
	Ended HandBackOutcome = "ended"
)

// Event types for attach.
const (
	// EventAttaching: the attach is waiting for the agent's turn to settle.
	EventAttaching  = string(api.EventAttaching)
	EventAttached   = string(api.EventAttached)
	EventReattached = string(api.EventReattached)
	EventHandedBack = string(api.EventHandedBack)
	// EventTUILaunched: the attached CLI started the TUI.
	EventTUILaunched = string(api.EventTUILaunched)
	// EventJoinedExit: the harness exited in a session a person had joined.
	EventJoinedExit = string(api.EventJoinedExit)
)

// Record logs an attach event the daemon's routes observe, on the agent's
// ticket.
func (m *Manager) Record(ctx context.Context, typ string, id ident.AgentID, payload any) {
	ticket := ident.TicketID("")
	if r, ok := m.runner(id); ok {
		ticket = r.ticket
	}
	m.event(ctx, typ, id, ticket, payload)
}

func (m *Manager) lease(holder string) *state.Lease {
	return &state.Lease{Holder: holder, ExpiresAt: m.opts.Clock.Now().Add(m.opts.Config.Agents.AttachLease.D())}
}

// Attach takes an agent's conversation over for a person: it stops the
// conversation once its turn settles (or interrupts it first), takes the
// lease, and returns the TUI command that resumes it. The agent keeps its
// slot until it's handed back.
//
// The lease is taken only once the conversation has stopped: until then the
// runner's attaching flag refuses a second attach and holds the slot, so a
// long turn can't outlast a lease nothing is renewing yet, and the expiry
// sweep and detach have nothing to act on.
func (m *Manager) Attach(ctx context.Context, req *AttachRequest) (*Attachment, error) {
	a, err := m.resolveAgent(ctx, req.Target)
	if err != nil {
		return nil, err
	}
	// One attach per agent, even for the same holder: a reconnect is Reattach.
	if a.Lease != nil {
		return nil, &state.LeaseHeldError{Holder: a.Lease.Holder, ExpiresAt: a.Lease.ExpiresAt}
	}
	r, ok := m.runner(a.ID)
	// A parked agent is resumed for the person, as for a message, but
	// without one: a tell to an agent with open asks would answer them.
	if !ok && m.wakeParked(a.ID) {
		return nil, fmt.Errorf("%w: agent %s was parked to free a process, and slop-bot is resuming it: "+
			"attach again in a moment (it waits for a slot like any agent with work)", ErrNoLiveAgent, a.ID)
	}
	if !ok {
		return nil, fmt.Errorf("%w: agent %s isn't running", ErrNoLiveAgent, a.ID)
	}
	plan, err := m.stopForAttach(ctx, r, a, req)
	if err != nil {
		return nil, err
	}
	// From here the work outlives the request: the conversation is stopped,
	// and must end attached or resumed, not half-way.
	ctx = context.WithoutCancel(ctx)
	if err := m.opts.State.Agents.AcquireLease(ctx, a.ID, m.lease(req.Holder)); err != nil {
		m.abandonAttach(ctx, r, "the attach couldn't take its lease: "+err.Error())
		return nil, err
	}
	return m.takeOver(ctx, r, a, plan, req)
}

func (m *Manager) takeOver(ctx context.Context, r *runner, a *state.Agent, plan *harness.AttachPlan, req *AttachRequest) (*Attachment, error) {
	att := &Attachment{Agent: a}
	if t, err := m.opts.Tickets.Get(ctx, a.Ticket); err == nil {
		att.Title = t.Title
	}
	if req.NoResume {
		r.leave(attaching)
		r.setState(ctx, state.StateReleased, "released to "+req.Holder)
		m.dropLease(ctx, a.ID, req.Holder)
		m.forget(a.ID)
		att.Released, att.Command = true, plan.Command
		m.event(ctx, EventAttached, a.ID, a.Ticket, &api.AttachReleasedPayload{Holder: req.Holder, Released: true})
		return att, nil
	}
	if plan.Kind == harness.Join {
		// The person joins the session as it runs: its environment keeps
		// the agent's token, and the attach command (tmux) needs none.
		att.Command, att.Join = plan.Command, true
	} else {
		token, err := m.rotateToken(ctx, a.ID)
		if err != nil {
			m.dropLease(ctx, a.ID, req.Holder)
			m.abandonAttach(ctx, r, "the attach failed: "+err.Error())
			return nil, err
		}
		att.Command = withEnv(plan.Command, control.TokenEnv, token)
	}
	r.setState(ctx, state.StateAttached, "attached by "+req.Holder)
	r.leave(attaching)
	var err error
	att.Held, err = m.opts.State.Messages.Pending(ctx, state.AgentParty(a.ID))
	if err != nil {
		m.opts.Logger.Warn("agents: reading held messages", "agent", a.ID, "err", err)
	}
	m.event(ctx, EventAttached, a.ID, a.Ticket, &api.AttachPayload{Holder: req.Holder, Now: req.Now})
	return att, nil
}

// stopForAttach stops r's conversation for an attach, once its turn has
// settled (or, with Now, after interrupting it), and returns how to hand it
// over. r is left attaching: it holds its slot and its messages.
//
// If ctx ends first (the CLI gave up, or the daemon is stopping), it returns
// at once; the stop carries on, and the conversation is resumed once it has
// (see abandonAttach), so a person's Ctrl-C or a shutdown never waits on a
// long turn.
func (m *Manager) stopForAttach(ctx context.Context, r *runner, a *state.Agent, req *AttachRequest) (*harness.AttachPlan, error) {
	if err := m.beginAttach(ctx, r, a, req.Holder); err != nil {
		return nil, err
	}
	counted := true // beginAttach's count among the ends
	defer func() {
		if counted {
			m.ends.Done()
		}
	}()
	m.event(ctx, EventAttaching, a.ID, a.Ticket, &api.AttachPayload{Holder: req.Holder, Now: req.Now})
	plan, err := r.conv.AttachPlan(ctx)
	if err == nil && plan.Kind == harness.Join {
		return m.joinForAttach(ctx, r, a, plan, req)
	}
	if err == nil && (plan.Kind != harness.HandOver || plan.Command == nil) {
		err = fmt.Errorf("%w: %s has no TUI to hand over to", ErrNoHandOver, a.Harness)
	}
	if err != nil {
		r.leave(attaching)
		if !errors.Is(err, ErrNoHandOver) {
			err = fmt.Errorf("%w: %w", ErrNoHandOver, err)
		}
		return nil, err
	}
	counted = false // the stop's own goroutine gives it back
	if err := m.stopConvForAttach(ctx, r, a, req.Now); err != nil {
		return nil, err
	}
	return plan, nil
}

// stopConvForAttach stops r's conversation for a hand-over, after
// interrupting its turn with now, and waits for it to exit. Whichever of
// the stop and ctx's end comes second acts: the request goes on to the
// lease, or the stop, finding the request gone, resumes the conversation.
// Stop waits for it, as for any end.
func (m *Manager) stopConvForAttach(ctx context.Context, r *runner, a *state.Agent, now bool) error {
	// The actor's own context: the stop outlives the request, and ends with
	// the runner.
	stopCtx := r.ctx
	if now {
		if err := r.conv.Interrupt(stopCtx); err != nil {
			m.opts.Logger.Warn("agents: interrupting for an attach", "agent", a.ID, "err", err)
		}
	}
	const (
		undecided int32 = iota
		stoppedFirst
		gaveUpFirst
	)
	var decided atomic.Int32
	stopped := make(chan struct{})
	go func() {
		defer m.ends.Done() // counted by beginAttach
		_ = r.conv.Stop(stopCtx, false)
		<-r.exited
		close(stopped)
		if !decided.CompareAndSwap(undecided, stoppedFirst) {
			// Its hand-back outlives this runner, which it replaces.
			m.abandonAttach(context.WithoutCancel(stopCtx), r, "the attach was given up before its TUI started")
		}
	}()
	select {
	case <-stopped:
	case <-ctx.Done():
		if decided.CompareAndSwap(undecided, gaveUpFirst) {
			return fmt.Errorf("agents: attaching %s: %w", a.ID, ctx.Err())
		}
		<-stopped
	}
	r.mu.Lock()
	finishing := r.life != attaching
	r.turn = noTurn
	r.mu.Unlock()
	if finishing {
		// It called done in the turn the attach waited for, or the daemon
		// is stopping: either way there's nothing to attach to.
		return fmt.Errorf("%w: agent %s finished while its turn settled", ErrNoLiveAgent, a.ID)
	}
	return nil
}

// beginAttach marks r attaching for holder, refusing a runner that is
// finishing, attached, or already being attached by someone.
//
// It runs on r's actor, so a delivery in flight either finishes first, and
// the slot queue entry it made is dropped below, or sees the attach and
// holds its messages. Between the two, it would queue the attached agent
// after the drop: at the front of its pool, for a slot it never takes,
// stalling every agent behind it.
func (m *Manager) beginAttach(ctx context.Context, r *runner, a *state.Agent, holder string) error {
	res, ok := r.call(ctx, &agentEvent{kind: evBeginAttach, agent: a, holder: holder})
	switch {
	case ok:
		return res.err
	case ctx.Err() != nil:
		return ctx.Err()
	}
	return fmt.Errorf("%w: agent %s isn't running", ErrNoLiveAgent, a.ID)
}

func (m *Manager) beginAttachOnActor(r *runner, a *state.Agent, holder string) error {
	r.mu.Lock()
	switch {
	case r.life == attaching:
		pending := r.attachHolder
		r.mu.Unlock()
		return &state.LeaseHeldError{Holder: pending, ExpiresAt: m.opts.Clock.Now().Add(m.opts.Config.Agents.AttachLease.D())}
	case r.st == state.StateAttached || r.conv == nil:
		r.mu.Unlock()
		return fmt.Errorf("%w: agent %s is already attached", state.ErrConflict, a.ID)
	case !r.enterLocked(attaching):
		r.mu.Unlock()
		return fmt.Errorf("%w: agent %s is finishing", ErrNoLiveAgent, a.ID)
	}
	r.attachHolder = holder
	// Counted among the ends Stop waits for from here, under the lock a
	// drain marks the runner draining under: so it comes before the drain
	// waits, never after. stopForAttach gives it back.
	m.ends.Add(1)
	r.mu.Unlock()
	// An agent waiting for a slot gives up its place: attached, it holds a
	// slot of its own, and left at the front it would stall its pool.
	m.slots.dequeue(r.id)
	return nil
}

// abandonAttach resumes a conversation an attach stopped but never handed
// over. A daemon that is stopping leaves it for the next start to resume.
func (m *Manager) abandonAttach(ctx context.Context, r *runner, why string) {
	if m.slots.draining() || r.phase() != attaching {
		r.leave(attaching)
		return
	}
	r.setState(ctx, state.StateAttached, why)
	r.leave(attaching)
	if _, err := m.handBack(ctx, r.id, why, nil); err != nil {
		m.opts.Logger.Warn("agents: resuming after an abandoned attach", "agent", r.id, "err", err)
	}
}

// LiveAgent is the live agent target names: an agent id, or a ticket id.
func (m *Manager) LiveAgent(ctx context.Context, target string) (*state.Agent, error) {
	return m.resolveAgent(ctx, target)
}

// dropLease releases a lease the caller holds, where failing to is only
// worth a log: it would expire anyway. One already released is fine.
func (m *Manager) dropLease(ctx context.Context, id ident.AgentID, holder string) {
	if err := m.opts.State.Agents.ReleaseLease(ctx, id, holder); err != nil && !errors.Is(err, state.ErrConflict) {
		m.opts.Logger.Warn("agents: releasing an attach lease", "agent", id, "err", err)
	}
}

// Reattach is an attached CLI reconnecting after a daemon restart: it
// renews the lease it still holds, in one conditional write, so it can't
// re-take one the sweep or a detach handed back meanwhile; that is
// ErrNotAttached, and the CLI must end its TUI.
func (m *Manager) Reattach(ctx context.Context, target, holder string) (*Attachment, error) {
	a, err := m.resolveAgent(ctx, target)
	if err != nil {
		return nil, err
	}
	if err := m.Heartbeat(ctx, a.ID, holder); err != nil {
		return nil, err
	}
	m.event(ctx, EventReattached, a.ID, a.Ticket, &api.ReattachedPayload{Holder: holder})
	return &Attachment{Agent: a}, nil
}

// Heartbeat renews holder's lease on the agent.
func (m *Manager) Heartbeat(ctx context.Context, id ident.AgentID, holder string) error {
	if err := m.opts.State.Agents.RenewLease(ctx, id, m.lease(holder)); err != nil {
		if errors.Is(err, state.ErrConflict) {
			return fmt.Errorf("%w: %w", ErrNotAttached, err)
		}
		return err
	}
	return nil
}

// StreamOpen marks an attached CLI's stream as open in this daemon until
// the returned func is called: the expiry sweep leaves such an agent
// alone, since its heartbeat (late after a suspend, say) is still coming.
func (m *Manager) StreamOpen(id ident.AgentID) func() { return m.slots.streamOpen(id) }

// HandBack ends holder's attach: the person quit the TUI, was detached, or
// hung up. why is recorded with it.
func (m *Manager) HandBack(ctx context.Context, id ident.AgentID, holder, why string) (HandBackOutcome, error) {
	return m.handBack(ctx, id, why, func(ctx context.Context) error {
		if err := m.opts.State.Agents.ReleaseLease(ctx, id, holder); err != nil {
			if errors.Is(err, state.ErrConflict) {
				return fmt.Errorf("%w: %w", ErrNotAttached, err)
			}
			return err
		}
		return nil
	})
}

// handedBackable reports whether r is an attached agent a hand-back runs
// again: not one that has ended, or is finishing or stopping.
func (r *runner) handedBackable() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.st == state.StateAttached && !r.life.stopping()
}

// handBack runs an agent again once release (nil for none) has let go of
// its lease: it resumes the conversation with a note and the held
// messages, or finishes the agent if it called done from the TUI.
//
// It holds the ticket's start place from before the release, as a start
// does, so Stop waits for it rather than returning while it still writes;
// once a stop is under way it is refused with the lease still held, and the
// attach is handed back to the next daemon, by the CLI's reconnect or the
// lease's expiry.
func (m *Manager) handBack(ctx context.Context, id ident.AgentID, why string, release func(context.Context) error) (HandBackOutcome, error) {
	if release == nil {
		release = func(context.Context) error { return nil }
	}
	r, ok := m.runner(id)
	if !ok {
		return Ended, release(ctx)
	}
	startCtx, done, err := m.claimStart(ctx, r.ticket, r.pool)
	if err != nil {
		return "", err
	}
	defer done()
	if err := release(ctx); err != nil {
		return "", err
	}
	// The start waited for may have changed the agent (ended it, or resumed
	// it): only the attached runner this hand-back is for is run again.
	if cur, ok := m.runner(id); !ok || cur != r || !r.handedBackable() {
		return Ended, nil
	}
	r.mu.Lock()
	decl, summary := r.decl, r.summary
	r.mu.Unlock()
	if err := m.opts.State.Agents.SetDeclared(ctx, id, "", ""); err != nil {
		m.opts.Logger.Warn("agents: clearing an attach's declaration", "agent", id, "err", err)
	}
	if decl == declDone {
		err := m.finish(ctx, r, summary)
		if err == nil {
			m.event(ctx, EventHandedBack, id, r.ticket, &api.HandedBackPayload{Why: why, Outcome: string(Finished)})
			return Finished, nil
		}
		// The ticket couldn't be finished: the agent is resumed, and told.
		decl, summary = declNone, ""
		r.consume(declDone)
		m.enqueueNotice(ctx, r, fmt.Sprintf("`done` didn't go through: %v. The ticket isn't finished: carry on, "+
			"or say what you're waiting for.", err))
	}
	if decl == declNone {
		// An ask still open from before the attach is still waiting on the
		// user: the resumed turn ends in waiting_user, not a nudge.
		if open, err := m.opts.State.Messages.OpenAsksFrom(ctx, id); err == nil && len(open) > 0 {
			decl = declAsk
		}
	}
	if r.joined() {
		return m.rejoin(ctx, r, decl, summary, why), nil
	}
	return m.resumeHandedBack(ctx, startCtx, r, &handedBack{why: why, decl: decl, summary: summary})
}

// handedBack is what a hand-back carries into the resumed conversation.
type handedBack struct {
	why     string
	decl    declared
	summary string
}

// resumeHandedBack resumes a handed-back agent's conversation in place of
// its attached runner r, carrying what it declared from the TUI.
//
// The resume runs under startCtx, the hand-back's start place: it is
// bounded and cancelled as goStart's are, so a hung handshake can't hold up
// the caller (the lease sweeper, which Stop waits on) for ever, and a sync
// leaves the ticket to it.
func (m *Manager) resumeHandedBack(ctx, startCtx context.Context, r *runner, hb *handedBack) (HandBackOutcome, error) {
	id, why, decl, summary := r.id, hb.why, hb.decl, hb.summary
	a, err := m.opts.State.Agents.Get(ctx, id)
	if err != nil {
		return "", err
	}
	// The old session must be gone before the new one starts under its
	// name: a joined one the person quit says so (Gone) before the driver
	// has removed it, and its exit comes once it has.
	select {
	case <-r.exited:
	case <-startCtx.Done():
		// Like a resume that failed: recovered, never left attached with
		// no lease and nothing running it.
		return "", m.handBackFailed(ctx, r, fmt.Errorf("its old session hasn't gone: %w", startCtx.Err()))
	}
	s, err := m.startConversation(startCtx, a)
	if err != nil {
		return "", m.handBackFailed(ctx, r, err)
	}
	payload := &api.HandedBackPayload{Why: why, Outcome: string(Resumed)}
	// A harness whose protocol reports the id (Codex, pi) could hand back a
	// different one; the next restart must resume the one now running.
	if got := s.conv.Ref().ID; got != a.ConversationID {
		m.opts.Logger.Warn("agents: the conversation id changed across an attach", "agent", id, "was", a.ConversationID, "now", got)
		payload.ConversationWas = a.ConversationID
	}
	nr, ok := m.adoptHandBack(ctx, r, &adoption{id: id, ticket: a.Ticket, harness: a.Harness, pool: a.Pool, started: s,
		st: state.StateAttached, decl: decl, summary: summary, holdsSlot: true})
	if !ok {
		return Ended, nil
	}
	m.event(ctx, EventHandedBack, id, a.Ticket, payload)
	if _, err := m.opts.State.Messages.Enqueue(ctx, &state.NewMessage{
		From: state.UserParty, To: state.AgentParty(id), Kind: state.KindSystem, Body: handBackNote,
	}); err != nil {
		m.opts.Logger.Warn("agents: queueing the hand-back note", "agent", id, "err", err)
	}
	nr.setState(ctx, state.StateStarting, "handed back: "+why)
	// In step with its ticket: a new repo's worktree posted to the runner
	// this one replaced was dropped with it.
	m.syncNow(ctx, a.Ticket)
	m.deliverTo(ctx, nr)
	return Resumed, nil
}

// handBackFailed handles a hand-back whose resume failed: like a harness
// that died, it is retried, then given up on, never left live with nothing
// running it. A daemon stopping leaves it for the next start (see resume).
func (m *Manager) handBackFailed(ctx context.Context, r *runner, err error) error {
	if m.base.Err() != nil {
		return fmt.Errorf("agents: handing back %s: %w", r.id, err)
	}
	r.setState(ctx, state.StateCrashed, "couldn't resume after an attach: "+err.Error())
	m.tellUser(ctx, r.id, fmt.Sprintf("agent %s (ticket %s) couldn't be resumed after its attach: %v; slop-bot is retrying", r.id, r.ticket, err))
	m.forget(r.id)
	m.goRecover(r)
	return err
}

// claimStart holds ticket's start place for a start run on the caller's
// goroutine, as goStart does for its own: Stop waits for it, and its context
// is bounded by startTimeout and cancelled by Stop. done gives the place
// back. A start already in flight for the ticket (the agent's own spawn
// still settling, say) is waited for, not raced or given up on: it is
// itself bounded by startTimeout, and Stop ends the wait.
func (m *Manager) claimStart(ctx context.Context, ticket ident.TicketID, pool state.Pool) (context.Context, func(), error) {
	for {
		inFlight, err := m.slots.claim(ticket, pool)
		if err != nil {
			return nil, nil, err
		}
		if inFlight == nil {
			startCtx, cancel := context.WithTimeout(m.base, m.startTimeout())
			return startCtx, func() {
				cancel()
				m.settled(ticket)
				m.starts.Done()
			}, nil
		}
		if m.startBusy != nil {
			m.startBusy(ticket)
		}
		select {
		case <-inFlight:
		case <-m.base.Done():
			return nil, nil, errStoppingStart
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
}

// adoptHandBack adopts a hand-back's resumed conversation in place of the
// attached runner it replaces, unless that runner ended while the
// conversation started (its ticket was cancelled or finished): then the
// conversation is stopped, and nothing runs for the ended agent. It holds
// syncMu, so a sync that would end the agent comes before the check, and
// finds the new runner after it.
func (m *Manager) adoptHandBack(ctx context.Context, old *runner, a *adoption) (*runner, bool) {
	if r, decided := m.adoptHandBackLocked(ctx, old, a); decided {
		return r, r != nil
	}
	// Stopped outside syncMu: a forced stop can take its grace, and every
	// ticket's sync would wait on it.
	_ = a.conv.Stop(context.WithoutCancel(ctx), true)
	m.opts.Logger.Info("agents: the agent ended while it was handed back", "agent", a.id)
	return nil, false
}

// adoptHandBackLocked adopts a's runner under syncMu if old still stands,
// reporting decided false when it doesn't.
func (m *Manager) adoptHandBackLocked(ctx context.Context, old *runner, a *adoption) (*runner, bool) {
	m.syncMu.Lock()
	defer m.syncMu.Unlock()
	cur, ok := m.runner(a.id)
	if !ok || cur != old || old.isEnding() {
		return nil, false
	}
	r, err := m.adopt(ctx, a)
	if err != nil {
		return nil, true
	}
	return r, true
}

// sweepLeases hands back every attach whose lease has expired: its CLI
// stopped heartbeating, and didn't reconnect after a daemon restart.
func (m *Manager) sweepLeases(ctx context.Context) {
	now := m.opts.Clock.Now()
	expired, err := m.opts.State.Agents.ExpiredLeases(ctx, now)
	if err != nil {
		m.opts.Logger.Warn("agents: listing expired attach leases", "err", err)
		return
	}
	for _, a := range expired {
		if m.slots.streaming(a.ID) {
			continue
		}
		var lost bool
		_, err := m.handBack(ctx, a.ID, "its attach lease expired", func(ctx context.Context) error {
			err := m.opts.State.Agents.ReleaseExpiredLease(ctx, a.ID, a.Lease.Holder, now)
			// A heartbeat or reconnect that beat this sweep wins.
			lost = err != nil
			return err
		})
		if err != nil && !lost && !errors.Is(err, ErrStopping) {
			m.opts.Logger.Warn("agents: handing back an expired attach", "agent", a.ID, "err", err)
		}
	}
}

// declare records what the agent says it is doing. Declared from inside an
// attached TUI, it is also kept in state.db: the hand-back acts on it, and
// may come after a daemon restart.
func (m *Manager) declare(ctx context.Context, r *runner, d declared, summary string) {
	r.declare(d, summary)
	if r.state() != state.StateAttached {
		return
	}
	if err := m.opts.State.Agents.SetDeclared(ctx, r.id, string(d), summary); err != nil {
		m.opts.Logger.Warn("agents: recording an attached agent's declaration", "agent", r.id, "err", err)
	}
}

// sweepEvery is the sweeper's period: half the attach lease, so an
// expired lease is handed back within half a lease of expiring.
func (m *Manager) sweepEvery() time.Duration {
	return max(m.opts.Config.Agents.AttachLease.D()/2, 1)
}

// sweeper runs sweepLeases and remindAsks on tick until Stop. The ticker is
// made by Start, so time a test moves after Start is seen.
func (m *Manager) sweeper(tick clock.Ticker) {
	defer close(m.swept)
	// The base context, so Stop cancels a sweep in flight rather than
	// leaving it writing to state.db as the daemon closes it.
	ctx := m.base
	defer tick.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-tick.C():
			m.sweepLeases(ctx)
			m.remindAsks(ctx)
		}
	}
}

// withEnv is spec with key set in its environment, replacing any value.
func withEnv(spec *harness.LaunchSpec, key, value string) *harness.LaunchSpec {
	out := *spec
	out.Args = slices.Clone(spec.Args)
	out.Env = slices.DeleteFunc(slices.Clone(spec.Env), func(kv string) bool { return strings.HasPrefix(kv, key+"=") })
	out.Env = append(out.Env, key+"="+value)
	return &out
}
