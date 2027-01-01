package agents

import (
	"context"
	"errors"
	"fmt"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/briefing"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// WorkflowEffect carries out one chart effect after ticketing has accepted a
// workflow change. Called from teamflow's durable journal, at least once.
func (m *Manager) WorkflowEffect(ctx context.Context, ticket ident.TicketID, ev tickets.WorkflowEvent, wf *tickets.Workflow, effect tickets.Effect, children []ident.TicketID) error {
	switch effect {
	case tickets.EffectStopLiveAgents:
		live, err := m.opts.State.Agents.LiveForTicket(ctx, ticket)
		if errors.Is(err, state.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		// An agent finishing its own ticket (its done declaration is what
		// moved the chart) ends itself; posting End into its turn would
		// race the finish it is already settling.
		if ev != nil {
			if who := ev.Caller(); who.Kind == tickets.ActorAgent && who.Agent == live.ID {
				return nil
			}
		}
		status := tickets.StatusDone
		if tk, gErr := m.opts.Tickets.Get(ctx, ticket); gErr == nil {
			status = tk.Status
		}
		m.endNow(ctx, live, agentfsm.End{Forced: true, Reason: endReason(status), Keep: status == tickets.StatusCancelled})
		return nil
	case tickets.EffectTellOwnerPRClosed:
		pr := prClosedID(ev)
		role := ownerRole(wf)
		msg := fmt.Sprintf("Pull request %s on ticket %s was closed without merging; the ticket is back in changes_requested.", pr, ticket)
		if wf != nil && wf.Ctx.Kind == tickets.WorkflowEpic {
			role = briefing.RoleLead
		}
		if role == "" {
			return m.queueUserNote(ctx, "", msg)
		}
		return m.notifyOwner(ctx, ownerNote{from: ident.UserPrincipal(), ticket: mustTicket(ctx, m, ticket), wf: wf, role: role, msg: msg, notice: true})
	case tickets.EffectTellUserMergedWithoutReview:
		pr := prMergedID(ev)
		msg := fmt.Sprintf("Pull request %s on ticket %s was merged before the ticket was approved; the ticket is in merging unapproved and needs you (or the lead with a reason) to close it.", pr, ticket)
		return m.queueUserNote(ctx, "", msg)
	default:
		return nil
	}
}

func mustTicket(ctx context.Context, m *Manager, id ident.TicketID) *tickets.Ticket {
	t, err := m.opts.Tickets.Get(ctx, id)
	if err != nil {
		return &tickets.Ticket{ID: id}
	}
	return t
}

// WorkflowMessageRole tells the engine which role a row message is for.
func (m *Manager) WorkflowMessageRole(wf *tickets.Workflow, msg tickets.WorkflowMessage) string {
	if wf == nil || msg.Kind == "outbox" {
		return ""
	}
	return handoverRole(wf, msg)
}

// DeliverWorkflowMessage delivers a hand-over or outbox message saved on a
// workflow row. It is called from teamflow's journal and on restart from
// the rows themselves; the same message id is delivered once.
func (m *Manager) DeliverWorkflowMessage(ctx context.Context, wf *tickets.Workflow, msg tickets.WorkflowMessage) error {
	if wf == nil {
		return nil
	}
	if msg.Kind == "outbox" {
		return m.queueUserNote(ctx, "", msg.Body)
	}
	role := handoverRole(wf, msg)
	if role == "" {
		return nil
	}
	notice := isForgeMessage(msg)
	if wf.Ctx.Kind == tickets.WorkflowTask && role == briefing.RoleLead {
		return m.deliverLeadHandover(ctx, wf, role, msg.Body, notice)
	}
	live, err := m.opts.State.Agents.LiveForTicket(ctx, wf.Ticket)
	if errors.Is(err, state.ErrNotFound) {
		live = nil
	} else if err != nil {
		return err
	}
	if live != nil {
		return m.deliverLiveHandover(ctx, wf, live, role, msg.Body, notice)
	}
	return m.deliverOwnerHandover(ctx, wf, role, msg.Body, notice)
}

func isForgeMessage(msg tickets.WorkflowMessage) bool {
	switch msg.Event {
	case tickets.WorkflowEventPRMerged, tickets.WorkflowEventPRClosed, tickets.WorkflowEventPRHeadMoved:
		return true
	default:
		return false
	}
}

func (m *Manager) deliverLeadHandover(ctx context.Context, wf *tickets.Workflow, role string, body string, notice bool) error {
	if err := m.stopTaskLive(ctx, wf.Ticket); err != nil {
		return err
	}
	owner := teamflow.Owner(wf, teamflow.RoleLead)
	if owner == "" {
		owner = m.ownerSessionOnly(ctx, wf, briefing.RoleLead)
	}
	if owner == "" {
		return nil
	}
	if notice {
		return m.notifySystem(ctx, owner, body)
	}
	return m.notifyAgent(ctx, owner, body)
}

func (m *Manager) deliverLiveHandover(ctx context.Context, wf *tickets.Workflow, live *state.Agent, role, body string, notice bool) error {
	target := teamflow.Owner(wf, role)
	if target == "" {
		target = m.ownerSessionOnly(ctx, wf, role)
	}
	if live.Pool == poolForRole(role) && (target == "" || live.ID == target) {
		return m.deliverToAgent(ctx, live.ID, body, notice)
	}
	if a, gErr := m.opts.State.Agents.Get(ctx, target); gErr == nil && a.EndedAt == nil {
		if err := m.notifyAgent(ctx, target, body); err != nil {
			return err
		}
		return m.stopTaskLive(ctx, wf.Ticket)
	}
	return m.handoffLive(ctx, live, role, body)
}

func (m *Manager) deliverOwnerHandover(ctx context.Context, wf *tickets.Workflow, role, body string, notice bool) error {
	target := teamflow.Owner(wf, role)
	if target == "" {
		target = m.ownerSessionOnly(ctx, wf, role)
	}
	if target != "" {
		if notice {
			return m.notifySystem(ctx, target, body)
		}
		return m.notifyAgent(ctx, target, body)
	}
	// A fresh role agent (usually the reviewer) has no owner yet: the
	// scheduler will start it and appoint it, and the event brings us back
	// here; keep the journal entry rather than dropping the message.
	m.Kick()
	return fmt.Errorf("workflow: no %s owner yet for ticket %s", role, wf.Ticket)
}

func (m *Manager) deliverToAgent(ctx context.Context, id ident.AgentID, body string, notice bool) error {
	return m.deliverLive(ctx, ident.UserPrincipal(), id, body, notice, false)
}

// deliverLive delivers a message to a live agent. A notice goes as slop-bot's
// own system notice; any other slop-bot-generated text goes as a
// non-answering tell. Only a person's own message or ticket comment
// (answers) goes through Tell so it answers the agent's open ask.
func (m *Manager) deliverLive(ctx context.Context, from ident.Principal, id ident.AgentID, msg string, notice, answers bool) error {
	if notice {
		return m.notifySystem(ctx, id, msg)
	}
	if answers {
		_, err := m.Tell(ctx, from, string(id), msg, false)
		return err
	}
	_, err := m.Notice(ctx, from, string(id), msg, false)
	return err
}

func (m *Manager) handoffLive(ctx context.Context, live *state.Agent, role, body string) error {
	r, ok := m.agentOf(live.ID)
	if !ok {
		return m.deliverLive(ctx, ident.UserPrincipal(), live.ID, body, false, false)
	}
	if err := m.enqueuePendingTell(ctx, ident.UserPrincipal(), live.ID, body); err != nil {
		return err
	}
	return m.handoffRole(ctx, r, live, role)
}

// stopTaskLive stops any live agent on the ticket keeping its worktrees.
func (m *Manager) stopTaskLive(ctx context.Context, id ident.TicketID) error {
	live, err := m.opts.State.Agents.LiveForTicket(ctx, id)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if r, ok := m.agentOf(live.ID); ok {
		m.stopKeeping(ctx, r, "the workflow handed the ticket on")
	}
	return nil
}

// notifySystem tells a live agent of a workflow notice (a merge, say) as a
// system notice: it answers no open ask.
func (m *Manager) workflowAgent(ctx context.Context, id ident.AgentID) (*state.Agent, error) {
	a, err := m.opts.State.Agents.Get(ctx, id)
	if errors.Is(err, state.ErrNotFound) {
		return nil, fmt.Errorf("%w: agent %s is not on this host", state.ErrNotFound, id)
	}
	return a, err
}

func (m *Manager) notifySystem(ctx context.Context, id ident.AgentID, msg string) error {
	a, err := m.workflowAgent(ctx, id)
	if err != nil {
		return err
	}
	if a.EndedAt != nil {
		return m.reviveAgentSystem(ctx, a, msg)
	}
	queued, err := m.enqueuePendingNoticeOnce(ctx, a, a.ID, msg)
	if err != nil {
		return err
	}
	if !queued {
		return nil
	}
	m.notifyMessage(ctx, a.ID, a.Ticket, "slop-bot", false)
	return nil
}

// notifyAgent tells a live agent, or wakes it from its last conversation.
func (m *Manager) notifyAgent(ctx context.Context, id ident.AgentID, msg string) error {
	a, err := m.workflowAgent(ctx, id)
	if err != nil {
		return err
	}
	if a.EndedAt == nil {
		return m.deliverLive(ctx, ident.UserPrincipal(), id, msg, false, false)
	}
	// Queue the message before arming the revival, so a scheduler pass that
	// sees the armed move cannot start the successor without it.
	if err := m.enqueuePendingTell(ctx, ident.UserPrincipal(), a.ID, msg); err != nil {
		return err
	}
	dest := state.MoveTarget{Harness: a.Harness, Model: a.Model, Effort: a.Effort}
	if err := m.opts.State.Agents.ArmRevival(ctx, a.ID, dest); err != nil {
		return err
	}
	m.Kick()
	return nil
}

// handoverRole is the role a hand-over message on stage leads to.
func handoverRole(wf *tickets.Workflow, msg tickets.WorkflowMessage) string {
	epic := wf.Ctx.Kind == tickets.WorkflowEpic
	switch msg.Stage {
	case tickets.StageLeadIntake, tickets.StageLeadWorking:
		return briefing.RoleLead
	case tickets.StageDevReady, tickets.StageDevWorking:
		return briefing.RoleDev
	case tickets.StageChangesRequested:
		if epic {
			return briefing.RoleLead
		}
		return briefing.RoleDev
	case tickets.StageInReview, tickets.StageReviewing:
		if epic {
			return briefing.RoleLead
		}
		return briefing.RoleReview
	case tickets.StageApproved, tickets.StageMerging:
		return briefing.RoleLead
	default:
		return ""
	}
}

func prClosedID(ev tickets.WorkflowEvent) string {
	switch e := ev.(type) {
	case tickets.WorkflowPRClosed:
		return e.PR
	default:
		return ""
	}
}

func prMergedID(ev tickets.WorkflowEvent) string {
	switch e := ev.(type) {
	case tickets.WorkflowPRMerged:
		return e.PR
	default:
		return ""
	}
}

func ownerRole(wf *tickets.Workflow) string {
	if wf == nil {
		return ""
	}
	if wf.Ctx.Kind == tickets.WorkflowEpic {
		return briefing.RoleLead
	}
	return briefing.RoleDev
}

func (m *Manager) ownerSessionOnly(ctx context.Context, wf *tickets.Workflow, role string) ident.AgentID {
	id, err := m.ownerSession(ctx, wf, role)
	if err != nil {
		return ""
	}
	return id
}

func (m *Manager) ownerSession(ctx context.Context, wf *tickets.Workflow, role string) (ident.AgentID, error) {
	if wf == nil {
		return "", nil
	}
	if m.opts.State != nil && m.opts.State.WorkflowSessions != nil {
		id, err := m.opts.State.WorkflowSessions.LatestForRole(ctx, wf.Ticket, role)
		if err != nil || id != "" {
			return id, err
		}
	}
	return teamflow.Owner(wf, role), nil
}

type ownerNote struct {
	from    ident.Principal
	ticket  *tickets.Ticket
	wf      *tickets.Workflow
	role    string
	msg     string
	notice  bool
	answers bool
}

// notifyOwner delivers msg to the owner agent (live: tell; ended: revived
// through a hand-over), never to a reviewer working the same ticket.
func (m *Manager) notifyOwner(ctx context.Context, n ownerNote) error {
	id, err := m.ownerSession(ctx, n.wf, n.role)
	if err != nil {
		return err
	}
	if id != "" {
		a, gErr := m.opts.State.Agents.Get(ctx, id)
		if gErr == nil && a.EndedAt == nil {
			return m.deliverLive(ctx, n.from, id, n.msg, n.notice, n.answers)
		}
	}
	return m.reviveOwner(ctx, n)
}

func (m *Manager) reviveAgentSystem(ctx context.Context, a *state.Agent, msg string) error {
	// Queue the notice before arming the revival: a scheduler pass between
	// the two would otherwise start the successor without it.
	if _, err := m.enqueuePendingNoticeOnce(ctx, a, a.ID, msg); err != nil {
		return err
	}
	if a.EndedAt != nil {
		dest := state.MoveTarget{Harness: a.Harness, Model: a.Model, Effort: a.Effort}
		if err := m.opts.State.Agents.ArmRevival(ctx, a.ID, dest); err != nil {
			return err
		}
	}
	m.Kick()
	return nil
}

// enqueuePendingNoticeOnce queues a ticket-following system notice for to
// unless the same notice is still queued for any agent on a's ticket. A
// hand-over moves the queued notice to the successor, so a repeat addressed
// to the old agent must check the whole ticket or it would queue a
// duplicate. A notice already delivered is history: the same words again
// are news.
func (m *Manager) enqueuePendingNoticeOnce(ctx context.Context, a *state.Agent, to ident.AgentID, msg string) (bool, error) {
	agents, err := m.opts.State.Agents.ForTicket(ctx, a.Ticket)
	if err != nil {
		return false, err
	}
	also := make([]state.Party, 0, len(agents))
	for _, other := range agents {
		if other.ID != a.ID {
			also = append(also, state.AgentParty(other.ID))
		}
	}
	return m.opts.State.Messages.EnqueueOnceQueued(ctx, &state.NewMessage{
		From: state.UserParty, To: state.AgentParty(to), Kind: state.KindSystem, Body: msg, FollowsTicket: true,
	}, also...)
}

// reviveOwner wakes or respawns the ticket's owner when it has ended,
// taking the ticket back from any other live role (a reviewer) with a
// hand-over so the scheduler starts the owner's successor. The chart row is
// never rewritten here: only the ticketing transition moves it.
func (m *Manager) reviveOwner(ctx context.Context, n ownerNote) error {
	live, lErr := m.opts.State.Agents.LiveForTicket(ctx, n.ticket.ID)
	if lErr == nil && live != nil {
		return m.reviveOverLive(ctx, live, n)
	}
	return m.reviveEnded(ctx, n)
}

func (m *Manager) notifyLiveOrHandoff(ctx context.Context, live *state.Agent, n ownerNote) error {
	return m.deliverLive(ctx, n.from, live.ID, n.msg, n.notice, n.answers)
}

func (m *Manager) reviveOverLive(ctx context.Context, live *state.Agent, n ownerNote) error {
	if live.Pool == poolForRole(n.role) {
		return m.notifyLiveOrHandoff(ctx, live, n)
	}
	r, ok := m.agentOf(live.ID)
	if !ok {
		return m.notifyLiveOrHandoff(ctx, live, n)
	}
	if n.notice {
		if _, err := m.enqueuePendingNoticeOnce(ctx, live, live.ID, n.msg); err != nil {
			return err
		}
	} else if err := m.enqueuePendingTell(ctx, n.from, live.ID, n.msg); err != nil {
		return err
	}
	return m.handoffRole(ctx, r, live, n.role)
}

// reviveEnded queues n for the ticket's last agent, which has ended, and has
// the scheduler start its successor.
func (m *Manager) reviveEnded(ctx context.Context, n ownerNote) error {
	defer m.Kick()
	latest, err := m.opts.State.Agents.LatestForTicket(ctx, n.ticket.ID)
	if err != nil || latest == nil {
		return nil
	}
	// Queue the owner's message before arming the revival, so a
	// scheduler pass cannot start the successor without it.
	if n.notice {
		if _, err := m.enqueuePendingNoticeOnce(ctx, latest, latest.ID, n.msg); err != nil {
			return err
		}
	} else if err := m.enqueuePendingTell(ctx, n.from, latest.ID, n.msg); err != nil {
		return err
	}
	if latest, err = m.followSuccessors(ctx, latest); err != nil {
		return err
	}
	if latest.EndedAt == nil {
		m.notifyMessage(ctx, latest.ID, latest.Ticket, state.PartyOf(n.from), false)
		return nil
	}
	dest := state.MoveTarget{Harness: latest.Harness, Model: latest.Model, Effort: latest.Effort}
	return m.opts.State.Agents.ArmRevival(ctx, latest.ID, dest)
}

// followSuccessors moves what was just queued for a on to its ticket's last
// agent, and returns that one. A successor takes over its predecessor's
// messages once, after it is recorded: one recorded since a was read may
// have done so before the message was queued. One recorded after this looks
// has its take-over still to come.
func (m *Manager) followSuccessors(ctx context.Context, a *state.Agent) (*state.Agent, error) {
	for {
		latest, err := m.opts.State.Agents.LatestForTicket(ctx, a.Ticket)
		if err != nil {
			return nil, err
		}
		if latest.ID == a.ID {
			return latest, nil
		}
		if _, err := m.opts.State.Messages.Readdress(ctx, a.ID, latest.ID); err != nil {
			return nil, err
		}
		a = latest
	}
}

func poolForRole(role string) state.Pool {
	switch role {
	case briefing.RoleLead:
		return state.PoolLead
	case briefing.RoleReview:
		return state.PoolReview
	default:
		return state.PoolDev
	}
}

// enqueuePendingTell queues a tell for an ended or stopping agent without
// waking it; a successor's hand-over re-addresses it to the new agent.
func (m *Manager) enqueuePendingTell(ctx context.Context, from ident.Principal, to ident.AgentID, msg string) error {
	_, err := m.opts.State.Messages.Enqueue(ctx, &state.NewMessage{
		From: state.PartyOf(from), To: state.AgentParty(to), Kind: state.KindTell, Body: msg,
	})
	return err
}
