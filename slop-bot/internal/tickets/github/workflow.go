package github

import (
	"context"

	"github.com/lowaa/slop-factory/ticketing/ident"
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
	unlock, err := s.locks.Lock(ctx, ident.TicketID(r.name))
	if err != nil {
		return nil, err
	}
	defer unlock()
	res, err := s.Projection.ChangeWorkflow(ctx, by, id, change)
	if err != nil {
		return nil, err
	}
	if res == nil || res.Workflow == nil {
		return res, nil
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
	var updated issue
	if err := s.api.call(ctx, "PATCH", r.path(n), fields, &updated); err != nil {
		return nil, err
	}
	if err := updated.check(r, n); err != nil {
		return nil, err
	}
	if string(updated.closed()) != wantClosed {
		return nil, tickets.ErrVersionChanged
	}
	return res, nil
}
