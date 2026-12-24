package memory

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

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

// ListWorkflows returns the workflow rows, unfinished ones unless
// includeFinished is set.
func (s *Store) ListWorkflows(_ context.Context, includeFinished bool) ([]*tickets.Workflow, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*tickets.Workflow, 0, len(s.workflows))
	for n, w := range s.workflows {
		if !includeFinished && (w.workflow.Stage == tickets.StageDone || w.workflow.Stage == tickets.StageCancelled) {
			continue
		}
		out = append(out, s.viewOf(w, n))
	}
	slices.SortFunc(out, func(a, b *tickets.Workflow) int { return strings.Compare(string(a.Ticket), string(b.Ticket)) })
	return out, nil
}

// EnsureWorkflow implements tickets.TicketingSystem. Only the user creates a
// workflow, at the first stage with only the lead and links recorded.
func (s *Store) EnsureWorkflow(_ context.Context, by ident.Principal, w *tickets.Workflow) (*tickets.Workflow, error) {
	if err := tickets.CheckWorkflowUser(by, "create"); err != nil {
		return nil, err
	}
	clean, err := tickets.PrepareNewWorkflow(w)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.unlock()
	a, err := s.actorFor(by)
	if err != nil {
		return nil, err
	}
	n, _, err := s.lookup(clean.Ticket)
	if err != nil {
		return nil, err
	}
	if _, ok := s.workflows[n]; !ok {
		s.insertWorkflow(n, clean)
		s.emit(a, tickets.EventWorkflow, n)
	}
	return s.workflowView(n)
}

// ImportWorkflow implements tickets.TicketingSystem: insert a workflow at any
// stage with its context, for migrations only. Only the user may call it; it
// never overwrites a row or moves the ticket's own status.
func (s *Store) ImportWorkflow(_ context.Context, by ident.Principal, w *tickets.Workflow) (*tickets.Workflow, error) {
	if err := tickets.CheckWorkflowUser(by, "import"); err != nil {
		return nil, err
	}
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
		Parent: w.Parent, Epic: w.Epic,
		DeliveredMessageID: w.DeliveredMessageID, AppliedEffects: tickets.MergeWorkflowEffects(nil, w.AppliedEffects),
		CreatedAt: created, UpdatedAt: updated,
	}}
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
	if err := tickets.CheckWorkflowCaller(by, id, tickets.WorkflowParent(current), current.Ctx.Lead, change.Event); err != nil {
		return nil, err
	}
	step, err := tickets.StepWorkflow(current.Ctx.Kind, current.Stage, &current.Ctx, change.Event)
	if err != nil {
		return nil, err
	}
	if err := s.syncWorkflowStatus(workflowStatusSync{
		a: a, by: by, n: n, parent: tickets.WorkflowParent(current),
		oldStage: current.Stage, newStage: step.Stage, event: change.Event,
	}); err != nil {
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

// RecordWorkflowProgress implements tickets.TicketingSystem. It advances the
// delivered message id monotonically and unions applied effects, so a repeat
// or an out-of-order update leaves the row at least where it was.
func (s *Store) RecordWorkflowProgress(_ context.Context, by ident.Principal, id ident.TicketID, machine ident.MachineID, progress *tickets.WorkflowProgress) (*tickets.Workflow, error) {
	s.mu.Lock()
	defer s.unlock()
	if _, err := s.actorFor(by); err != nil {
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
	cur := s.view(n, false)
	if err := tickets.CheckLocalWorkflowProgress(by, cur, machine, progress); err != nil {
		allowed := false
		if errors.Is(err, tickets.ErrClaimed) && progress != nil && progress.DeliveredMessageID > 0 && len(progress.AppliedEffects) == 0 {
			if parent := tickets.WorkflowParent(&stored.workflow); parent != "" {
				if pn, _, pErr := s.lookup(parent); pErr == nil && s.recs[pn-1].ticket.ClaimedBy == machine {
					allowed = tickets.CheckWorkflowProgressFromParent(by, cur, progress) == nil
				}
			}
		}
		if !allowed {
			return nil, err
		}
	}
	if progress.DeliveredMessageID > stored.workflow.DeliveredMessageID {
		stored.workflow.DeliveredMessageID = progress.DeliveredMessageID
	}
	stored.workflow.AppliedEffects = tickets.MergeWorkflowEffects(stored.workflow.AppliedEffects, progress.AppliedEffects)
	return s.viewOf(stored, n), nil
}

// syncWorkflowStatus moves the ticket's status when the stage changes in a
// way the ticket status needs, under the same lock with usual event/blockers.
type workflowStatusSync struct {
	a        *actor
	by       ident.Principal
	n        int
	parent   ident.TicketID
	oldStage tickets.Stage
	newStage tickets.Stage
	event    tickets.WorkflowEvent
}

func (s *Store) syncWorkflowStatus(w workflowStatusSync) error {
	cur := s.view(w.n, false)
	next, changed, err := tickets.PlanWorkflowStatus(cur, w.oldStage, w.newStage, w.event)
	if err != nil {
		return err
	}
	settled := &settlement{}
	if e, ok := w.event.(tickets.WorkflowCancel); ok {
		of := &cancelled{ns: s.cancelledWith(w.n, e.WithChildren), decision: e.Dependents, decided: !changed}
		if settled, err = s.judgeDependents(w.by, of); err != nil {
			return err
		}
	}
	if changed {
		s.writeStatus(w.a, w.n, cur, next)
	}
	s.settle(w.a, settled)
	return nil
}

func (s *Store) writeStatus(a *actor, n int, cur, next *tickets.Ticket) {
	r := s.recs[n-1]
	s.writeEditable(r, next)
	if kind, ok := tickets.UpdateEvent(true, false); ok {
		s.emit(a, kind, n)
	}
	if tickets.BlockerOpenChanged(cur, next) {
		s.blockerOpenChanged(a, r)
	}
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
	wf.AppliedEffects = slices.Clone(wf.AppliedEffects)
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
