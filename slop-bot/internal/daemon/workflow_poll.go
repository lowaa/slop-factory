package daemon

import (
	"context"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubhook"
	"github.com/lowaa/slop-factory/slop-bot/internal/lifecycle"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// The poll backstop refreshes PR reviews for tickets in the review half of
// the workflow when webhooks miss or there is no forge hook configured, and
// reads their check results the same way, so a failed required check is
// noticed without a webhook. The GitHub ticketing backend already polls
// its issues and comments itself.
type noopComponent struct{ name string }

func (n *noopComponent) Name() string                { return n.name }
func (n *noopComponent) Start(context.Context) error { return nil }
func (n *noopComponent) Stop(context.Context) error  { return nil }

func (d *Daemon) workflowPoll() lifecycle.Component {
	every := d.opts.Config.Web.PollInterval.D()
	if every <= 0 || d.agents.Flow() == nil {
		return &noopComponent{name: "workflow poll"}
	}
	repos := make([]string, 0, len(d.opts.Config.Repos))
	for _, r := range d.opts.Config.Repos {
		if r.Project != "" {
			repos = append(repos, r.Project)
		}
	}
	tick := func(ctx context.Context, _ []string) error {
		if !d.live.Current().Workflow.Enabled && len(d.workflowRows(ctx)) == 0 {
			return nil
		}
		if s, ok := d.tickets.(interface{ SyncNow(context.Context) }); ok {
			s.SyncNow(ctx)
		}
		return d.sweepWorkflow(ctx)
	}
	poller := githubhook.NewPoller(githubhook.PollerOptions{
		Interval: every, Clock: d.opts.Clock, Logger: d.opts.Logger, Repos: repos, Tick: tick,
	})
	return &pollerComponent{poller: poller, tick: tick}
}

type pollerComponent struct {
	poller *githubhook.Poller
	tick   func(context.Context, []string) error
}

func (p *pollerComponent) Name() string                    { return "workflow poll" }
func (p *pollerComponent) Start(ctx context.Context) error { p.poller.Start(ctx); return nil }
func (p *pollerComponent) Stop(ctx context.Context) error  { _ = p.poller.Stop(ctx); return nil }
func (p *pollerComponent) Tick(ctx context.Context) error  { return p.tick(ctx, nil) }

// sweepWorkflow reports the forge's view of each active workflow ticket's
// pull requests through the chart (merged, head moved, closed), so a missed
// webhook still moves the stage the way the chart decides.
func (d *Daemon) sweepWorkflow(ctx context.Context) error {
	if d.agents.Flow() == nil {
		return nil
	}
	for _, wf := range d.workflowRows(ctx) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if sweepableStage(wf.Stage) {
			reviews := d.reviews.Refresh(ctx, wf.Ticket)
			d.sweepTicket(ctx, wf, reviews)
			d.sweepChecks(ctx, wf, reviews)
		}
		if cur, err := d.agents.Flow().Of(ctx, wf.Ticket); err == nil && cur != nil {
			d.closeMergedTaskIfNoLead(ctx, wf.Ticket, cur)
			d.closeNoPRTaskIfNoLead(ctx, wf.Ticket, cur)
		}
	}
	return ctx.Err()
}

func sweepableStage(stage tickets.Stage) bool {
	switch stage {
	case tickets.StageInReview, tickets.StageReviewing, tickets.StageChangesRequested,
		tickets.StageApproved, tickets.StageDevWorking:
		return true
	default:
		return false
	}
}

func (d *Daemon) sweepTicket(ctx context.Context, wf *tickets.Workflow, reviews []state.Review) {
	for _, rv := range reviews {
		// An unverified link may be another slop-bot's ticket's PR: it
		// joins no workflow.
		if rv.State != "open" || rv.URL == "" || rv.Head == "" || !rv.Verified {
			continue
		}
		if !prKnown(wf, rv.URL) {
			d.reportPROpened(ctx, wf.Ticket, rv.URL, rv.Head)
		}
	}
	for _, pr := range wf.Ctx.PRs {
		if pr.Merged || pr.Closed {
			continue
		}
		d.sweepPR(ctx, wf, pr, reviews)
	}
}

func (d *Daemon) sweepPR(ctx context.Context, wf *tickets.Workflow, pr tickets.PullRequest, reviews []state.Review) {
	for _, rv := range reviews {
		// The row may name a link from before there was evidence, which may
		// be another slop-bot's ticket's PR: its state moves nothing.
		if rv.URL != pr.ID || !rv.Verified {
			continue
		}
		d.reportReviewState(ctx, wf.Ticket, pr, rv)
		return
	}
}

// sweepChecks reads the check results of each open, verified review the
// poll just refreshed and raises a failed-check notice for every failed
// required check on the review's current head commit. It goes through the
// same notice path and durable dedup as the webhook path, so a failure
// both paths see notifies once, and it runs on every tick: a read error
// only logs, and the next tick retries. The review is read live, so runs
// on a superseded commit are never noticed, and only finished runs count.
func (d *Daemon) sweepChecks(ctx context.Context, wf *tickets.Workflow, reviews []state.Review) {
	for _, stored := range reviews {
		if ctx.Err() != nil {
			return
		}
		if stored.State != "open" || stored.URL == "" || !stored.Verified {
			continue
		}
		d.sweepCheckReview(ctx, wf.Ticket, stored)
	}
}

func (d *Daemon) sweepCheckReview(ctx context.Context, id ident.TicketID, stored state.Review) {
	rv, err := d.reviews.ReviewURL(ctx, stored.Repo, stored.URL)
	if err != nil {
		d.opts.Logger.Warn("poll: reading a PR for its check results", "ticket", id, "pr", stored.URL, "err", err)
		return
	}
	if rv == nil || rv.State != forge.StateOpen {
		return
	}
	head := rv.Head
	if head == "" {
		head = stored.Head
	}
	if head == "" {
		return
	}
	if rv.Head != head {
		// Checks reads runs by head commit, and the forge rejects an
		// empty head: hand it the resolved one, not the live review's.
		resolved := *rv
		resolved.Head = head
		rv = &resolved
	}
	res, err := d.reviews.Checks(ctx, stored.Repo, rv)
	if err != nil {
		d.opts.Logger.Warn("poll: reading check results", "ticket", id, "pr", rv.URL, "err", err)
		return
	}
	for _, run := range failedRuns(res) {
		if err := d.noticeFailedCheck(ctx, id, rv.URL, head, run, requiredKnown(res)); err != nil {
			d.opts.Logger.Warn("poll: delivering a failed check notice", "ticket", id, "pr", rv.URL, "check", run.Name, "err", err)
		}
	}
}

func (d *Daemon) reportReviewState(ctx context.Context, id ident.TicketID, pr tickets.PullRequest, rv state.Review) {
	switch rv.State {
	case "merged":
		head := rv.Head
		if head == "" {
			head = pr.Head
		}
		d.reportPRMerged(ctx, id, pr.ID, head)
	case "closed":
		d.reportPRClosed(ctx, id, pr.ID)
	case "open":
		if rv.Head != "" && rv.Head != pr.Head {
			d.reportPRHeadMoved(ctx, id, pr.ID, rv.Head)
		}
	}
}
