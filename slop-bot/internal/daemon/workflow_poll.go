package daemon

import (
	"context"

	"github.com/lowaa/slop-factory/slop-bot/internal/githubhook"
	"github.com/lowaa/slop-factory/slop-bot/internal/lifecycle"
)

// The poll backstop refreshes PR reviews for tickets in the review half of
// the workflow when webhooks miss or there is no forge hook configured. The
// GitHub ticketing backend already polls its issues and comments itself.
type noopComponent struct{ name string }

func (n *noopComponent) Name() string                { return n.name }
func (n *noopComponent) Start(context.Context) error { return nil }
func (n *noopComponent) Stop(context.Context) error  { return nil }

func (d *Daemon) workflowPoll() lifecycle.Component {
	every := d.opts.Config.Web.PollInterval.D()
	if !d.opts.Config.Workflow.Enabled || every <= 0 {
		return &noopComponent{name: "workflow poll"}
	}
	repos := make([]string, 0, len(d.opts.Config.Repos))
	for _, r := range d.opts.Config.Repos {
		if r.Project != "" {
			repos = append(repos, r.Project)
		}
	}
	poller := githubhook.NewPoller(githubhook.PollerOptions{
		Interval: every, Clock: d.opts.Clock, Logger: d.opts.Logger, Repos: repos,
		Tick: func(ctx context.Context, _ []string) error {
			if s, ok := d.tickets.(interface{ SyncNow(context.Context) }); ok {
				s.SyncNow(ctx)
			}
			return d.sweepWorkflow(ctx)
		},
	})
	return &pollerComponent{poller: poller}
}

type pollerComponent struct{ poller *githubhook.Poller }

func (p *pollerComponent) Name() string                    { return "workflow poll" }
func (p *pollerComponent) Start(ctx context.Context) error { p.poller.Start(ctx); return nil }
func (p *pollerComponent) Stop(ctx context.Context) error  { return p.poller.Stop(ctx) }

func (d *Daemon) sweepWorkflow(ctx context.Context) error {
	rows, err := d.state.Workflow.List(ctx)
	if err != nil {
		return err
	}
	for _, wf := range rows {
		switch wf.Stage {
		case "in_review", "reviewing", "changes_requested", "approved", "merging":
			reviews := d.reviews.Refresh(ctx, wf.TicketID)
			if url, merged := mergedReview(reviews); merged {
				d.completeMergedTicket(ctx, wf.TicketID, url)
			}
		}
	}
	return nil
}
