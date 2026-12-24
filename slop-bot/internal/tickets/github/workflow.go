package github

import (
	"context"
	"errors"
	"fmt"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// ChangeWorkflow runs the event in the local projection and mirrors the
// resulting terminal/reopen ticket state onto the GitHub issue while holding
// the project lock, so a poll refresh cannot put the closed issue back to
// preparing between the stage move and the PATCH. If the PATCH fails the
// call fails; the workflow journal retries with the same request id, which
// replays the ticketing result and tries the PATCH again.
func (s *System) ChangeWorkflow(ctx context.Context, by ident.Principal, id ident.TicketID, change *tickets.WorkflowChange) (*tickets.WorkflowResult, error) {
	if err := tickets.CheckWorkflowChange(change); err != nil {
		return nil, err
	}
	r, n, err := s.route(id)
	if err != nil {
		return nil, err
	}
	if cancel, ok := change.Event.(tickets.WorkflowCancel); ok {
		if err := s.readReplacement(ctx, cancel.Dependents); err != nil {
			return nil, retried(err)
		}
	}
	unlock, err := s.locks.Lock(ctx, ident.TicketID(r.name))
	if err != nil {
		return nil, err
	}
	defer unlock()
	if change.Event.Kind() == tickets.WorkflowEventCancel {
		s.graphMu.Lock()
		defer s.graphMu.Unlock()
		if err := s.settleWorkflow(ctx, by, r, n, change); err != nil {
			return nil, err
		}
	}
	res, err := s.Projection.ChangeWorkflow(ctx, by, id, change)
	if err != nil {
		return nil, err
	}
	fields := map[string]any{}
	wantClosed := ""
	switch res.Workflow.Stage {
	case tickets.StageDone:
		fields["state"], fields["state_reason"] = "closed", "completed"
		wantClosed = string(tickets.StatusDone)
	case tickets.StageCancelled:
		fields["state"], fields["state_reason"] = "closed", "not_planned"
		wantClosed = string(tickets.StatusCancelled)
	default:
		if change.Event != nil && change.Event.Kind() == tickets.WorkflowEventReopen {
			fields["state"], fields["state_reason"] = "open", "reopened"
		}
	}
	if len(fields) == 0 {
		return res, nil
	}
	if err := s.patchState(ctx, r, n, fields, wantClosed); err != nil {
		return nil, err
	}
	return res, nil
}

func (s *System) patchState(ctx context.Context, r *repo, n int, fields map[string]any, wantClosed string) error {
	var updated issue
	if err := s.api.Call(ctx, "PATCH", r.path(n), fields, &updated); err != nil {
		return retried(err)
	}
	if err := updated.check(r, n); err != nil {
		return fmt.Errorf("%w: %w", tickets.ErrOutcomeUnknown, err)
	}
	if string(updated.closed()) != wantClosed {
		return fmt.Errorf("%w: %w", tickets.ErrOutcomeUnknown, tickets.ErrVersionChanged)
	}
	return nil
}

// retried is a failed write as the journal should take it. A refused one
// (missing issue, gone, no permission) will not succeed by retrying; let the
// journal end and tell the user.
func retried(err error) error {
	if errors.Is(err, tickets.ErrNotFound) || errors.Is(err, tickets.ErrNotPermitted) {
		return err
	}
	return fmt.Errorf("%w: %w", tickets.ErrOutcomeUnknown, err)
}

// settleWorkflow settles what waits on a ticket the chart is to cancel,
// before its stage moves.
func (s *System) settleWorkflow(ctx context.Context, by ident.Principal, r *repo, n int, change *tickets.WorkflowChange) error {
	id := r.id(n)
	t, err := s.Projection.Get(ctx, id)
	if err != nil {
		return err
	}
	var refused error
	of := &cancellation{c: &current{repo: r, ticket: t, path: r.path(n)}, try: func() (*local.EdgeMoves, error) {
		var moves *local.EdgeMoves
		moves, refused = s.TryChangeWorkflow(ctx, by, id, change)
		return moves, refused
	}}
	err = s.settle(ctx, of, func() error {
		return s.patchState(ctx, r, n, map[string]any{"state": "closed", "state_reason": "not_planned"}, string(tickets.StatusCancelled))
	})
	if err != nil && refused == nil {
		return retried(err)
	}
	return err
}
