package doctor

import (
	"context"
	"fmt"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubwatch"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// checkGitHubWatch says how each repo with watch_github is heard, so that a
// webhook that stopped is noticed.
func (d *Doctor) checkGitHubWatch(ctx context.Context, cfg *config.Config) {
	const g = "github watch"
	var heard map[string]state.GitHubHeard
	for i := range cfg.Repos {
		r := &cfg.Repos[i]
		if !r.WatchGitHub || d.opts.Paths == nil {
			continue
		}
		polled := "polled " + every(githubwatch.Every)
		if !cfg.Web.TakesWebhooks() {
			d.add(g, r.Name, Pass, polled, "")
			continue
		}
		if heard == nil {
			var err error
			if heard, err = state.ReadGitHubHeard(ctx, d.opts.Paths.StateDB()); err != nil {
				d.add(g, "webhook", Warn, "can't tell how the watched repos are heard: "+err.Error(), "restart slop-bot, if it was upgraded and not restarted since")
				return
			}
		}
		h, read := heard[r.Name]
		switch {
		case !read:
			// The watch keeps one record of a project, under one repo's name.
			d.add(g, r.Name, Pass, "not read yet, or read under another repo of the same project", "")
		case h.Delivered.IsZero():
			d.add(g, r.Name, Pass, polled+": no webhook delivery has come", "")
		case githubwatch.Working(&h):
			d.add(g, r.Name, Pass, fmt.Sprintf("by webhook, last delivery %s; also polled %s", at(h.Delivered), every(githubwatch.Backstop)), "")
		default:
			d.add(g, r.Name, Warn, fmt.Sprintf("%s: a poll found something the webhook hadn't announced (%s); its last delivery came %s", polled, at(h.Missed), at(h.Delivered)),
				"on GitHub, look at the webhook's recent deliveries, and that it sends every event docs/github_webhooks.md lists")
		}
	}
}

func every(d time.Duration) string { return fmt.Sprintf("every %d minutes", int(d.Minutes())) }

func at(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }
