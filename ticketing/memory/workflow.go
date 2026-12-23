package memory

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type storedWorkflow struct {
	workflow tickets.Workflow
	messages []tickets.WorkflowMessage
}

// GetWorkflow implements tickets.TicketingSystem.
func (s *Store) GetWorkflow(_ context.Context, id ident.TicketID) (*tickets.Workflow, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n, _, err := s.lookup(id)
	if err != nil {
		return nil, err
	}
	return s.workflowView(n)
}

// EnsureWorkflow implements tickets.TicketingSystem. Only the user creates a
// workflow, at the first stage with only the lead and links recorded.
func (s *Store) EnsureWorkflow(_ context.Context, by ident.Principal, w *tickets.Workflow) (*tickets.Workflow, error) {
	if !by.Valid() {
		return nil, fmt.Errorf("%w: %s", tickets.ErrInvalidPrincipal, by)
	}
	if !by.IsUser() {
		return nil, fmt.Errorf("%w: only the user may create a workflow", tickets.ErrUserOnly)
	}
	clean, err := ensureWorkflowInput(w)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.unlock()
	a, _ := s.actorFor(by)
	n, _, err := s.lookup(clean.Ticket)
	if err != nil {
		return nil, err
	}
	if _, ok := s.workflows[n]; !ok {
		// Creation's initial stage always maps to open; a blocked-ticket check
		// cannot refuse open, only a transition we ignore, so sync cannot fail.
		_ = s.syncWorkflowStatus(a, by, n, workflowParent(clean), clean.Stage)
		s.insertWorkflow(n, clean)
		s.emit(a, tickets.EventWorkflow, n)
	}
	return s.workflowView(n)
}

// ImportWorkflow implements tickets.TicketingSystem: insert a workflow at any
// stage with its context, for migrations only. Only the user may call it; it
// never overwrites a row or moves the ticket's own status.
func (s *Store) ImportWorkflow(_ context.Context, by ident.Principal, w *tickets.Workflow) (*tickets.Workflow, error) {
	if !by.Valid() {
		return nil, fmt.Errorf("%w: %s", tickets.ErrInvalidPrincipal, by)
	}
	if !by.IsUser() {
		return nil, fmt.Errorf("%w: only the user may import a workflow", tickets.ErrUserOnly)
	}
	if err := tickets.CheckWorkflow(w); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.unlock()
	a, _ := s.actorFor(by)
	n, _, err := s.lookup(w.Ticket)
	if err != nil {
		return nil, err
	}
	if _, ok := s.workflows[n]; !ok {
		s.insertWorkflow(n, w)
		s.emit(a, tickets.EventWorkflow, n)
	}
	return s.workflowView(n)
}

func (s *Store) insertWorkflow(n int, w *tickets.Workflow) {
	now := s.now()
	created, updated := w.CreatedAt, w.UpdatedAt
	if created.IsZero() {
		created = now
	}
	if updated.IsZero() {
		updated = created
	}
	ctx := *w.Ctx.Clone()
	ctx.OpenChildren = nil
	s.workflows[n] = &storedWorkflow{workflow: tickets.Workflow{
		Ticket: ticketID(n), Stage: w.Stage, Ctx: ctx,
		Parent: w.Parent, Epic: w.Epic, CreatedAt: created, UpdatedAt: updated,
	}}
}

func ensureWorkflowInput(w *tickets.Workflow) (*tickets.Workflow, error) {
	if w == nil {
		return nil, fmt.Errorf("%w: workflow is required", tickets.ErrInvalid)
	}
	var initial tickets.Stage
	switch w.Ctx.Kind {
	case tickets.WorkflowTask:
		initial = tickets.StageDevReady
	case tickets.WorkflowEpic:
		initial = tickets.StageLeadIntake
	default:
		return nil, fmt.Errorf("%w: unknown workflow kind %q", tickets.ErrInvalid, w.Ctx.Kind)
	}
	if w.Stage != initial {
		return nil, fmt.Errorf("%w: a %s workflow starts at %s, not %s; use ImportWorkflow for a later stage",
			tickets.ErrInvalid, w.Ctx.Kind, initial, w.Stage)
	}
	clean := *w
	clean.Ctx = tickets.WorkflowCtx{Kind: w.Ctx.Kind, Lead: w.Ctx.Lead}
	return &clean, nil
}

func workflowParent(w *tickets.Workflow) ident.TicketID {
	if w.Parent != "" {
		return w.Parent
	}
	return w.Epic
}

// ChangeWorkflow implements tickets.TicketingSystem.
func (s *Store) ChangeWorkflow(_ context.Context, by ident.Principal, id ident.TicketID, change *tickets.WorkflowChange) (*tickets.WorkflowResult, error) {
	if err := tickets.CheckWorkflowChange(change); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.unlock()
	a, err := s.actorFor(by)
	if err != nil {
		return nil, err
	}
	n, _, err := s.lookup(id)
	if err != nil {
		return nil, err
	}
	stored, ok := s.workflows[n]
	if !ok {
		return nil, fmt.Errorf("%w: ticket %d has no workflow", tickets.ErrNotFound, n)
	}
	current := s.viewOf(stored, n)
	if err := tickets.CheckWorkflowCaller(by, id, workflowParent(current), current.Ctx.Lead, change.Event); err != nil {
		return nil, err
	}
	step, err := tickets.StepWorkflow(current.Ctx.Kind, current.Stage, &current.Ctx, change.Event)
	if err != nil {
		return nil, err
	}
	if err := s.syncWorkflowStatus(a, by, n, workflowParent(current), step.Stage); err != nil {
		return nil, err
	}
	now := s.now()
	stored.workflow.Stage = step.Stage
	stored.workflow.Ctx = *step.Ctx
	stored.workflow.Ctx.OpenChildren = nil
	stored.workflow.UpdatedAt = now
	if m := change.Message; m != nil {
		s.nextMessage++
		stored.messages = append(stored.messages, tickets.WorkflowMessage{
			ID: s.nextMessage, Ticket: ticketID(n), Kind: m.Kind, Body: m.Body,
			Stage: step.Stage, Event: change.Event.Kind(), CreatedAt: now,
		})
	}
	s.emit(a, tickets.EventWorkflow, n)
	after := s.viewOf(stored, n)
	return &tickets.WorkflowResult{Workflow: after, Effects: slices.Clone(step.Effects)}, nil
}

// syncWorkflowStatus moves the ticket's status to match stage under the same
// lock with the ticket's usual event and blocker updates.
func (s *Store) syncWorkflowStatus(a *actor, by ident.Principal, n int, parent ident.TicketID, stage tickets.Stage) error {
	target, err := tickets.TicketStatusForStage(stage)
	if err != nil {
		return err
	}
	cur := s.view(n, false)
	if cur.Status == target {
		return nil
	}
	ch := &tickets.TicketChange{Status: &target, InWorkflow: true}
	if !by.IsUser() && target == tickets.StatusDone && parent != "" {
		ch.ParentTicket = parent
	}
	if err := tickets.CheckChange(by, &s.cfg, cur, ch); err != nil && !errors.Is(err, tickets.ErrInvalidTransition) {
		return err
	}
	next := tickets.ApplyChange(cur, ch)
	r := s.recs[n-1]
	changed := !tickets.SameEditable(cur, next)
	if changed {
		s.writeEditable(r, next)
	}
	if kind, ok := tickets.UpdateEvent(changed, false); ok {
		s.emit(a, kind, n)
	}
	if changed && tickets.BlockerOpenChanged(cur, next) {
		s.blockerOpenChanged(a, r)
	}
	return nil
}

// workflowView returns the stored workflow with fresh OpenChildren and a copy
// of its messages. The caller holds the lock.
func (s *Store) workflowView(n int) (*tickets.Workflow, error) {
	stored, ok := s.workflows[n]
	if !ok {
		return nil, fmt.Errorf("%w: ticket %d has no workflow", tickets.ErrNotFound, n)
	}
	return s.viewOf(stored, n), nil
}

// viewOf copies a stored workflow with fresh OpenChildren and messages; the
// caller holds the lock and has already found stored.
func (s *Store) viewOf(stored *storedWorkflow, n int) *tickets.Workflow {
	wf := stored.workflow
	wf.Ticket = ticketID(n)
	wf.Ctx = *wf.Ctx.Clone()
	wf.Ctx.OpenChildren = s.openChildren(n)
	wf.Messages = slices.Clone(stored.messages)
	return &wf
}

func (s *Store) openChildren(n int) []ident.TicketID {
	seen := map[int]bool{}
	parent := ticketID(n)
	for i, r := range s.recs {
		if r.ticket.Parent == parent && !r.ticket.Status.Terminal() {
			seen[i+1] = true
		}
	}
	for child, sw := range s.workflows {
		if child == n || child < 1 || child > len(s.recs) || (sw.workflow.Parent != parent && sw.workflow.Epic != parent) {
			continue
		}
		if r := s.recs[child-1]; !r.ticket.Status.Terminal() {
			seen[child] = true
		}
	}
	out := make([]ident.TicketID, 0, len(seen))
	for child := range seen {
		out = append(out, ticketID(child))
	}
	slices.Sort(out)
	return out
}
