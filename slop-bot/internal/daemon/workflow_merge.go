package daemon

import (
	"context"
	"fmt"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// completeMergedTicket marks a workflow ticket done once its PR has merged
// on the forge: the merge is authoritative, even when the lead did it by
// hand or a webhook/poll found it after the fact.
func (d *Daemon) completeMergedTicket(ctx context.Context, id ident.TicketID, prURL string) {
	t, err := d.tickets.Get(ctx, id)
	if err != nil {
		return
	}
	if !t.Status.Terminal() {
		done := tickets.StatusDone
		comment := "PR merged — marking ticket done."
		if prURL != "" {
			comment = fmt.Sprintf("PR merged: %s — marking ticket done.", prURL)
		}
		if _, err := d.tickets.Update(ctx, ident.UserPrincipal(), id, &tickets.TicketChange{
			Status: &done, IfStatus: &t.Status, Comment: &comment,
		}); err != nil {
			d.opts.Logger.Warn("workflow: marking a merged ticket done", "ticket", id, "err", err)
			return
		}
	}
	if wf, err := d.state.Workflow.Find(ctx, id); err == nil && wf != nil && wf.Stage != "done" {
		wf.Stage, wf.Role = "done", ""
		if err := d.state.Workflow.Upsert(ctx, wf); err != nil {
			d.opts.Logger.Warn("workflow: completing the workflow row of a merged ticket", "ticket", id, "err", err)
		}
	}
}

// mergedReview reports the first merged review among ticket's stored reviews.
func mergedReview(reviews []state.Review) (string, bool) {
	for _, r := range reviews {
		if r.State == "merged" {
			return r.URL, true
		}
	}
	return "", false
}
