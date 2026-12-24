package ticketsvc

import (
	"context"
	"fmt"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// NewWorkflow is the team-workflow row for a ticket being filed, or nil when
// the ticket starts outside the workflow. choice is the ticket's explicit
// in/out decision; nil takes workflow.enabled, the default for new tickets.
// kind and parent are workflow hints and put the ticket in the workflow even
// when the default is off.
func (s *Service) NewWorkflow(ctx context.Context, by ident.Principal, choice *bool, kind, parent string) (*tickets.Workflow, error) {
	if choice != nil && !*choice && (kind != "" || parent != "") {
		return nil, fmt.Errorf("%w: a workflow kind or parent keeps a ticket in the workflow", tickets.ErrInvalid)
	}
	in := false
	switch {
	case choice != nil:
		in = *choice
	case kind != "" || parent != "":
		in = true
	case s.o.Config != nil:
		in = s.o.Config.Current().Workflow.Enabled
	}
	if !in {
		return nil, nil
	}
	if s.o.Workflow == nil {
		return nil, fmt.Errorf("%w: the team workflow is not configured", tickets.ErrInvalid)
	}
	workflowKind := workflowKindFor(by, kind)
	par, epic, lead := s.workflowLinks(ctx, by, parent)
	wf := &tickets.Workflow{
		Stage: tickets.StageLeadIntake, Parent: par, Epic: epic,
		Ctx: tickets.WorkflowCtx{Kind: workflowKind, Lead: lead},
	}
	if workflowKind == tickets.WorkflowTask {
		wf.Stage = tickets.StageDevReady
	}
	return wf, nil
}

// EnsureCreatedWorkflow makes sure a ticket filed with a workflow row has it.
// A current server writes it inside Create; an older slop-tickets ignores the
// field, so read it back and file it with EnsureWorkflow (as the user) to
// avoid a rowless ticket. A failed fallback fails the request clearly rather
// than returning a ticket without its row.
func (s *Service) EnsureCreatedWorkflow(ctx context.Context, t *tickets.Ticket, wf *tickets.Workflow) error {
	if wf == nil || s.o.Workflow == nil {
		return nil
	}
	got, err := s.o.Workflow.Of(ctx, t.ID)
	if err != nil {
		return err
	}
	if got != nil {
		return nil
	}
	w := *wf
	w.Ticket = t.ID
	if _, err := s.o.Workflow.Ensure(ctx, &w); err != nil {
		return fmt.Errorf("tickets: ticket %s was filed without its workflow row; upgrade slop-tickets: %w", t.ID, err)
	}
	return nil
}

func workflowKindFor(by ident.Principal, kind string) tickets.WorkflowKind {
	if k := tickets.WorkflowKind(kind); k != "" {
		return k
	}
	if by.IsUser() {
		return tickets.WorkflowEpic
	}
	return tickets.WorkflowTask
}

func (s *Service) workflowLinks(ctx context.Context, by ident.Principal, parent string) (par, epic ident.TicketID, lead ident.AgentID) {
	par = ident.TicketID(parent)
	if !by.IsUser() && by.Ticket != "" {
		par, epic = by.Ticket, by.Ticket
	}
	if par == "" {
		return par, epic, ""
	}
	if p, err := s.o.Workflow.Of(ctx, par); err == nil && p != nil {
		lead = p.Ctx.Lead
		if epic == "" {
			epic = p.Epic
			if epic == "" {
				epic = par
			}
		}
	}
	return par, epic, lead
}
