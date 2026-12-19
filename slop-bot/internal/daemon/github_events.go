package daemon

import (
	"context"
	"fmt"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/githubhook"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// dispatchGitHub is the githubhook dispatcher: it syncs the GitHub issue
// projection now, refreshes reviews for matching tickets and wakes the live
// agent on a ticket when something happened on the forge it should react to.
// The same event can also arrive through the poll backstop, so this is safe
// to repeat.
func (d *Daemon) dispatchGitHub(ctx context.Context, ev githubhook.Event) error {
	if s, ok := d.tickets.(interface{ SyncNow(context.Context) }); ok {
		s.SyncNow(ctx)
	}
	ids := d.githubEventTickets(ctx, ev)
	for _, id := range ids {
		d.reviews.RefreshSoon(id)
		d.notifyGitHubEvent(ctx, id, ev)
	}
	if ev.Kind == "pull_request" && ev.Action == "closed" && ev.Merged {
		d.markMerged(ctx, ev)
	}
	return nil
}

// githubEventTickets resolves the local tickets a delivery touches: a GitHub
// ticketing issue by repository + number, and a workflow ticket whose
// recorded PR URL matches a pull request event.
func (d *Daemon) githubEventTickets(ctx context.Context, ev githubhook.Event) []ident.TicketID {
	var ids []ident.TicketID
	seen := map[ident.TicketID]bool{}
	add := func(id ident.TicketID) {
		if id == "" || seen[id] {
			return
		}
		if _, err := d.tickets.Get(ctx, id); err != nil {
			return
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if repo := d.githubRepoName(ev.Repo); repo != "" {
		for _, num := range []string{ev.IssueNumber, ev.Number} {
			if num != "" {
				add(ident.TicketID(repo + ":" + num))
			}
		}
	}
	rows, err := d.state.Workflow.List(ctx)
	if err != nil {
		d.opts.Logger.Warn("github: listing workflow tickets for a delivery", "err", err)
		return ids
	}
	for _, wf := range rows {
		if (wf.PR != "" && prMatches(wf.PR, ev)) || mergedBranchReview(ctx, d, wf.TicketID, ev) {
			add(wf.TicketID)
		}
	}
	return ids
}

func (d *Daemon) githubRepoName(project string) string {
	project = strings.ToLower(strings.TrimSpace(project))
	if project == "" {
		return ""
	}
	for _, r := range d.live.Current().Repos {
		if strings.ToLower(strings.TrimSpace(r.Project)) == project {
			return r.Name
		}
	}
	return ""
}

// mergedBranchReview matches a PR whose URL wasn't recorded in the workflow
// row (the lead opened it after approval) by its head branch in the ticket's
// stored reviews.
func mergedBranchReview(ctx context.Context, d *Daemon, id ident.TicketID, ev githubhook.Event) bool {
	if ev.Branch == "" {
		return false
	}
	reviews, err := d.state.Reviews.ForTicket(ctx, id)
	if err != nil {
		return false
	}
	for _, r := range reviews {
		if r.Branch == ev.Branch && (ev.Repo == "" || d.githubRepoName(ev.Repo) == r.Repo) {
			return true
		}
	}
	return false
}

func prMatches(pr string, ev githubhook.Event) bool {
	lower := strings.ToLower(strings.TrimRight(pr, "/"))
	if ev.HTMLURL != "" && strings.HasPrefix(strings.ToLower(ev.HTMLURL), lower) {
		return true
	}
	return ev.Repo != "" && ev.PRNumber != "" &&
		strings.Contains(lower, "/"+strings.ToLower(ev.Repo)+"/pull/"+ev.PRNumber)
}

// githubActorIsSelf reports whether a delivery was caused by slop-bot's own
// gh login. Agents post reviews and comments through it; not echoing those
// back to the same agent avoids a loop.
func (d *Daemon) githubActorIsSelf(ev githubhook.Event) bool {
	if ev.Actor == "" {
		return false
	}
	u, ok := d.tickets.(interface{ User() tickets.UserID })
	if !ok {
		return false
	}
	return strings.EqualFold(string(u.User()), ev.Actor)
}

func (d *Daemon) notifyGitHubEvent(ctx context.Context, id ident.TicketID, ev githubhook.Event) {
	if d.githubActorIsSelf(ev) {
		return
	}
	msg := githubEventMessage(id, ev)
	if msg == "" {
		return
	}
	d.agents.NoticeExternal(ctx, id, msg)
}

func githubEventMessage(id ident.TicketID, ev githubhook.Event) string {
	who := ev.Actor
	if who == "" {
		who = "someone"
	}
	switch ev.Kind {
	case "issue_comment", "pull_request_review_comment":
		return githubCommentMessage(id, ev, who)
	case "pull_request_review":
		return githubReviewMessage(id, ev, who)
	case "pull_request":
		return githubPullMessage(id, ev, who)
	case "issues":
		if ev.Action != "" && ev.Action != "edited" {
			return fmt.Sprintf("GitHub issue for ticket %s (#%s) is %s by %s%s", id, ev.Number, ev.Action, who, bodySuffix(ev.Body))
		}
	case "check_run", "workflow_run":
		if ev.Action == "completed" {
			return fmt.Sprintf("GitHub check %q on ticket %s completed: %s (%s)", ev.Title, id, ev.Body, ev.Branch)
		}
	}
	return ""
}

func githubCommentMessage(id ident.TicketID, ev githubhook.Event, who string) string {
	if ev.Action == "created" && ev.CommentBody != "" {
		return fmt.Sprintf("GitHub comment on ticket %s (#%s) by %s:\n\n%s", id, ev.Number, who, ev.CommentBody)
	}
	return ""
}

func githubReviewMessage(id ident.TicketID, ev githubhook.Event, who string) string {
	if ev.Action == "submitted" && ev.ReviewState != "" {
		return fmt.Sprintf("GitHub review on ticket %s (#%s): %s by %s%s", id, ev.Number, strings.ToUpper(ev.ReviewState), who, bodySuffix(ev.Body))
	}
	return ""
}

func githubPullMessage(id ident.TicketID, ev githubhook.Event, who string) string {
	switch ev.Action {
	case "opened", "reopened", "ready_for_review", "synchronize", "closed":
		state := ev.Action
		if ev.Merged {
			state = "merged"
		}
		return fmt.Sprintf("GitHub pull request on ticket %s (#%s) is %s by %s %s", id, ev.Number, state, who, ev.HTMLURL)
	}
	return ""
}

func bodySuffix(body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	if len(body) > 2000 {
		body = body[:2000] + "…"
	}
	return ":\n\n" + body
}

// markMerged moves a workflow ticket to done when its pull request is merged
// on GitHub: the lead may merge outside the daemon's view (on github.com).
func (d *Daemon) markMerged(ctx context.Context, ev githubhook.Event) {
	rows, err := d.state.Workflow.List(ctx)
	if err != nil {
		return
	}
	for _, wf := range rows {
		if wf.PR != "" && prMatches(wf.PR, ev) {
			d.completeMergedTicket(ctx, wf.TicketID, ev.HTMLURL)
			continue
		}
		if mergedBranchReview(ctx, d, wf.TicketID, ev) {
			d.completeMergedTicket(ctx, wf.TicketID, ev.HTMLURL)
		}
	}
}
