package ticketsvc

import (
	"context"
	"fmt"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// WorkflowRequest is what a new ticket's filing says about the team
// workflow.
type WorkflowRequest struct {
	// Choice is the user's explicit in (true) or out (false); nil takes the
	// default.
	Choice *bool
	// Kind and Parent are workflow hints, which put the user's ticket in
	// the workflow whatever the default.
	Kind, Parent string
	// Repos are the ticket's repos, primary first: the primary repo's own
	// default comes before workflow.enabled.
	Repos []string
}

// The WorkflowDecision sources that aren't a config setting's.
const (
	// FromChoice is the user's explicit in/out choice.
	FromChoice = "choice"
	// FromHint is a kind or parent hint.
	FromHint = "hint"
	// FromFiler is an agent's ticket following the ticket it was filed from.
	FromFiler = "parent"
)

// WorkflowDecision is a new ticket's place in the team workflow and what
// decided it.
type WorkflowDecision struct {
	// Row is the workflow row to file with the ticket, nil outside.
	Row *tickets.Workflow
	// Source is FromChoice, FromHint or FromFiler, or the config default's
	// source (config.FromRepo, file, default or override).
	Source string
	// Repo names the repo whose default decided, with config.FromRepo.
	Repo string
}

// In reports whether the ticket starts in the workflow.
func (d *WorkflowDecision) In() bool { return d != nil && d.Row != nil }

// NewWorkflow decides a ticket being filed's place in the team workflow.
// The decision is final once the ticket is filed with its row: nothing
// later (an edit, a reload, another host's defaults) enrols or releases it.
//
// For the user's own ticket, an explicit choice wins, then a kind or parent
// hint (which puts it in), then the primary repo's own default, then
// workflow.enabled. A ticket filed by an agent follows the ticket it was
// filed from, staying outside or becoming a task under that ticket's epic,
// whatever the defaults.
func (s *Service) NewWorkflow(ctx context.Context, by ident.Principal, req *WorkflowRequest) (*WorkflowDecision, error) {
	if !by.IsUser() {
		row, err := s.agentNewWorkflow(ctx, by, req.Choice)
		if err != nil {
			return nil, err
		}
		return &WorkflowDecision{Row: row, Source: FromFiler}, nil
	}
	hinted := req.Kind != "" || req.Parent != ""
	if req.Choice != nil && !*req.Choice && hinted {
		return nil, fmt.Errorf("%w: a workflow kind or parent keeps a ticket in the workflow", tickets.ErrInvalid)
	}
	d := &WorkflowDecision{}
	in := false
	switch {
	case req.Choice != nil:
		in, d.Source = *req.Choice, FromChoice
	case hinted:
		in, d.Source = true, FromHint
	case s.o.Config != nil:
		def := s.o.Config.Current().WorkflowDefaultFor(primaryRepo(req.Repos))
		in, d.Source, d.Repo = def.On, string(def.Source), def.Repo
	default:
		d.Source = string(config.FromDefault)
	}
	if !in {
		return d, nil
	}
	if s.o.Workflow == nil {
		return nil, fmt.Errorf("%w: the team workflow is not configured", tickets.ErrInvalid)
	}
	workflowKind := workflowKindFor(by, req.Kind)
	par, epic, lead, err := s.workflowLinks(ctx, req.Parent)
	if err != nil {
		return nil, err
	}
	d.Row = &tickets.Workflow{
		Stage: tickets.StageLeadIntake, Parent: par, Epic: epic,
		Ctx: tickets.WorkflowCtx{Kind: workflowKind, Lead: lead},
	}
	if workflowKind == tickets.WorkflowTask {
		d.Row.Stage = tickets.StageDevReady
	}
	return d, nil
}

func primaryRepo(repos []string) string {
	if len(repos) == 0 {
		return ""
	}
	return repos[0]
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
