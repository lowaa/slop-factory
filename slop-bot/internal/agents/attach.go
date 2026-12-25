package agents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/lowaa/go-statechart/chartactor"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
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
	// Terminal restricts a browser request to a previously inspected session.
	Terminal *Terminal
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
	Input  func(context.Context, []byte) error
	Exited <-chan struct{}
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
	if a, ok := m.agentOf(id); ok {
		ticket = a.ticket
	}
	m.notify.event(ctx, typ, id, ticket, payload)
}

// Attach takes an agent's conversation over for a person, through its
// machine: it stops the conversation once its turn settles (or interrupts
// it first), takes the lease, and returns the TUI command that resumes it;
// or, for a session a person can join (a TUI in tmux), takes the lease and
// lets them join it as it runs. The agent keeps its slot until it's handed
// back.
//
// The lease is taken only once the conversation has stopped: until then the
// machine refuses a second attach and holds the slot, so a long turn can't
// outlast a lease nothing is renewing yet, and the expiry sweep and detach
// have nothing to act on. If ctx ends first (the CLI gave up, or the daemon
// is stopping), it returns at once; the stop carries on, and the
// conversation is resumed once it has, so a person's Ctrl-C or a shutdown
// never waits on a long turn.
func (m *Manager) Attach(ctx context.Context, req *AttachRequest) (*Attachment, error) {
	a, err := m.attachTarget(ctx, req)
	if err != nil {
		return nil, err
	}
	// One attach per agent, even for the same holder: a reconnect is Reattach.
	if a.Lease != nil {
		return nil, &state.LeaseHeldError{Holder: a.Lease.Holder, ExpiresAt: a.Lease.ExpiresAt}
	}
	r, ok := m.runner(a.ID)
	if !ok {
		return nil, m.notRunningError(a.ID, req)
	}
	if !r.move.TryRLock() {
		return nil, fmt.Errorf("%w: agent %s is moving", ErrNoLiveAgent, a.ID)
	}
	defer r.move.RUnlock()
	plan, err := m.attachPlan(ctx, r, a, req)
	if err != nil {
		return nil, err
	}
	// A join stops nothing, so its lease is taken first; one the machine
	// refuses, it lets go.
	join := plan.kind == agentfsm.PlanJoin
	if join {
		if err := m.handOver.take(ctx, a.ID, req.Holder); err != nil {
			return nil, err
		}
	}
	done, err := chartactor.CallAs[agentfsm.AttachDone](ctx, r.actor, func(id agentfsm.CallID) agentfsm.Event {
		return agentfsm.Attach{When: r.now(), Call: id, Holder: req.Holder, Now: req.Now, NoResume: req.NoResume,
			WaitForTurn: req.Terminal != nil, Plan: plan.kind, Gen: plan.gen, LeaseTaken: join}
	})
	if join {
		m.leaseInStep(ctx, r, req.Holder, err)
	}
	if err != nil {
		return nil, m.attachRefused(r, a, err)
	}
	return m.attachment(ctx, a, plan, &done)
}

// notRunningError refuses an attach to agent id, which has no conversation
// running. A parked agent is resumed for the person, as for a message, but
// without one: a tell to an agent with open asks would answer them. A drain
// resumes nothing until its host is back in service.
func (m *Manager) notRunningError(id ident.AgentID, req *AttachRequest) error {
	if err := m.pausedError(id); err != nil {
		return err
	}
	if req.Terminal == nil && m.wakeParked(id) {
		return parkedAttachError(id)
	}
	return fmt.Errorf("%w: agent %s isn't running", ErrNoLiveAgent, id)
}

type turnWaiter interface{ WaitForTurn(context.Context) bool }

// attachPlan is how the agent's conversation is handed to a person, as the
// conversation says. A harness with no TUI to hand over to, and a session
// that can't be joined as asked, are ErrNoHandOver; an agent with nothing
// running the machine refuses.
type attachPlan struct {
	gen    int
	input  func(context.Context, []byte) error
	exited <-chan struct{}
	kind   agentfsm.Plan
	spec   *harness.LaunchSpec
}

func (m *Manager) attachPlan(ctx context.Context, r *agent, a *state.Agent, req *AttachRequest) (*attachPlan, error) {
	s := r.session()
	if s == nil || s.hasExited() {
		return &attachPlan{kind: agentfsm.PlanNone}, nil
	}
	if req.Terminal != nil && req.Terminal.exited != s.exited {
		return nil, ErrNoLiveAgent
	}
	plan, err := s.conv.AttachPlan(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoHandOver, err)
	}
	result, err := s.driverPlan(a, req, plan)
	if err == nil && req.Terminal != nil && result.kind == agentfsm.PlanHandOver {
		result.exited = r.actor.Done()
	}
	return result, err
}

func (s *session) driverPlan(a *state.Agent, req *AttachRequest, plan *harness.AttachPlan) (*attachPlan, error) {
	switch {
	case plan.Kind == harness.Join && (req.NoResume || plan.Command == nil):
		return nil, fmt.Errorf("%w: %s's session can't be released to you; attach to work in it, then detach to hand it back",
			ErrNoHandOver, a.Harness)
	case plan.Kind == harness.Join && (!s.caps.Joinable || !s.caps.OutlivesDaemon):
		return nil, fmt.Errorf("%w: %s's session doesn't outlive slop-bot, so it can't be joined", ErrNoHandOver, a.Harness)
	case plan.Kind == harness.Join:
		return s.joinPlan(plan, req.Terminal != nil)
	case plan.Kind != harness.HandOver || plan.Command == nil:
		return nil, fmt.Errorf("%w: %s has no TUI to hand over to", ErrNoHandOver, a.Harness)
	}
	if _, ok := s.conv.(turnWaiter); req.Terminal != nil && !ok {
		return nil, ErrNoHandOver
	}
	return &attachPlan{kind: agentfsm.PlanHandOver, spec: plan.Command, gen: s.gen}, nil
}

func (s *session) joinPlan(plan *harness.AttachPlan, browser bool) (*attachPlan, error) {
	if !browser {
		return &attachPlan{kind: agentfsm.PlanJoin, spec: plan.Command, gen: s.gen}, nil
	}
	if plan.Display == nil || plan.Input == nil {
		return nil, ErrNoHandOver
	}
	return &attachPlan{kind: agentfsm.PlanJoin, spec: plan.Display, input: plan.Input, exited: s.exited, gen: s.gen}, nil
}

// attachRefused is the error an attach the machine refused, or whose caller
// gave up, returns.
func (m *Manager) attachRefused(r *agent, a *state.Agent, err error) error {
	switch {
	case errors.Is(err, agentfsm.ErrAlreadyAttached):
		return fmt.Errorf("%w: agent %s is already attached", state.ErrConflict, a.ID)
	case errors.Is(err, agentfsm.ErrAttachPending):
		return &state.LeaseHeldError{Holder: r.status.Load().Holder, ExpiresAt: m.opts.Clock.Now().Add(m.cfg().Agents.AttachLease.D())}
	case errors.Is(err, agentfsm.ErrParked):
		return parkedAttachError(a.ID)
	case errors.Is(err, agentfsm.ErrFinishing):
		return fmt.Errorf("%w: agent %s is finishing", ErrNoLiveAgent, a.ID)
	case errors.Is(err, agentfsm.ErrStopping):
		return errStoppingStart
	case errors.Is(err, agentfsm.ErrNoHandOver):
		return fmt.Errorf("%w: %s has no TUI to hand over to", ErrNoHandOver, a.Harness)
	case errors.Is(err, agentfsm.ErrNotLive):
		return fmt.Errorf("%w: agent %s isn't running", ErrNoLiveAgent, a.ID)
	case errors.Is(err, chartactor.ErrClosed), errors.Is(err, chartactor.ErrDropped):
		return fmt.Errorf("%w: agent %s isn't running", ErrNoLiveAgent, a.ID)
	}
	return fmt.Errorf("agents: attaching %s: %w", a.ID, err)
}

func parkedAttachError(id ident.AgentID) error {
	return fmt.Errorf("%w: agent %s was parked to free a process, and slop-bot is resuming it: "+
		"attach again in a moment (it waits for a slot like any agent with work)", ErrNoLiveAgent, id)
}

// attachment is what the person attaching needs, once the machine has
// handed the conversation over.
func (m *Manager) attachment(ctx context.Context, a *state.Agent, plan *attachPlan, done *agentfsm.AttachDone) (*Attachment, error) {
	spec := plan.spec
	att := &Attachment{Agent: a, Input: plan.input, Exited: plan.exited}
	if t, err := m.opts.Tickets.Get(ctx, a.Ticket); err == nil {
		att.Title = t.Title
	}
	switch {
	case done.Released:
		att.Released, att.Command = true, spec
		return att, nil
	case done.Join:
		// The person joins the session as it runs: its environment keeps
		// the agent's token, and the attach command (tmux) needs none.
		att.Command, att.Join = spec, true
	default:
		att.Command = withEnv(spec, api.AgentTokenEnv, done.Token)
	}
	var err error
	att.Held, err = m.opts.State.Messages.Pending(ctx, state.AgentParty(a.ID))
	if err != nil {
		m.opts.Logger.Warn("agents: reading held messages", "agent", a.ID, "err", err)
	}
	return att, nil
}

// LiveAgent is the live agent target names: an agent id, or a ticket id.
func (m *Manager) LiveAgent(ctx context.Context, target string) (*state.Agent, error) {
	return m.resolveAgent(ctx, target)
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
	m.notify.event(ctx, EventReattached, a.ID, a.Ticket, &api.ReattachedPayload{Holder: holder})
	return &Attachment{Agent: a}, nil
}

// Heartbeat renews holder's lease on the agent.
func (m *Manager) Heartbeat(ctx context.Context, id ident.AgentID, holder string) error {
	return m.handOver.renew(ctx, id, holder)
}

// AttachOver reports whether a renewal failed because the lease or worker
// is gone. An open stream can retry other errors on its next heartbeat.
func AttachOver(err error) bool {
	return errors.Is(err, ErrNotAttached) || errors.Is(err, state.ErrEnded) || errors.Is(err, state.ErrNotFound)
}

// StreamOpen marks an attached CLI's stream as open in this daemon until
// the returned func is called: the expiry sweep leaves such an agent
// alone, since its heartbeat (late after a suspend, say) is still coming.
func (m *Manager) StreamOpen(id ident.AgentID) func() { return m.slots.streamOpen(id) }

// HandBack ends holder's attach: the person quit the TUI, was detached, or
// hung up. why is recorded with it. The lease is the machine's to let go
// of, as it takes the hand-back.
func (m *Manager) HandBack(ctx context.Context, id ident.AgentID, holder, why string) (HandBackOutcome, error) {
	return m.handBack(ctx, &handBackReq{id: id, holder: holder, why: why, release: func(ctx context.Context) error {
		return m.handOver.releaseHeld(ctx, id, holder)
	}})
}

// handBackReq is one hand-back. release lets go of the lease of an agent
// nothing runs here; check, when set, decides whether the hand-back goes
// ahead at all: the expiry sweep's, which a heartbeat since wins.
type handBackReq struct {
	id      ident.AgentID
	holder  string
	why     string
	release func(context.Context) error
	check   func(context.Context) error
}

// handBack ends an attach, through the agent's machine: it rejoins a
// joined session still running, resumes the conversation with a note and
// the held messages, or finishes the agent if it called done from the TUI.
//
// The lease is the machine's decision alone: the step that takes the
// hand-back lets it go (its ReleaseLease), and every refusal (not attached,
// not the holder's, a hand-over or a hand-back already under way, a stop
// under way, which leaves the attach to the next daemon) keeps it, as does
// a call the machine never had.
func (m *Manager) handBack(ctx context.Context, req *handBackReq) (HandBackOutcome, error) {
	r, ok := m.agentOf(req.id)
	if !ok {
		// Nothing runs it here: the lease, if it is still the holder's, is
		// all there is to let go of.
		if req.release != nil {
			return Ended, req.release(ctx)
		}
		return Ended, m.handOver.releaseHeld(ctx, req.id, req.holder)
	}
	// Caught up with the conversation first: the hand-back mustn't overtake
	// an event the pump has under way.
	if err := r.caughtUp(ctx); err != nil {
		return "", err
	}
	if req.check != nil {
		if err := req.check(ctx); err != nil {
			return "", err
		}
	}
	s := r.session()
	gone := s != nil && (s.hasExited() || s.gone())
	refining := r.refining(ctx)
	// Waited for: its resume is a start, bounded and cancelled by Stop as
	// one is, which a caller (the lease sweep, which Stop waits for) holds
	// until it settles. A caller gone before the machine has it withdraws
	// it, and the attach stands.
	out, err := chartactor.CallAs[agentfsm.HandBackOutcome](ctx, r.actor, func(id agentfsm.CallID) agentfsm.Event {
		return agentfsm.HandBack{When: r.now(), Call: id, Holder: req.holder, Why: req.why, SessionGone: gone, Refining: refining}
	})
	return handedBack(r, req.id, out, err)
}

// handedBack is what a hand-back's Call came to, as the API says it.
func handedBack(r *agent, id ident.AgentID, out agentfsm.HandBackOutcome, err error) (HandBackOutcome, error) {
	switch {
	case errors.Is(err, agentfsm.ErrNotAttached):
		return "", fmt.Errorf("%w: %w", ErrNotAttached, err)
	case errors.Is(err, agentfsm.ErrStopping):
		return "", errStoppingStart
	case errors.Is(err, chartactor.ErrClosed), errors.Is(err, chartactor.ErrDropped):
		if !r.status.Load().Ended {
			return "", errStoppingStart // the attach stands, for the next daemon
		}
		return Ended, nil
	case err != nil:
		return "", fmt.Errorf("agents: handing back %s: %w", id, err)
	}
	return HandBackOutcome(out), nil
}

// leaseInStep keeps the lease a join took for holder on r in step with
// what r's machine had of the join's Call, on every outcome. A Call the
// machine had (answered, or refused for a reason of its own) is the
// machine's: its transitions keep the lease or let it go. One it never had
// (withdrawn, or dropped as the actor closed) lets it go, as the machine
// never knew of it. One whose caller gave up as it ran is the machine's
// too, but the join it may have made for nobody is handed back now, not
// when the lease expires. (A hand-back takes nothing first: the machine's
// step that takes it lets the lease go.)
func (m *Manager) leaseInStep(ctx context.Context, r *agent, holder string, err error) {
	ctx = context.WithoutCancel(ctx)
	abandoned := errors.Is(err, chartactor.ErrAbandoned)
	// A caller's ctx done before its Call was even queued is a bare ctx
	// error: the machine never had that one either.
	never := !abandoned && (errors.Is(err, chartactor.ErrWithdrawn) || errors.Is(err, chartactor.ErrClosed) ||
		errors.Is(err, chartactor.ErrDropped) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded))
	switch {
	case never:
		m.handOver.release(ctx, r.id, holder)
	case abandoned:
		_, _ = m.handBack(ctx, &handBackReq{id: r.id, holder: holder, why: "the attach was given up"})
	}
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
			startCtx, cancel := withTimeout(m.base, m.opts.Clock, m.startTimeout())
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

// awaitStart waits until no start is in flight for ticket: each one, and
// one begun as the last settled. Each is bounded by startTimeout; the
// caller's context and Stop end the wait.
func (m *Manager) awaitStart(ctx context.Context, ticket ident.TicketID) error {
	for {
		inFlight := m.slots.startSettled(ticket)
		if inFlight == nil {
			return nil
		}
		if m.startBusy != nil {
			m.startBusy(ticket)
		}
		select {
		case <-inFlight:
		case <-m.base.Done():
			return errStoppingStart
		case <-ctx.Done():
			return ctx.Err()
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
