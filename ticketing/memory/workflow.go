package memory

import (
	"context"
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

// EnsureWorkflow implements tickets.TicketingSystem.
func (s *Store) EnsureWorkflow(_ context.Context, by ident.Principal, w *tickets.Workflow) (*tickets.Workflow, error) {
	if err := tickets.CheckWorkflow(w); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.unlock()
	a, err := s.actorFor(by)
	if err != nil {
		return nil, err
	}
	n, _, err := s.lookup(w.Ticket)
	if err != nil {
		return nil, err
	}
	if _, ok := s.workflows[n]; !ok {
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
		stored := &storedWorkflow{workflow: tickets.Workflow{
			Ticket: ticketID(n), Stage: w.Stage, Ctx: ctx,
			Parent: w.Parent, Epic: w.Epic, CreatedAt: created, UpdatedAt: updated,
		}}
		s.workflows[n] = stored
		s.emit(a, tickets.EventWorkflow, n)
	}
	return s.workflowView(n)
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
	if err := tickets.CheckWorkflowCaller(by, id, change.Event); err != nil {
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
	step, err := tickets.StepWorkflow(current.Ctx.Kind, current.Stage, &current.Ctx, change.Event)
	if err != nil {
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
