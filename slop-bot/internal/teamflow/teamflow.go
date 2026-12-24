// Package teamflow is the one place slop-bot asks whether a ticket is in the
// team workflow, and the one place it sends workflow changes to ticketing.
// The workflow row lives in ticketing; slop-bot keeps no copy of the stage.
package teamflow

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/lowaa/slop-factory/slop-bot/internal/workflow"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Tickets is the ticketing system the workflow uses.
type Tickets = tickets.TicketingSystem

// Options configures a Membership.
type Options = workflow.Options

// Effects is what a workflow transition asks slop-bot to carry out.
type Effects = workflow.Effects

// Membership answers workflow questions for tickets and routes changes to
// the ticketing chart; the durable journal and effect application are the
// workflow engine's.
type Membership struct {
	*workflow.Engine
	tickets Tickets
}

// New builds a Membership over tickets. Journal, Deliveries, Sessions and
// Effects may be nil in a read-only test.
func New(o Options) *Membership {
	return &Membership{Engine: workflow.New(o), tickets: o.Tickets}
}

// In answers whether ticket id is in the workflow.
func (m *Membership) In(ctx context.Context, id ident.TicketID) (bool, error) {
	if m == nil {
		return false, nil
	}
	wf, err := m.Of(ctx, id)
	return wf != nil, err
}

// Rows is a snapshot of workflow rows read once for a pass, list or sweep.
type Rows struct {
	mu   sync.RWMutex
	byID map[ident.TicketID]*tickets.Workflow
	list []*tickets.Workflow
}

// ReadRows reads the workflow rows once; a caller hands the snapshot down
// instead of asking the ticket server per ticket.
func (m *Membership) ReadRows(ctx context.Context, includeFinished bool) (*Rows, error) {
	if m == nil || m.tickets == nil {
		return &Rows{}, nil
	}
	ws, err := m.tickets.ListWorkflows(ctx, includeFinished)
	if err != nil {
		return nil, err
	}
	r := &Rows{byID: make(map[ident.TicketID]*tickets.Workflow, len(ws)), list: ws}
	for _, w := range ws {
		r.byID[w.Ticket] = w
	}
	return r, nil
}

// Of returns the row for ticket id from the snapshot.
func (r *Rows) Of(id ident.TicketID) *tickets.Workflow {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.byID[id]
}

// Put records a row written during the pass so later reads in it see it.
func (r *Rows) Put(wf *tickets.Workflow) {
	if r == nil || wf == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byID == nil {
		r.byID = map[ident.TicketID]*tickets.Workflow{}
	}
	if _, ok := r.byID[wf.Ticket]; !ok {
		r.list = append(r.list, wf)
	}
	r.byID[wf.Ticket] = wf
}

// All returns the rows in the snapshot.
func (r *Rows) All() []*tickets.Workflow {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]*tickets.Workflow(nil), r.list...)
}

// OfRows answers the row for id from rows, or reads it from ticketing when
// no snapshot is given.
func (m *Membership) OfRows(ctx context.Context, rows *Rows, id ident.TicketID) (*tickets.Workflow, error) {
	if rows != nil {
		return rows.Of(id), nil
	}
	return m.Of(ctx, id)
}

// Annotate gives the ticketing rules what only the workflow knows about a
// change by by to ticket id: that the ticket is in it, and its parent when
// by is the parent agent closing it. Whatever the caller set there is
// replaced: only a workflow row may say either.
func (m *Membership) Annotate(ctx context.Context, by ident.Principal, id ident.TicketID, ch *tickets.TicketChange) error {
	ch.InWorkflow, ch.ParentTicket = false, ""
	if m == nil || m.tickets == nil {
		return nil
	}
	wf, err := m.Of(ctx, id)
	if err != nil || wf == nil {
		return err
	}
	ch.InWorkflow = true
	if !by.IsUser() && closesOnly(ch) && Parent(wf) == by.Ticket {
		ch.ParentTicket = by.Ticket
	}
	return nil
}

// Parent is the ticket a workflow row's ticket answers to: its parent, or
// its epic.
func Parent(wf *tickets.Workflow) ident.TicketID {
	if wf == nil {
		return ""
	}
	return tickets.WorkflowParent(wf)
}

// closesOnly reports whether ch marks a ticket done and edits nothing else
// (a comment may go with it).
func closesOnly(ch *tickets.TicketChange) bool {
	return ch.Status != nil && *ch.Status == tickets.StatusDone &&
		ch.Title == nil && ch.Body == nil && ch.Agent == nil && ch.AutoMerge == nil &&
		ch.Urgent == nil && ch.Background == nil && ch.Repos == nil && ch.Needs == nil
}

// Role names in slop-bot's vocabulary.
const (
	RoleLead   = "lead"
	RoleDev    = "dev"
	RoleReview = "review"
)

// RoleFor is the role a ticket's current stage needs an agent for, or "".
func RoleFor(wf *tickets.Workflow) string {
	if wf == nil {
		return ""
	}
	epic := wf.Ctx.Kind == tickets.WorkflowEpic
	switch wf.Stage {
	case tickets.StageLeadIntake, tickets.StageLeadWorking:
		return RoleLead
	case tickets.StageDevReady, tickets.StageDevWorking:
		return RoleDev
	case tickets.StageChangesRequested:
		if epic {
			return RoleLead
		}
		return RoleDev
	case tickets.StageInReview, tickets.StageReviewing:
		if epic {
			return RoleLead
		}
		return RoleReview
	case tickets.StageApproved, tickets.StageMerging:
		if epic || wf.Ctx.Lead != "" {
			return RoleLead
		}
		return ""
	default:
		return ""
	}
}

// AgentRoleFor is the role an agent started on this ticket itself runs as.
// A task's lead works on the epic ticket, not the task, so an agent started
// on a task (even at approved, to answer a person's comment) is a dev; an
// epic's lead is the lead even while it waits for a person.
func AgentRoleFor(wf *tickets.Workflow) string {
	if wf == nil {
		return ""
	}
	if wf.Ctx.Kind == tickets.WorkflowTask {
		switch wf.Stage {
		case tickets.StageApproved, tickets.StageMerging:
			return RoleDev
		}
	}
	if wf.Ctx.Kind == tickets.WorkflowEpic {
		switch wf.Stage {
		case tickets.StageInReview, tickets.StageApproved:
			return RoleLead
		}
	}
	return RoleFor(wf)
}

// Owner is the agent recorded for role on wf, or "".
func Owner(wf *tickets.Workflow, role string) ident.AgentID {
	if wf == nil {
		return ""
	}
	switch role {
	case RoleLead:
		return wf.Ctx.Lead
	case RoleDev:
		return wf.Ctx.Dev
	case RoleReview:
		return wf.Ctx.Reviewer
	default:
		return ""
	}
}

// Ensure creates a ticket's workflow row as the person the daemon acts for.
func (m *Membership) Ensure(ctx context.Context, w *tickets.Workflow) (*tickets.Workflow, error) {
	if w == nil {
		return nil, fmt.Errorf("%w: workflow is required", tickets.ErrInvalid)
	}
	return m.tickets.EnsureWorkflow(ctx, ident.UserPrincipal(), w)
}

// statusEventFor maps a requested status to its chart event, or reports that
// the status is not carried by the chart.
func statusEventFor(by ident.Principal, wf *tickets.Workflow, ch *tickets.TicketChange) (tickets.WorkflowEvent, bool, error) {
	switch *ch.Status {
	case tickets.StatusDone:
		return tickets.WorkflowMarkDone{
			WorkflowEventBase: tickets.WorkflowEventBase{Who: statusActor(by)},
			Reason:            ptr(ch.Comment),
		}, true, nil
	case tickets.StatusCancelled:
		if wf.Stage == tickets.StageCancelled && ch.Dependents != nil {
			// The ticket moves nowhere: it is what waits on it that does.
			return nil, false, nil
		}
		return tickets.WorkflowCancel{
			WorkflowEventBase: tickets.WorkflowEventBase{Who: statusActor(by)},
			WithChildren:      ch.WithChildren,
			Dependents:        ch.Dependents,
		}, true, nil
	case tickets.StatusOpen, tickets.StatusPreparing, tickets.StatusInProgress:
		if wf.Stage != tickets.StageDone && wf.Stage != tickets.StageCancelled {
			return nil, false, nil
		}
		if !by.IsUser() {
			return nil, false, tickets.ErrUserOnly
		}
		return tickets.WorkflowReopen{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}}, true, nil
	default:
		return nil, false, nil
	}
}

// StatusChange reports whether a ticket change's status is carried out by the
// workflow chart, and builds the event, checking the chart accepts it before
// the caller writes anything else.
func (m *Membership) StatusChange(ctx context.Context, by ident.Principal, id ident.TicketID, ch *tickets.TicketChange) (bool, tickets.WorkflowEvent, error) {
	if m == nil || m.tickets == nil || ch == nil || ch.Status == nil {
		return false, nil, nil
	}
	wf, err := m.Of(ctx, id)
	if err != nil || wf == nil {
		return false, nil, err
	}
	ev, ok, err := statusEventFor(by, wf, ch)
	if err != nil || !ok {
		return false, nil, err
	}
	cp := wf.Ctx
	step, err := tickets.StepWorkflow(wf.Ctx.Kind, wf.Stage, &cp, ev)
	if err != nil {
		return false, nil, err
	}
	cur, err := m.tickets.Get(ctx, id)
	if err != nil {
		return false, nil, err
	}
	if _, _, err := tickets.PlanWorkflowStatus(cur, wf.Stage, step.Stage, ev); err != nil {
		return false, nil, err
	}
	if cancel, ok := ev.(tickets.WorkflowCancel); ok {
		if err := m.checkDependents(ctx, by, cur, wf, &cancel); err != nil {
			return false, nil, err
		}
	}
	return true, ev, nil
}

// ApplyStatus runs a workflow status event through the engine.
func (m *Membership) ApplyStatus(ctx context.Context, by ident.Principal, id ident.TicketID, ev tickets.WorkflowEvent) error {
	if m == nil || m.tickets == nil || ev == nil {
		return nil
	}
	_, err := m.Change(ctx, by, id, &tickets.WorkflowChange{Event: ev})
	return err
}

func statusActor(by ident.Principal) tickets.Actor {
	if by.IsUser() {
		return tickets.Actor{Kind: tickets.ActorUser}
	}
	return tickets.Actor{Kind: tickets.ActorAgent, Agent: by.Agent}
}

func ptr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// ActiveLegacyRows drops old workflow rows whose tickets are finished or gone:
// only unfinished tickets still in the ticketing system stop the workflow.
func ActiveLegacyRows(ctx context.Context, sys Tickets, ids []ident.TicketID) ([]ident.TicketID, error) {
	out := make([]ident.TicketID, 0, len(ids))
	for _, id := range ids {
		tk, err := sys.Get(ctx, id)
		if errors.Is(err, tickets.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if tk.Status.Terminal() {
			continue
		}
		out = append(out, id)
	}
	return out, nil
}
