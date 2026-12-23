package agents

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/briefing"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// workflowFor returns the ticket's workflow row when the team workflow is
// enabled, creating the default lead-intake row for a ticket that predates
// the workflow or was filed without one. It returns nil when the workflow is
// off, so an ordinary installation keeps the single-agent briefing.
func (m *Manager) workflowFor(ctx context.Context, t *tickets.Ticket) (*state.Workflow, string, error) {
	if !m.cfg().Workflow.Enabled {
		return nil, "", nil
	}
	wf, err := m.opts.State.Workflow.Find(ctx, t.ID)
	if err != nil {
		return nil, "", err
	}
	if wf == nil {
		wf, err = m.opts.State.Workflow.Ensure(ctx, &state.Workflow{
			TicketID: t.ID, Kind: "epic", Role: briefing.RoleLead, Stage: "lead_intake",
		})
		if err != nil {
			return nil, "", err
		}
	}
	return wf, wf.Role, nil
}

func (m *Manager) roleInstructions(role string) string {
	w := m.cfg().Workflow
	switch role {
	case briefing.RoleLead:
		return w.LeadInstructions
	case briefing.RoleDev:
		return w.DevInstructions
	case briefing.RoleReview:
		return w.ReviewInstructions
	default:
		return ""
	}
}

func roleKickoff(role string, t *tickets.Ticket, pr string) string {
	switch role {
	case briefing.RoleLead:
		return fmt.Sprintf("You are the lead for epic ticket %s: %q.\n\nRead the request, break it into dev tickets (see your briefing), and submit the epic for human review with `slop-bot review submit \"...\"` when it is ready. Once a person approves it, close the epic done with `slop-bot done \"...\"`.", t.ID, t.Title)
	case briefing.RoleReview:
		msg := fmt.Sprintf("Review ticket %s: %q.\n\n", t.ID, t.Title)
		if pr != "" {
			msg += "Pull request: " + pr + "\n\n"
		}
		return msg + "Review the change, run relevant checks and leave feedback (see your briefing)."
	case briefing.RoleDev:
		return fmt.Sprintf("You are the dev for ticket %s: %q.\n\n", t.ID, t.Title) + kickoff(t)
	default:
		return kickoff(t)
	}
}

// workflowRoleWorking reports whether wf's role has actually started its
// working stage. Starting a role is what lets its ticket move out of
// preparing into in_progress; a ticket still waiting in preparing has not
// started work yet.
func workflowRoleWorking(wf *state.Workflow) bool {
	if wf == nil {
		return false
	}
	trig, ok := workflowRoleStarts[wf.Role]
	return ok && wf.Stage == trig.to
}

// roleDefaults are the configured agent spec defaults for t's current
// workflow role; fields left blank fall through to the ticket's own spec and
// the harness config.
func (m *Manager) roleDefaults(ctx context.Context, id ident.TicketID) tickets.AgentSpec {
	if !m.cfg().Workflow.Enabled {
		return tickets.AgentSpec{}
	}
	wf, err := m.opts.State.Workflow.Find(ctx, id)
	if err != nil || wf == nil {
		return tickets.AgentSpec{}
	}
	return roleSpecFor(m.cfg().Workflow, wf.Role)
}

func roleSpecFor(w config.Workflow, role string) tickets.AgentSpec {
	var r config.RoleSpec
	switch role {
	case briefing.RoleLead:
		r = w.Roles.Lead
	case briefing.RoleDev:
		r = w.Roles.Dev
	case briefing.RoleReview:
		r = w.Roles.Review
	default:
		return tickets.AgentSpec{}
	}
	return tickets.AgentSpec{Harness: r.Harness, Model: r.Model, Effort: r.Effort}
}

func withRoleDefaults(asked, defaults tickets.AgentSpec) tickets.AgentSpec {
	if asked.Harness == "" {
		asked.Harness = defaults.Harness
	}
	if asked.Model == "" {
		asked.Model = defaults.Model
	}
	if asked.Effort == "" {
		asked.Effort = defaults.Effort
	}
	return asked
}

// recordTicketEvent mirrors a ticketing feed event into the daemon's event
// log so the Activity view can list ticket changes alongside agent activity.
func (m *Manager) recordTicketEvent(ctx context.Context, ev tickets.TicketEvent) {
	typ, ok := ticketEventType(ev.Kind)
	if !ok {
		return
	}
	by := api.Principal{Kind: "user"}
	var agent ident.AgentID
	if !ev.By.IsUser() {
		by = api.Principal{Kind: "agent", Agent: string(ev.By.Agent), Ticket: string(ev.By.Ticket)}
		agent = ev.By.Agent
	}
	payload, err := json.Marshal(api.TicketFeedPayload{Kind: string(ev.Kind), By: by})
	if err != nil {
		return
	}
	if _, err := m.opts.State.Events.Append(ctx, &state.NewEvent{
		Type: state.EventType(typ), Agent: agent, Ticket: ev.Ticket, Payload: payload,
	}); err != nil && ctx.Err() == nil {
		m.opts.Logger.Warn("agents: recording ticket activity", "ticket", ev.Ticket, "kind", ev.Kind, "err", err)
	}
}

func ticketEventType(kind tickets.EventKind) (api.EventType, bool) {
	switch kind {
	case tickets.EventCreated:
		return api.EventTicketCreated, true
	case tickets.EventUpdated:
		return api.EventTicketUpdated, true
	case tickets.EventAssigned:
		return api.EventTicketAssigned, true
	case tickets.EventCommented:
		return api.EventTicketCommented, true
	case tickets.EventBlockersChanged:
		return api.EventTicketBlockersChanged, true
	case tickets.EventUnblocked:
		return api.EventTicketUnblocked, true
	default:
		return "", false
	}
}
