package daemon

import (
	"context"
	"errors"
	"fmt"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// systemEventBase is the actor a forge/system report carries through the
// chart; ticketing checks it against the daemon's user principal.
func systemEventBase() tickets.WorkflowEventBase {
	return tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}}
}

func (d *Daemon) reportPRMerged(ctx context.Context, id ident.TicketID, pr, head string) {
	flow := d.agents.Flow()
	if flow == nil || pr == "" || head == "" {
		return
	}
	wf, err := flow.Of(ctx, id)
	if err != nil || wf == nil {
		return
	}
	if alreadyMerged(wf, pr) {
		d.closeMergedTaskIfNoLead(ctx, id, wf)
		return
	}
	res, err := flow.Change(ctx, ident.UserPrincipal(), id, &tickets.WorkflowChange{
		Event:   tickets.WorkflowPRMerged{WorkflowEventBase: systemEventBase(), PR: pr, Head: head},
		Message: prMergedMessage(wf, id, pr),
	})
	if err != nil {
		if !errors.Is(err, tickets.ErrWorkflowRefused) && !errors.Is(err, tickets.ErrNotFound) {
			d.opts.Logger.Warn("workflow: reporting a merged PR", "ticket", id, "pr", pr, "err", err)
		}
		return
	}
	d.closeMergedTaskIfNoLead(ctx, id, res.Workflow)
}

func alreadyMerged(wf *tickets.Workflow, pr string) bool {
	return prKnown(wf, pr) && !prOpen(wf, pr)
}

func prMergedMessage(wf *tickets.Workflow, id ident.TicketID, pr string) *tickets.NewWorkflowMessage {
	if !willMergeAll(wf, pr) || wf.Ctx.Lead == "" {
		return nil
	}
	return &tickets.NewWorkflowMessage{
		Kind: tickets.WorkflowMessageKindHandover,
		Body: fmt.Sprintf("PR merged for ticket %s. All pull requests are merged; assess the merge and mark the ticket done with `slop-bot ticket set %s --status done --comment \"...\"` (or file/link follow-up if needed).", id, id),
	}
}

func (d *Daemon) closeMergedTaskIfNoLead(ctx context.Context, id ident.TicketID, wf *tickets.Workflow) {
	if wf == nil || wf.Stage != tickets.StageMerging || wf.Ctx.Kind != tickets.WorkflowTask || wf.Ctx.Lead != "" {
		return
	}
	if _, err := d.agents.Flow().Change(ctx, ident.UserPrincipal(), id, &tickets.WorkflowChange{
		Event: tickets.WorkflowMarkDone{WorkflowEventBase: systemEventBase(), Reason: "all pull requests merged"},
	}); err != nil && !errors.Is(err, tickets.ErrWorkflowRefused) {
		d.opts.Logger.Warn("workflow: closing a merged task with no lead", "ticket", id, "err", err)
	}
}

func (d *Daemon) closeNoPRTaskIfNoLead(ctx context.Context, id ident.TicketID, wf *tickets.Workflow) {
	if wf == nil || wf.Stage != tickets.StageApproved || wf.Ctx.Kind != tickets.WorkflowTask || wf.Ctx.Lead != "" {
		return
	}
	if !wf.Ctx.NoPR || len(wf.Ctx.PRs) > 0 {
		return
	}
	if _, err := d.agents.Flow().Change(ctx, ident.UserPrincipal(), id, &tickets.WorkflowChange{
		Event: tickets.WorkflowMarkDone{WorkflowEventBase: systemEventBase(), Reason: "approved with no pull request"},
	}); err != nil && !errors.Is(err, tickets.ErrWorkflowRefused) {
		d.opts.Logger.Warn("workflow: closing an approved no-PR task with no lead", "ticket", id, "err", err)
	}
}

func (d *Daemon) reportPRClosed(ctx context.Context, id ident.TicketID, pr string) {
	flow := d.agents.Flow()
	if flow == nil || pr == "" {
		return
	}
	if _, err := flow.Change(ctx, ident.UserPrincipal(), id, &tickets.WorkflowChange{
		Event: tickets.WorkflowPRClosed{WorkflowEventBase: systemEventBase(), PR: pr},
	}); err != nil && !errors.Is(err, tickets.ErrWorkflowRefused) && !errors.Is(err, tickets.ErrNotFound) {
		d.opts.Logger.Warn("workflow: reporting a closed PR", "ticket", id, "pr", pr, "err", err)
	}
}

func (d *Daemon) reportPROpened(ctx context.Context, id ident.TicketID, pr, head string) {
	flow := d.agents.Flow()
	if flow == nil || pr == "" || head == "" {
		return
	}
	if _, err := flow.Change(ctx, ident.UserPrincipal(), id, &tickets.WorkflowChange{
		Event: tickets.WorkflowPROpened{WorkflowEventBase: systemEventBase(), PR: pr, Head: head},
	}); err != nil && !errors.Is(err, tickets.ErrWorkflowRefused) && !errors.Is(err, tickets.ErrNotFound) {
		d.opts.Logger.Warn("workflow: reporting an opened PR", "ticket", id, "pr", pr, "err", err)
	}
}

func (d *Daemon) reportPRHeadMoved(ctx context.Context, id ident.TicketID, pr, head string) {
	flow := d.agents.Flow()
	if flow == nil || pr == "" || head == "" {
		return
	}
	if _, err := flow.Change(ctx, ident.UserPrincipal(), id, &tickets.WorkflowChange{
		Event: tickets.WorkflowPRHeadMoved{WorkflowEventBase: systemEventBase(), PR: pr, Head: head},
	}); err != nil && !errors.Is(err, tickets.ErrWorkflowRefused) && !errors.Is(err, tickets.ErrNotFound) {
		d.opts.Logger.Warn("workflow: reporting a moved PR head", "ticket", id, "pr", pr, "err", err)
	}
}

func prKnown(wf *tickets.Workflow, pr string) bool {
	for _, p := range wf.Ctx.PRs {
		if p.ID == pr {
			return true
		}
	}
	return false
}

func prOpen(wf *tickets.Workflow, pr string) bool {
	for _, p := range wf.Ctx.PRs {
		if p.ID == pr {
			return !p.Merged && !p.Closed
		}
	}
	return true // a PR the chart hasn't recorded yet may still merge
}

// willMergeAll reports whether reporting pr merged makes every PR merged.
func willMergeAll(wf *tickets.Workflow, pr string) bool {
	if wf == nil {
		return false
	}
	for _, p := range wf.Ctx.PRs {
		if p.ID == pr {
			continue
		}
		if !p.Merged {
			return false
		}
	}
	return true
}
