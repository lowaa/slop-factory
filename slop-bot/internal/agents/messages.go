package agents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/lowaa/go-statechart/chartactor"
	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Loop-guard limits: they stop two agents ping-ponging, or one flooding.
const (
	pairWindow = 10 * time.Minute
	pairLimit  = 20
	sendWindow = time.Minute
	sendLimit  = 30
)

// Errors the tell path returns.
var (
	ErrUnknownTarget   = errors.New("agents: no such agent, ticket with a live agent, or user")
	ErrLoopGuard       = errors.New("agents: too many messages")
	ErrUserOnly        = errors.New("agents: only the user may do this")
	ErrNotYourTicket   = errors.New("agents: an agent may do this only for its own ticket")
	ErrHasAutoMerge    = errors.New("agents: this ticket has AutoMerge: merge it yourself, as your briefing says")
	ErrNoLiveAgent     = errors.New("agents: the ticket has no live agent")
	ErrNotInDiscussion = errors.New("agents: the ticket isn't in discussion")
)

const nudgeText = "You ended your turn without saying why. If the ticket needs you, carry on. " +
	"Otherwise say which: `ask` the user, `discuss` a risky decision, `ready-to-merge`, or `done`."

// Tell is `slop-bot tell`. to is "user", an agent id, or a ticket id (its
// live agent). Who sends it comes from the caller, never an argument. The
// user telling an agent with open questions answers them.
func (m *Manager) Tell(ctx context.Context, from ident.Principal, to, text string, interrupt bool) (*state.Message, error) {
	return m.tell(ctx, &tellReq{from: from, to: to, text: text, interrupt: interrupt, answers: true})
}

// Notice delivers slop-bot's own message (a hand-over, approval, review,
// stall, sweep or other generated note) to an agent. It reaches the agent
// but never answers or closes its open asks to the user: only a genuine
// user Tell or ticket comment does.
func (m *Manager) Notice(ctx context.Context, from ident.Principal, to, text string, interrupt bool) (*state.Message, error) {
	return m.tell(ctx, &tellReq{from: from, to: to, text: text, interrupt: interrupt, answers: false})
}

// SweepNotice delivers a periodic lead sweep notice to an agent as slop-bot's
// own system notice (UserParty), coalescing it with any sweep notice still
// queued for that agent so the lead keeps one sweep at its original queue
// position. It never answers the lead's open asks.
func (m *Manager) SweepNotice(ctx context.Context, to, text string) (*state.Message, error) {
	a, err := m.resolveAgent(ctx, to)
	if err != nil {
		return nil, err
	}
	msg, err := m.opts.State.Messages.EnqueueLeadSweep(ctx, &state.NewMessage{
		From: state.UserParty, To: state.AgentParty(a.ID), Kind: state.KindSystem, Body: text, FollowsTicket: true,
	})
	if err != nil {
		return nil, err
	}
	m.notifyMessage(ctx, a.ID, a.Ticket, state.UserParty, false)
	return msg, nil
}

// tellReq is one tell.
type tellReq struct {
	from      ident.Principal
	to, text  string
	interrupt bool
	// answers is whether a user's tell answers the agent's open asks. A
	// broadcast doesn't: "main is red" answers nobody's question.
	answers bool
}

func (m *Manager) tell(ctx context.Context, req *tellReq) (*state.Message, error) {
	from := req.from
	if req.to == "user" {
		if req.interrupt && !from.IsUser() {
			return nil, fmt.Errorf("%w: --interrupt", ErrUserOnly)
		}
		return m.tellTheUser(ctx, from, req.text)
	}
	a, err := m.resolveAgent(ctx, req.to)
	if err != nil {
		return nil, err
	}
	if req.interrupt && !from.IsUser() && !m.leadMayInterrupt(ctx, from, a) {
		return nil, fmt.Errorf("%w: --interrupt", ErrUserOnly)
	}
	msg, err := m.enqueueTell(ctx, req, a.ID)
	if err != nil {
		return nil, err
	}
	m.notifyMessage(ctx, a.ID, a.Ticket, msg.From, req.interrupt)
	return msg, nil
}

// leadMayInterrupt reports whether from is the live lead of the epic that
// owns target's ticket: a lead may interrupt its own children, so a wedged
// tool doesn't have to wait for a person. Everything else stays user-only.
func (m *Manager) leadMayInterrupt(ctx context.Context, from ident.Principal, target *state.Agent) bool {
	if from.Agent == "" || from.Ticket == "" || from.Ticket == target.Ticket {
		return false
	}
	src, ok := m.agentOf(from.Agent)
	if !ok || src.ticket != from.Ticket {
		return false
	}
	t, err := m.opts.Tickets.Get(ctx, target.Ticket)
	if err != nil || t.Parent != from.Ticket {
		return false
	}
	if m.flow == nil {
		return false
	}
	wf, err := m.flow.Of(ctx, from.Ticket)
	return err == nil && wf != nil && wf.Ctx.Kind == tickets.WorkflowEpic && teamflow.RoleFor(wf) == teamflow.RoleLead
}

// SendMessage sends user text without answering any question or authorising an action.
func (m *Manager) SendMessage(ctx context.Context, p ident.Principal, req *state.UserMessage) (int64, error) {
	return m.userMessage(ctx, p, req, 0)
}

// AnswerQuestion answers only the named ordinary question. A stale target
// or competing answer returns state.ErrConflict.
func (m *Manager) AnswerQuestion(ctx context.Context, p ident.Principal, req *state.UserMessage, askID int64) (int64, error) {
	if askID <= 0 {
		return 0, fmt.Errorf("%w: invalid question ID", state.ErrConflict)
	}
	return m.userMessage(ctx, p, req, askID)
}

func (m *Manager) userMessage(ctx context.Context, p ident.Principal, req *state.UserMessage, askID int64) (int64, error) {
	if !p.Valid() || !p.IsUser() {
		return 0, ErrUserOnly
	}
	if len(req.Files) > 0 {
		if id, err := m.opts.State.Messages.FileReceipt(ctx, req, askID); id != 0 || err != nil {
			return id, err
		}
		a, err := m.opts.State.Agents.Get(ctx, req.Agent)
		if err != nil {
			return 0, state.ErrConflict
		}
		h, ok := m.opts.Harnesses.Harness(a.Harness)
		if !ok {
			return 0, state.ErrConflict
		}
		target := m.opts.Files
		target.Caps = h.Capabilities().Files
		target.Ticket = string(a.Ticket)
		planned := *req
		planned.Files, err = target.Plan(ctx, req.Files)
		if err != nil {
			return 0, err
		}
		req = &planned
	}
	id, ticket, err := m.opts.State.Messages.QueueUserMessage(ctx, req, askID)
	if err == nil && ticket != "" {
		m.notifyMessage(ctx, req.Agent, ticket, state.UserParty, false)
	}
	return id, err
}

func (m *Manager) notifyMessage(ctx context.Context, id ident.AgentID, ticket ident.TicketID, sender state.Party, interrupt bool) {
	m.notify.event(ctx, EventQueued, id, ticket, &api.QueuedPayload{To: string(id), From: string(sender)})
	switch r, ok := m.runner(id); {
	case ok:
		// Its machine delivers it now, steers it into the running turn, or
		// leaves it for the turn's end (an interrupt's, or an attach's
		// hand-back). It is stored, so the tell stands if the caller goes.
		if _, err := r.actor.Call(ctx, func(agentfsm.CallID) agentfsm.Event {
			return agentfsm.Tell{When: r.now(), Interrupt: interrupt}
		}, chartactor.Durable()); err != nil && ctx.Err() == nil {
			m.opts.Logger.Debug("agents: telling an agent's machine of a message", "agent", id, "err", err)
		}
	default:
		// A parked agent is resumed to read it.
		m.wakeParked(id)
	}
}

// enqueueTell queues the tell for agent: as the answer to its open asks
// when the user sends it to an agent that has some, mid-turn or waiting
// (ask returns at once, so an answer can arrive before the turn ends). An
// agent's tell goes under the loop guard.
func (m *Manager) enqueueTell(ctx context.Context, req *tellReq, agent ident.AgentID) (*state.Message, error) {
	n := &state.NewMessage{From: state.PartyOf(req.from), To: state.AgentParty(agent), Kind: state.KindTell, Body: req.text}
	if !req.from.IsUser() {
		return m.enqueueGuarded(ctx, n)
	}
	if req.answers {
		asks, err := m.opts.State.Messages.OpenAsksFrom(ctx, agent)
		if err != nil {
			return nil, err
		}
		if len(asks) > 0 {
			n.Kind = state.KindAnswer
			msg, _, err := m.opts.State.Messages.Answer(ctx, n)
			return msg, err
		}
	}
	return m.opts.State.Messages.Enqueue(ctx, n)
}

// tellTheUser puts a message in the user's inbox. An agent's are rate
// limited like any of its messages: the user is the easiest party to
// flood.
func (m *Manager) tellTheUser(ctx context.Context, from ident.Principal, text string) (*state.Message, error) {
	n := &state.NewMessage{From: state.PartyOf(from), To: state.UserParty, Kind: state.KindTell, Body: text}
	var msg *state.Message
	var err error
	if from.IsUser() {
		msg, err = m.opts.State.Messages.Enqueue(ctx, n)
	} else {
		msg, err = m.enqueueGuarded(ctx, n)
	}
	if err == nil {
		m.notify.event(ctx, EventQueued, from.Agent, "", &api.QueuedPayload{To: string(state.UserParty)})
	}
	return msg, err
}

// TellAll is `slop-bot tell --all`: every live agent. A broadcast answers
// no one's question.
func (m *Manager) TellAll(ctx context.Context, from ident.Principal, text string) (int, error) {
	ids := slices.DeleteFunc(m.slots.liveIDs(), func(id ident.AgentID) bool { return !from.IsUser() && id == from.Agent })
	n := 0
	for _, id := range ids {
		if _, err := m.Notice(ctx, from, string(id), text, false); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// resolveAgent finds the live agent to names, by its id or its ticket's. A
// failed read is that failure, not an unknown target.
func (m *Manager) resolveAgent(ctx context.Context, to string) (*state.Agent, error) {
	a, err := m.opts.State.Agents.Get(ctx, ident.AgentID(to))
	switch {
	case err == nil && a.EndedAt == nil:
		return a, nil
	case err != nil && !errors.Is(err, state.ErrNotFound):
		return nil, err
	}
	a, err = m.opts.State.Agents.LiveForTicket(ctx, ident.TicketID(to))
	switch {
	case err == nil:
		return a, nil
	case !errors.Is(err, state.ErrNotFound):
		return nil, err
	}
	if err := m.Elsewhere(ctx, ident.TicketID(to)); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("%w: %q", ErrUnknownTarget, to)
}

// enqueueGuarded queues an agent's message n under the loop guard, which
// counts and queues in one write so concurrent sends can't each see room.
// Past the limits it is refused; the user hears of it once per window per
// pair, not on every refused retry.
func (m *Manager) enqueueGuarded(ctx context.Context, n *state.NewMessage) (*state.Message, error) {
	now := m.opts.Clock.Now()
	g := &state.Guard{SentSince: now.Add(-sendWindow), SentLimit: sendLimit}
	// The user answering isn't a ping-pong: only the send rate limits an
	// agent's messages to them.
	if n.To != state.UserParty {
		g.PairSince, g.PairLimit = now.Add(-pairWindow), pairLimit
	}
	msg, err := m.opts.State.Messages.EnqueueGuarded(ctx, n, g)
	var over *state.OverLimitError
	if !errors.As(err, &over) {
		return msg, err
	}
	from, to := n.From, n.To
	if m.slots.toldOfGuard(string(from)+">"+string(to), now, pairWindow) {
		m.notify.tellUser(ctx, ident.AgentID(from), fmt.Sprintf("the loop guard stopped %s messaging %s: %d messages between them in %s, %d sent in %s",
			from, to, over.Pair, pairWindow, over.Sent, sendWindow))
	}
	return nil, fmt.Errorf("%w: wait before messaging %s again", ErrLoopGuard, to)
}

// enqueueNotice queues a notice from slop-bot for agent id, to go with its
// next delivery.
func (m *Manager) enqueueNotice(ctx context.Context, id ident.AgentID, text string) bool {
	return m.queueNotice(ctx, id, text, m.deliver.notice)
}

// enqueueTicketNotice queues a notice about the ticket, which follows it to
// a successor on hand-over.
func (m *Manager) enqueueTicketNotice(ctx context.Context, id ident.AgentID, text string) bool {
	return m.queueNotice(ctx, id, text, m.deliver.ticketNotice)
}

func (m *Manager) queueNotice(ctx context.Context, id ident.AgentID, text string, send func(context.Context, ident.AgentID, string) error) bool {
	if err := send(ctx, id, text); err != nil {
		m.opts.Logger.Warn("agents: queueing a notice", "agent", id, "err", err)
		return false
	}
	return true
}

// emptyTurnAfter is how long a turn nothing was sent into gets to show
// anything before it is dropped (agentfsm.Policy.EmptyTurnAfter): longer
// than a model takes to start answering, short enough that a turn start
// with nothing behind it doesn't hold a slot for long.
const emptyTurnAfter = 2 * time.Minute

// heldRetry is how often messages held for a person in an agent's TUI
// session are tried again. Nothing says when they leave: tmux signals no
// detach, and one attached without slop-bot has no hand-back.
const heldRetry = 2 * time.Second

// storeWrite runs one store write on a context of its own, bounded on the
// injected clock. A driver's call has no context to give, so an unbounded
// write would hang the driver with it; and a compensating write mustn't
// share the deadline of the write it compensates for, which timing out
// would leave it none.
func (m *Manager) storeWrite(write func(context.Context) error) error {
	ctx, cancel := withTimeout(context.WithoutCancel(m.base), m.opts.Clock, storeWriteTimeout)
	defer cancel()
	return write(ctx)
}

// Pointer is what a TUI driver types in place of messages it can't put in
// front of the model (see deliverer.pointer).
func (m *Manager) Pointer(msgs []*harness.Message) string { return m.deliver.pointer(msgs) }
