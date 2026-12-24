package daemon

import (
	"context"
	"errors"
	"fmt"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// escalateMergedTicket wakes the epic's lead when a child's PR merges; the
// lead assesses the merge and decides whether the ticket is done (and
// whether a deploy/follow-up ticket is needed). It does NOT move the ticket
// to done itself: merging a PR is a fact, closing the ticket is a decision.
func (d *Daemon) escalateMergedTicket(ctx context.Context, id ident.TicketID, prURL string) {
	t, err := d.tickets.Get(ctx, id)
	if err != nil || t.Status.Terminal() {
		return
	}
	wf, err := d.state.Workflow.Find(ctx, id)
	if err != nil || wf == nil || wf.Stage == "done" || wf.Stage == "merging" {
		return
	}
	wf.Stage, wf.Role = "merging", ""
	if err := d.state.Workflow.Upsert(ctx, wf); err != nil {
		d.opts.Logger.Warn("workflow: recording a merged ticket awaiting the lead", "ticket", id, "err", err)
		return
	}
	epic := wf.EpicID
	if epic == "" {
		epic = t.Parent
	}
	link := prURL
	if link == "" {
		link = "(PR url not recorded)"
	}
	msg := fmt.Sprintf("PR merged for ticket %s (%q): %s\n\nAssess the merge. If the ticket is done, mark it done with `slop-bot ticket set %s --status done --comment \"...\"`; if follow-up is needed, file/link it. The ticket is now in workflow stage merging.",
		id, t.Title, link, id)
	if epic != "" {
		err := d.agents.NoticeExternal(ctx, epic, msg)
		if err == nil {
			return
		}
		if !errors.Is(err, agents.ErrNoLiveAgent) {
			d.opts.Logger.Warn("workflow: waking the lead about a merged PR", "ticket", id, "epic", epic, "err", err)
		}
	}
	d.escalateMergedNoLead(ctx, id, msg)
}

// escalateMergedNoLead leaves a durable ticket comment when there's no live
// lead agent to wake, so the person can settle it.
func (d *Daemon) escalateMergedNoLead(ctx context.Context, id ident.TicketID, msg string) {
	if _, err := d.tickets.Comment(ctx, ident.UserPrincipal(), id, msg); err != nil {
		d.opts.Logger.Warn("workflow: recording a merged PR with no live lead", "ticket", id, "err", err)
	}
}

// mergedReview reports the first merged review among ticket's stored
// reviews that is shown to be its own: one linked before there was evidence
// may be another slop-bot's ticket of the same number.
func mergedReview(reviews []state.Review) (string, bool) {
	for _, r := range reviews {
		if r.State == "merged" && r.Verified {
			return r.URL, true
		}
	}
	return "", false
}
