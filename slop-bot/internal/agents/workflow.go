package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/briefing"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// workflowFor returns the ticket's workflow row and current role, or nil
// when the ticket is not in the workflow. A workflow row in ticketing is
// what puts a ticket in the workflow, so an explicit workflow ticket uses
// the chart even when the default is off. When the workflow is the default
// for new tickets and an older ticket has no row yet, the row starts as a
// lead-intake epic, as it did before the chart moved to ticketing.
func (m *Manager) workflowFor(ctx context.Context, rows *teamflow.Rows, t *tickets.Ticket) (*tickets.Workflow, string, error) {
	if m.flow == nil {
		return nil, "", nil
	}
	wf, err := m.flow.OfRows(ctx, rows, t.ID)
	if err != nil {
		return nil, "", err
	}
	if wf == nil && m.cfg().Workflow.Enabled {
		// A route can have filed the row since the pass read its snapshot.
		wf, err = m.flow.Of(ctx, t.ID)
		if err != nil {
			return nil, "", err
		}
		rows.Put(wf)
	}
	if wf == nil {
		if !m.cfg().Workflow.Enabled {
			return nil, "", nil
		}
		wf, err = m.flow.Ensure(ctx, &tickets.Workflow{
			Ticket: t.ID, Stage: tickets.StageLeadIntake,
			Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic},
		})
		if err != nil {
			return nil, "", err
		}
		rows.Put(wf)
	}
	return wf, teamflow.AgentRoleFor(wf), nil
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

// workflowRoleWorking reports whether wf's role is in its working stage.
func workflowRoleWorking(wf *tickets.Workflow) bool {
	if wf == nil {
		return false
	}
	switch wf.Stage {
	case tickets.StageLeadWorking, tickets.StageDevWorking, tickets.StageReviewing:
		return true
	default:
		return false
	}
}

// roleDefaults are the configured agent spec defaults for t's current
// workflow role; fields left blank fall through to the ticket's own spec and
// the harness config.
func (m *Manager) roleDefaults(ctx context.Context, rows *teamflow.Rows, id ident.TicketID) tickets.AgentSpec {
	if m.flow == nil {
		return tickets.AgentSpec{}
	}
	wf, err := m.flow.OfRows(ctx, rows, id)
	if err != nil || wf == nil {
		return tickets.AgentSpec{}
	}
	return m.roleDefaultsFor(teamflow.RoleFor(wf))
}

func (m *Manager) roleDefaultsFor(role string) tickets.AgentSpec {
	return roleSpecFor(m.cfg().Workflow, role)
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

// wakeMergeBody is the hand-over a lead gets when a task is approved to merge.
func wakeMergeBody(t *tickets.Ticket, wf *tickets.Workflow) string {
	prs := openWorkflowPRs(wf)
	if len(prs) == 0 {
		prs = []string{"(PR url not recorded)"}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Ticket %s (%s) is approved and ready to merge:", t.ID, t.Title)
	for _, p := range prs {
		commit := ""
		if wf != nil && wf.Ctx.Approved != nil {
			commit = wf.Ctx.Approved[p]
		}
		if commit == "" && wf != nil {
			for _, pr := range wf.Ctx.PRs {
				if pr.ID == p && pr.Head != "" {
					commit = pr.Head
				}
			}
		}
		fmt.Fprintf(&b, "\n- %s", p)
		if commit != "" {
			fmt.Fprintf(&b, " — merge with `gh pr merge %s --match-head-commit %s` (or the repo's documented method)", p, commit)
		} else {
			fmt.Fprintf(&b, " — merge with `gh pr merge %s` (or the repo's documented method)", p)
		}
	}
	fmt.Fprintf(&b, "\n\nAssess the change, then mark ticket %s done.", t.ID)
	return b.String()
}

// openWorkflowPRs returns the ticket's open workflow PR ids.
func openWorkflowPRs(wf *tickets.Workflow) []string {
	if wf == nil {
		return nil
	}
	var out []string
	for _, p := range wf.Ctx.PRs {
		if !p.Merged && !p.Closed && p.ID != "" {
			out = append(out, p.ID)
		}
	}
	return out
}

// workflowPR returns the ticket's first workflow PR id, for briefings.
func workflowPR(wf *tickets.Workflow) string {
	if wf == nil {
		return ""
	}
	for _, p := range wf.Ctx.PRs {
		if !p.Merged && !p.Closed && p.ID != "" {
			return p.ID
		}
	}
	for _, p := range wf.Ctx.PRs {
		if p.ID != "" {
			return p.ID
		}
	}
	return ""
}

// ticketEventType maps the ticketing event kinds onto slop-bot's API event
// types, nil for kinds slop-bot doesn't turn into its own log event.
func ticketEventType(kind tickets.EventKind) (api.EventType, bool) {
	switch kind {
	case tickets.EventCreated:
		return api.EventTicketCreated, true
	case tickets.EventUpdated, tickets.EventWorkflow:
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

// recordTicketEvent mirrors a ticketing feed event into the daemon's event
// log so the Activity view can list ticket changes alongside agent activity.
func (m *Manager) recordTicketEvent(ctx context.Context, ev tickets.TicketEvent) {
	if m.flow != nil && (ev.Kind == tickets.EventWorkflow || ev.Kind == tickets.EventUpdated) {
		m.flow.RetryTicket(ctx, ev.Ticket)
	}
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
