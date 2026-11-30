package agents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/lowaa/go-fsm/fsmactor"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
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
	if a, ok := m.agentOf(id); ok {
		ticket = a.ticket
	}
	m.event(ctx, typ, id, ticket, payload)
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
		return nil, parkedAttachError(a.ID)
	}
	if !ok {
		return nil, fmt.Errorf("%w: agent %s isn't running", ErrNoLiveAgent, a.ID)
	}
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
	done, err := fsmactor.CallAs[agentfsm.AttachDone](ctx, r.actor, func(id agentfsm.CallID) agentfsm.Event {
		return agentfsm.Attach{When: r.now(), Call: id, Holder: req.Holder, Now: req.Now, NoResume: req.NoResume,
			Plan: plan.kind, LeaseTaken: join}
	})
	r.settled(ctx)
	if join {
		m.leaseInStep(ctx, r, req.Holder, leaseTaken, err)
	}
	if err != nil {
		return nil, m.attachRefused(r, a, err)
	}
	return m.attachment(ctx, a, plan.spec, &done)
}

// attachPlan is how the agent's conversation is handed to a person, as the
// conversation says. A harness with no TUI to hand over to, and a session
// that can't be joined as asked, are ErrNoHandOver; an agent with nothing
// running the machine refuses.
type attachPlan struct {
	kind agentfsm.Plan
	spec *harness.LaunchSpec
}

func (m *Manager) attachPlan(ctx context.Context, r *agent, a *state.Agent, req *AttachRequest) (*attachPlan, error) {
	s := r.session()
	if s == nil || s.hasExited() {
		return &attachPlan{kind: agentfsm.PlanNone}, nil
	}
	plan, err := s.conv.AttachPlan(ctx)
	switch {
	case err != nil:
		return nil, fmt.Errorf("%w: %w", ErrNoHandOver, err)
	case plan.Kind == harness.Join && (req.NoResume || plan.Command == nil):
		return nil, fmt.Errorf("%w: %s's session can't be released to you; attach to work in it, then detach to hand it back",
			ErrNoHandOver, a.Harness)
	case plan.Kind == harness.Join && (!s.caps.Joinable || !s.caps.OutlivesDaemon):
		return nil, fmt.Errorf("%w: %s's session doesn't outlive slop-bot, so it can't be joined", ErrNoHandOver, a.Harness)
	case plan.Kind == harness.Join:
		return &attachPlan{kind: agentfsm.PlanJoin, spec: plan.Command}, nil
	case plan.Kind != harness.HandOver || plan.Command == nil:
		return nil, fmt.Errorf("%w: %s has no TUI to hand over to", ErrNoHandOver, a.Harness)
	}
	return &attachPlan{kind: agentfsm.PlanHandOver, spec: plan.Command}, nil
}

// attachRefused is the error an attach the machine refused, or whose caller
// gave up, returns.
func (m *Manager) attachRefused(r *agent, a *state.Agent, err error) error {
	switch {
	case errors.Is(err, agentfsm.ErrAlreadyAttached):
		return fmt.Errorf("%w: agent %s is already attached", state.ErrConflict, a.ID)
	case errors.Is(err, agentfsm.ErrAttachPending):
		return &state.LeaseHeldError{Holder: r.status.Load().Holder, ExpiresAt: m.opts.Clock.Now().Add(m.opts.Config.Agents.AttachLease.D())}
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
	case errors.Is(err, fsmactor.ErrClosed), errors.Is(err, fsmactor.ErrDropped):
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
func (m *Manager) attachment(ctx context.Context, a *state.Agent, spec *harness.LaunchSpec, done *agentfsm.AttachDone) (*Attachment, error) {
	att := &Attachment{Agent: a}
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
	m.event(ctx, EventReattached, a.ID, a.Ticket, &api.ReattachedPayload{Holder: holder})
	return &Attachment{Agent: a}, nil
}

// Heartbeat renews holder's lease on the agent.
func (m *Manager) Heartbeat(ctx context.Context, id ident.AgentID, holder string) error {
	return m.handOver.renew(ctx, id, holder)
}

// StreamOpen marks an attached CLI's stream as open in this daemon until
// the returned func is called: the expiry sweep leaves such an agent
// alone, since its heartbeat (late after a suspend, say) is still coming.
func (m *Manager) StreamOpen(id ident.AgentID) func() { return m.slots.streamOpen(id) }

// HandBack ends holder's attach: the person quit the TUI, was detached, or
// hung up. why is recorded with it.
//
// The lease is let go of first, and must be holder's: a hand-back whose
// release fails resumes nothing, so state.db never says attached of an
// agent slop-bot runs again.
func (m *Manager) HandBack(ctx context.Context, id ident.AgentID, holder, why string) (HandBackOutcome, error) {
	return m.handBack(ctx, &handBackReq{id: id, holder: holder, why: why, release: func(ctx context.Context) error {
		return m.handOver.releaseHeld(ctx, id, holder)
	}})
}

// handBackReq is one hand-back. release, when set, lets go of the lease
// first, and decides whether the hand-back goes ahead: the expiry sweep's,
// which a heartbeat since wins.
type handBackReq struct {
	id      ident.AgentID
	holder  string
	why     string
	release func(context.Context) error
}

// handBack ends an attach, through the agent's machine: it rejoins a
// joined session still running, resumes the conversation with a note and
// the held messages, or finishes the agent if it called done from the TUI.
// Once a stop is under way it is refused with the lease still held, and
// the attach is handed back to the next daemon, by the CLI's reconnect or
// the lease's expiry.
func (m *Manager) handBack(ctx context.Context, req *handBackReq) (HandBackOutcome, error) {
	// Refused before anything lets go of the lease, which the next daemon's
	// hand-back needs.
	if m.slots.draining() {
		return "", errStoppingStart
	}
	r, ok := m.agentOf(req.id)
	if !ok {
		// Nothing runs it here: the lease, if it is still the holder's, is
		// all there is to let go of.
		if req.release != nil {
			return Ended, req.release(ctx)
		}
		return Ended, m.handOver.releaseHeld(ctx, req.id, req.holder)
	}
	// Caught up with the conversation first, while nothing has changed: the
	// wait is on work the pump has under way, and must not leave the lease
	// let go of for a hand-back that hasn't happened.
	r.caughtUp()
	// Only an attached agent's is let go of here: one ending or ended is
	// the machine's to answer (its end lets go of the lease itself), and
	// one whose hand-over is still under way refuses the hand-back, which
	// mustn't leave it attached with no lease to hand back by.
	released := false
	if st := r.status.Load(); req.release != nil && st.Attached && !st.Ending && !st.Ended {
		if err := req.release(ctx); err != nil {
			return "", err
		}
		released = true
	}
	s := r.session()
	gone := s != nil && (s.hasExited() || s.gone())
	// Durable: with the lease let go of, the machine must have the
	// hand-back even if its caller goes, or the agent stays attached with
	// no lease to hand back by. And waited for: its resume is a start,
	// bounded and cancelled by Stop as one is, which a caller (the lease
	// sweep, which Stop waits for) holds until it settles.
	callCtx := ctx
	if released {
		callCtx = context.WithoutCancel(ctx)
	}
	refining := r.refining(callCtx)
	out, err := fsmactor.CallAs[agentfsm.HandBackOutcome](callCtx, r.actor, func(id agentfsm.CallID) agentfsm.Event {
		return agentfsm.HandBack{When: r.now(), Call: id, Holder: req.holder, Why: req.why, SessionGone: gone, Refining: refining}
	}, fsmactor.Durable())
	r.settled(callCtx)
	if released {
		m.leaseInStep(ctx, r, req.holder, leaseLet, err)
	}
	return handedBack(r, req.id, out, err)
}

// handedBack is what a hand-back's Call came to, as the API says it.
func handedBack(r *agent, id ident.AgentID, out agentfsm.HandBackOutcome, err error) (HandBackOutcome, error) {
	switch {
	case errors.Is(err, agentfsm.ErrNotAttached):
		return "", fmt.Errorf("%w: %w", ErrNotAttached, err)
	case errors.Is(err, agentfsm.ErrStopping):
		return "", errStoppingStart
	case errors.Is(err, fsmactor.ErrClosed), errors.Is(err, fsmactor.ErrDropped):
		if !r.status.Load().Ended {
			return "", errStoppingStart // the attach stands, for the next daemon
		}
		return Ended, nil
	case err != nil:
		return "", fmt.Errorf("agents: handing back %s: %w", id, err)
	}
	return HandBackOutcome(out), nil
}

// leaseMove is what the caller did to the lease before its Call: took it
// (a join) or let it go (a hand-back).
type leaseMove int

const (
	leaseTaken leaseMove = iota + 1
	leaseLet
)

// leaseInStep keeps holder's lease on r in step with what r's machine had
// of the Call it went with, on every outcome. A Call the machine had
// (answered, or refused for a reason of its own) is the machine's: its
// transitions let the lease go or keep it. One it never had (withdrawn,
// or dropped as the actor closed) puts the lease back as the machine
// last knew it. One whose caller gave up as it ran is the machine's too,
// but a join it may have made for nobody is handed back now, not when the
// lease expires.
func (m *Manager) leaseInStep(ctx context.Context, r *agent, holder string, move leaseMove, err error) {
	ctx = context.WithoutCancel(ctx)
	abandoned := errors.Is(err, fsmactor.ErrAbandoned)
	// A caller's ctx done before its Call was even queued is a bare ctx
	// error: the machine never had that one either.
	never := !abandoned && (errors.Is(err, fsmactor.ErrWithdrawn) || errors.Is(err, fsmactor.ErrClosed) ||
		errors.Is(err, fsmactor.ErrDropped) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded))
	switch {
	case never && move == leaseTaken:
		m.handOver.release(ctx, r.id, holder)
	case (never || errors.Is(err, agentfsm.ErrStopping)) && move == leaseLet && !r.status.Load().Ended:
		if terr := m.handOver.take(ctx, r.id, holder); terr != nil {
			m.opts.Logger.Warn("agents: keeping an attach whose hand-back never ran", "agent", r.id, "err", terr)
		}
	case abandoned && move == leaseTaken:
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

// withEnv is spec with key set in its environment, replacing any value.
func withEnv(spec *harness.LaunchSpec, key, value string) *harness.LaunchSpec {
	out := *spec
	out.Args = slices.Clone(spec.Args)
	out.Env = slices.DeleteFunc(slices.Clone(spec.Env), func(kv string) bool { return strings.HasPrefix(kv, key+"=") })
	out.Env = append(out.Env, key+"="+value)
	return &out
}
