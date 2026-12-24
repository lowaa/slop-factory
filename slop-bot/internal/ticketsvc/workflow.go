package ticketsvc

import (
	"context"
	"fmt"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// NewWorkflow is the team-workflow row for a ticket being filed, or nil when
// the ticket starts outside the workflow. choice is the ticket's explicit
// in/out decision for the user's ticket; nil takes workflow.enabled, the
// default for new tickets the user files.
// kind and parent are workflow hints and put the ticket in the workflow even
// when the default is off. Only the user's own tickets use the default or an
// explicit choice: a ticket filed by an agent follows the ticket it was filed
// from, staying outside or becoming a task under that ticket's epic.
func (s *Service) NewWorkflow(ctx context.Context, by ident.Principal, choice *bool, kind, parent string) (*tickets.Workflow, error) {
	if !by.IsUser() {
		return s.agentNewWorkflow(ctx, by, choice)
	}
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
	par, epic, lead, err := s.workflowLinks(ctx, parent)
	if err != nil {
		return nil, err
	}
	wf := &tickets.Workflow{
		Stage: tickets.StageLeadIntake, Parent: par, Epic: epic,
		Ctx: tickets.WorkflowCtx{Kind: workflowKind, Lead: lead},
	}
	if workflowKind == tickets.WorkflowTask {
		wf.Stage = tickets.StageDevReady
	}
	return wf, nil
}

// agentNewWorkflow follows the ticket an agent is working: in the workflow,
// its filing is a task under that ticket's epic whatever hints it gives;
// outside, it stays outside whatever the default is. An agent can't opt a
// ticket in or out by choice, and a row that can't be read fails the filing
// rather than guessing.
func (s *Service) agentNewWorkflow(ctx context.Context, by ident.Principal, choice *bool) (*tickets.Workflow, error) {
	parent := by.Ticket
	var p *tickets.Workflow
	if s.o.Workflow != nil {
		var err error
		p, err = s.o.Workflow.Of(ctx, parent)
		if err != nil {
			return nil, fmt.Errorf("tickets: reading ticket %s's workflow row: %w", parent, err)
		}
	}
	if p == nil {
		if choice != nil && *choice {
			return nil, fmt.Errorf("%w: only the user may put a ticket in the team workflow; "+
				"an agent's ticket follows the ticket it was filed from", tickets.ErrNotPermitted)
		}
		return nil, nil
	}
	if choice != nil && !*choice {
		return nil, fmt.Errorf("%w: only the user may take a ticket out of the team workflow; "+
			"an agent's ticket follows the ticket it was filed from", tickets.ErrNotPermitted)
	}
	epic := p.Epic
	if epic == "" {
		epic = parent
	}
	return &tickets.Workflow{
		Stage: tickets.StageDevReady, Parent: parent, Epic: epic,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: p.Ctx.Lead},
	}, nil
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

func (s *Service) workflowLinks(ctx context.Context, parent string) (par, epic ident.TicketID, lead ident.AgentID, err error) {
	par = ident.TicketID(parent)
	if par == "" {
		return par, epic, lead, nil
	}
	p, err := s.o.Workflow.Of(ctx, par)
	if err != nil {
		return "", "", "", fmt.Errorf("tickets: reading ticket %s's workflow row: %w", par, err)
	}
	if p != nil {
		lead = p.Ctx.Lead
		epic = p.Epic
		if epic == "" {
			epic = par
		}
	}
	return par, epic, lead, nil
}
