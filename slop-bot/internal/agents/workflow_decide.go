package agents

import (
	"context"
	"errors"
	"fmt"

	"github.com/lowaa/slop-factory/slop-bot/internal/briefing"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// ErrNotInReview is a human review decision on a ticket that isn't waiting
// for one.
var ErrNotInReview = errors.New("agents: the ticket isn't waiting for a human review decision")

// Decide is a person's review decision on an epic or task in review:
// action is "approve" or "request-changes", with an optional comment.
func (m *Manager) Decide(ctx context.Context, p ident.Principal, id ident.TicketID, action, comment string) error {
	if !p.IsUser() {
		return ErrUserOnly
	}
	if !m.cfg().Workflow.Enabled {
		return ErrWorkflowOff
	}
	t, err := m.opts.Tickets.Get(ctx, id)
	if err != nil {
		return err
	}
	wf, err := m.opts.State.Workflow.Get(ctx, id)
	if errors.Is(err, state.ErrNotFound) {
		return fmt.Errorf("%w: ticket %s", ErrNoWorkflow, id)
	}
	if err != nil {
		return err
	}
	switch action {
	case "approve", "request-changes":
	default:
		return fmt.Errorf("%w: %q", ErrUnknownAction, action)
	}
	if wf.Stage != "in_review" && wf.Stage != "reviewing" {
		return fmt.Errorf("%w: ticket %s is at stage %q", ErrNotInReview, id, wf.Stage)
	}
	if wf.Kind == "epic" {
		return m.decideEpic(ctx, p, t, wf, action, comment)
	}
	return m.decideTask(ctx, p, t, wf, action, comment)
}

func (m *Manager) decideEpic(ctx context.Context, p ident.Principal, t *tickets.Ticket, wf *state.Workflow, action, comment string) error {
	var msg string
	if action == "approve" {
		wf.Stage, wf.Role = "approved", briefing.RoleLead
		msg = fmt.Sprintf("The user approved epic %s (%s).%s\n\nClose the epic done with `%s done \"...\"` once it is finished.", t.ID, t.Title, noteSuffix(comment), m.opts.CLI)
	} else {
		wf.Stage, wf.Role = "changes_requested", briefing.RoleLead
		msg = fmt.Sprintf("The user requested changes on epic %s (%s).%s\n\nAct on the feedback and resubmit the epic for human review with `%s review submit \"...\"`.", t.ID, t.Title, noteSuffix(comment), m.opts.CLI)
	}
	if err := m.opts.State.Workflow.Upsert(ctx, wf); err != nil {
		return err
	}
	m.recordDecisionComment(ctx, p, t.ID, comment)
	return m.notifyOwner(ctx, p, t, wf, briefing.RoleLead, msg)
}

func (m *Manager) decideTask(ctx context.Context, p ident.Principal, t *tickets.Ticket, wf *state.Workflow, action, comment string) error {
	if action == "approve" {
		return m.approveTask(ctx, p, t, wf, comment)
	}
	return m.requestTaskChanges(ctx, p, t, wf, comment)
}

func (m *Manager) approveTask(ctx context.Context, p ident.Principal, t *tickets.Ticket, wf *state.Workflow, comment string) error {
	if live, err := m.opts.State.Agents.LiveForTicket(ctx, t.ID); err == nil && live != nil && wf.ReviewAgent == "" {
		if live.Pool == state.PoolReview {
			wf.ReviewAgent = live.ID
		}
	}
	wf.Stage, wf.Role = "approved", ""
	if err := m.opts.State.Workflow.Upsert(ctx, wf); err != nil {
		return err
	}
	m.recordDecisionComment(ctx, p, t.ID, comment)
	if live, err := m.opts.State.Agents.LiveForTicket(ctx, t.ID); err == nil && live != nil {
		if r, ok := m.agentOf(live.ID); ok {
			m.stopKeeping(ctx, r, "human approved the ticket")
		}
	}
	m.wakeLeadForMerge(ctx, wf, t)
	return nil
}

func (m *Manager) requestTaskChanges(ctx context.Context, p ident.Principal, t *tickets.Ticket, wf *state.Workflow, comment string) error {
	wf.Stage, wf.Role = "changes_requested", briefing.RoleDev
	if wf.ResumeAgent == "" {
		wf.ResumeAgent = wf.DevAgent
	}
	if err := m.opts.State.Workflow.Upsert(ctx, wf); err != nil {
		return err
	}
	m.recordDecisionComment(ctx, p, t.ID, comment)
	msg := fmt.Sprintf("The user requested changes on ticket %s (%s).%s\n\nAddress the feedback and resubmit with `%s review submit \"...\"`.", t.ID, t.Title, noteSuffix(comment), m.opts.CLI)
	live, _ := m.opts.State.Agents.LiveForTicket(ctx, t.ID)
	if live != nil && (live.Pool == state.PoolDev || live.Pool == state.PoolLead) {
		_, err := m.Tell(ctx, p, string(live.ID), msg, false)
		return err
	}
	if live != nil {
		return m.handoffLiveToDev(ctx, p, live, msg)
	}
	return m.reviveOwner(ctx, p, t, wf, briefing.RoleDev, msg)
}

func (m *Manager) handoffLiveToDev(ctx context.Context, p ident.Principal, live *state.Agent, msg string) error {
	r, ok := m.agentOf(live.ID)
	if !ok {
		_, err := m.Tell(ctx, p, string(live.ID), msg, false)
		return err
	}
	if err := m.enqueuePendingTell(ctx, p, live.ID, msg); err != nil {
		return err
	}
	return m.handoffRole(ctx, r, live, briefing.RoleDev)
}

// recordDecisionComment runs after the workflow transition is committed so a
// failed Upsert can't leave a decision comment on a stage that never moved. It
// is best-effort: the decision is already applied, so a comment write failure
// must not skip the owner notification/handoff/merge wake that follows.
func (m *Manager) recordDecisionComment(ctx context.Context, p ident.Principal, id ident.TicketID, comment string) {
	if comment == "" {
		return
	}
	if _, err := m.opts.Tickets.Comment(ctx, p, id, comment); err != nil {
		m.opts.Logger.Warn("agents: recording human decision comment", "ticket", id, "err", err)
	}
}

func noteSuffix(comment string) string {
	if comment == "" {
		return ""
	}
	return "\n\nComment:\n" + comment
}

// notifyTicketOwner routes a user message to the ticket's workflow owner
// (epic lead, task dev) or, outside the workflow, its live agent.
func (m *Manager) notifyTicketOwner(ctx context.Context, from ident.Principal, id ident.TicketID, msg string) error {
	if m.cfg().Workflow.Enabled {
		t, err := m.opts.Tickets.Get(ctx, id)
		if err == nil {
			wf, wErr := m.opts.State.Workflow.Find(ctx, id)
			if wErr == nil && wf != nil {
				return m.notifyOwner(ctx, from, t, wf, ownerRole(wf), msg)
			}
		}
	}
	a, err := m.opts.State.Agents.LiveForTicket(ctx, id)
	if err != nil || a == nil {
		return nil
	}
	_, err = m.Tell(ctx, from, string(a.ID), msg, false)
	return err
}

func ownerRole(wf *state.Workflow) string {
	if wf.Kind == "epic" {
		return briefing.RoleLead
	}
	return briefing.RoleDev
}

func (m *Manager) ownerSession(ctx context.Context, wf *state.Workflow, role string) (ident.AgentID, error) {
	if id, err := m.opts.State.WorkflowSessions.LatestForRole(ctx, wf.TicketID, role); err != nil || id != "" {
		return id, err
	}
	if role == briefing.RoleDev {
		if wf.ResumeAgent != "" {
			return wf.ResumeAgent, nil
		}
		return wf.DevAgent, nil
	}
	return "", nil
}

// notifyOwner delivers msg to the owner agent (live: tell; ended: revived
// through a hand-over), never to a reviewer working the same ticket.
func (m *Manager) notifyOwner(ctx context.Context, from ident.Principal, t *tickets.Ticket, wf *state.Workflow, role, msg string) error {
	id, err := m.ownerSession(ctx, wf, role)
	if err != nil {
		return err
	}
	if id != "" {
		a, gErr := m.opts.State.Agents.Get(ctx, id)
		if gErr == nil && a.EndedAt == nil {
			_, tErr := m.Tell(ctx, from, string(id), msg, false)
			return tErr
		}
	}
	return m.reviveOwner(ctx, from, t, wf, role, msg)
}

// reviveOwner wakes or respawns the ticket's owner when it has ended,
// taking the ticket back from any other live role (a reviewer) with a
// hand-over so the scheduler starts the owner's successor.
func (m *Manager) reviveOwner(ctx context.Context, from ident.Principal, t *tickets.Ticket, wf *state.Workflow, role, msg string) error {
	if !m.cfg().Workflow.Enabled {
		return nil
	}
	if err := m.markOwnerRevived(ctx, wf, role); err != nil {
		return err
	}
	live, lErr := m.opts.State.Agents.LiveForTicket(ctx, t.ID)
	if lErr == nil && live != nil {
		return m.reviveOverLive(ctx, from, live, role, msg)
	}
	return m.reviveEnded(ctx, from, t, msg)
}

func (m *Manager) markOwnerRevived(ctx context.Context, wf *state.Workflow, role string) error {
	if wf == nil {
		return nil
	}
	changed := wf.Role != role
	wf.Role = role
	if wf.Stage == "done" {
		if role == briefing.RoleLead {
			wf.Stage = "lead_working"
		} else {
			wf.Stage = "dev_working"
		}
		changed = true
	}
	if !changed {
		return nil
	}
	return m.opts.State.Workflow.Upsert(ctx, wf)
}

func (m *Manager) reviveOverLive(ctx context.Context, from ident.Principal, live *state.Agent, role, msg string) error {
	if live.Pool == poolForRole(role) {
		_, err := m.Tell(ctx, from, string(live.ID), msg, false)
		return err
	}
	r, ok := m.agentOf(live.ID)
	if !ok {
		_, err := m.Tell(ctx, from, string(live.ID), msg, false)
		return err
	}
	if err := m.enqueuePendingTell(ctx, from, live.ID, msg); err != nil {
		return err
	}
	return m.handoffRole(ctx, r, live, role)
}

func (m *Manager) reviveEnded(ctx context.Context, from ident.Principal, t *tickets.Ticket, msg string) error {
	latest, err := m.opts.State.Agents.LatestForTicket(ctx, t.ID)
	if err == nil && latest != nil {
		if latest.EndedAt != nil {
			dest := state.MoveTarget{Harness: latest.Harness, Model: latest.Model, Effort: latest.Effort}
			if aErr := m.opts.State.Agents.ArmRevival(ctx, latest.ID, dest); aErr != nil {
				return aErr
			}
		}
		if err := m.enqueuePendingTell(ctx, from, latest.ID, msg); err != nil {
			return err
		}
	}
	// A finished ticket comes back to life so its owner can act on the
	// comment or decision.
	if t.Status.Terminal() {
		st := tickets.StatusOpen
		seen := t.Status
		if _, uErr := m.opts.Tickets.Update(ctx, ident.UserPrincipal(), t.ID, &tickets.TicketChange{Status: &st, IfStatus: &seen}); uErr != nil {
			return uErr
		}
	}
	m.Kick()
	return nil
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

// markWorkflowDone closes the workflow row when its ticket is finished.
func (m *Manager) markWorkflowDone(ctx context.Context, id ident.TicketID) {
	if !m.cfg().Workflow.Enabled {
		return
	}
	wf, err := m.opts.State.Workflow.Find(ctx, id)
	if err != nil || wf == nil {
		return
	}
	if wf.Stage == "done" && wf.Role == "" {
		return
	}
	wf.Stage, wf.Role = "done", ""
	_ = m.opts.State.Workflow.Upsert(ctx, wf)
}
