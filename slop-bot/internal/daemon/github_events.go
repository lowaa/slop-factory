package daemon

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubhook"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// handleGitHub works through one repo's webhook deliveries, on the webhook
// queue: it brings the repo's issues up to date once, then acts on each
// event. The same change can also arrive through the poll backstop, so all of
// it is safe to repeat.
func (d *Daemon) handleGitHub(ctx context.Context, repo string, events []githubhook.Event) {
	if s, ok := d.tickets.(interface {
		SyncProject(ctx context.Context, project string)
	}); ok {
		s.SyncProject(ctx, repo)
	}
	for i := range events {
		if ctx.Err() != nil {
			return
		}
		d.dispatchGitHub(ctx, &events[i])
	}
}

// dispatchGitHub refreshes the reviews of the tickets ev touches and tells
// their live agents of it. A merge also goes to the lead: merging is a fact,
// finishing the ticket is the lead's decision.
func (d *Daemon) dispatchGitHub(ctx context.Context, ev *githubhook.Event) {
	inWorkflow := d.githubWorkflowTickets(ctx, ev)
	ids := inWorkflow
	if id := d.githubIssueTicket(ctx, ev); id != "" && !slices.Contains(ids, id) {
		ids = append([]ident.TicketID{id}, ids...)
	}
	for _, id := range ids {
		d.reviews.RefreshSoon(id)
		d.notifyGitHubEvent(ctx, id, ev)
	}
	if ev.Kind == "pull_request" {
		for _, id := range inWorkflow {
			d.reportPullEvent(ctx, id, ev)
		}
	}
}

// reportPullEvent reports a pull request's state to the chart through the
// system actor: merged, head moved and closed each have their own event, so
// the stage, status and effects move in the same ticketing transaction.
func (d *Daemon) reportPullEvent(ctx context.Context, id ident.TicketID, ev *githubhook.Event) {
	flow := d.agents.Flow()
	if flow == nil {
		return
	}
	wf, err := flow.Of(ctx, id)
	if err != nil || wf == nil {
		return
	}
	pr := ev.HTMLURL
	known := false
	for _, p := range wf.Ctx.PRs {
		if ev.HTMLURL == p.ID || ev.IsPull(p.ID) {
			pr, known = p.ID, true
			break
		}
	}
	if ev.Action == "closed" {
		if ev.Merged {
			d.reportPRMerged(ctx, id, pr, ev.HeadSHA)
		} else if known {
			d.reportPRClosed(ctx, id, pr)
		}
		return
	}
	if ev.HeadSHA == "" {
		return
	}
	if known {
		if ev.Action == "synchronize" {
			d.reportPRHeadMoved(ctx, id, pr, ev.HeadSHA)
		}
		return
	}
	switch ev.Action {
	case "opened", "synchronize", "ready_for_review":
		d.reportPROpened(ctx, id, pr, ev.HeadSHA)
	}
}

// githubIssueTicket is the ticket that is the event's GitHub issue, or "".
func (d *Daemon) githubIssueTicket(ctx context.Context, ev *githubhook.Event) ident.TicketID {
	repo, number := d.githubRepoName(ev.Repo), ev.Subject()
	if repo == "" || number == "" {
		return ""
	}
	id := ident.TicketID(repo + ":" + number)
	if _, err := d.tickets.Get(ctx, id); err != nil {
		return ""
	}
	return id
}

// workflowPRConcerns reports whether ev is about a PR wf names. One that is
// an unproven link of the ticket (Reviews.Unproven) doesn't count: a
// slop-bot from before reported every link it had to the row.
func (d *Daemon) workflowPRConcerns(ctx context.Context, wf *tickets.Workflow, ev *githubhook.Event) bool {
	var unproven map[string]bool
	for _, p := range wf.Ctx.PRs {
		if !ev.IsPull(p.ID) && (ev.HTMLURL == "" || p.ID != ev.HTMLURL) {
			continue
		}
		if unproven == nil {
			var err error
			if unproven, err = d.state.Reviews.Unproven(ctx, wf.Ticket); err != nil {
				d.opts.Logger.Warn("github: reading a ticket's unproven links", "ticket", wf.Ticket, "err", err)
				return false
			}
		}
		if !unproven[p.ID] {
			return true
		}
	}
	return false
}

// githubWorkflowTickets are the workflow tickets whose pull request, or
// failing that branch, the event is about.
func (d *Daemon) githubWorkflowTickets(ctx context.Context, ev *githubhook.Event) []ident.TicketID {
	rows := d.workflowRows(ctx)
	var ids []ident.TicketID
	for _, wf := range rows {
		concerned := d.reviewConcerns(ctx, wf.Ticket, ev) || d.workflowPRConcerns(ctx, wf, ev)
		if !concerned {
			continue
		}
		if _, err := d.tickets.Get(ctx, wf.Ticket); err == nil {
			ids = append(ids, wf.Ticket)
		}
	}
	return ids
}

// reviewConcerns matches an event with the ticket's stored reviews, for a PR
// the workflow row doesn't name (the lead opened it after approval).
func (d *Daemon) reviewConcerns(ctx context.Context, id ident.TicketID, ev *githubhook.Event) bool {
	reviews, err := d.state.Reviews.ForTicket(ctx, id)
	if err != nil {
		d.opts.Logger.Warn("github: reading a ticket's reviews for a delivery", "ticket", id, "err", err)
		return false
	}
	return slices.ContainsFunc(reviews, func(r state.Review) bool {
		// One linked before there was evidence may be another slop-bot's
		// PR, of a ticket of the same number.
		if !r.Verified {
			return false
		}
		if ev.PRNumber != "" && r.URL != "" {
			return ev.IsPull(r.URL)
		}
		// A workflow run or a push names no PR, only its branch.
		return ev.OnBranch(r.Branch) && d.githubRepoName(ev.Repo) == r.Repo
	})
}

func (d *Daemon) githubRepoName(project string) string {
	if project == "" {
		return ""
	}
	for _, r := range d.live.Current().Repos {
		if strings.EqualFold(strings.TrimSpace(r.Project), project) {
			return r.Name
		}
	}
	return ""
}

func (d *Daemon) notifyGitHubEvent(ctx context.Context, id ident.TicketID, ev *githubhook.Event) {
	if d.causedByUs(ctx, id, ev) {
		return
	}
	if isFailedCheckEvent(ev) {
		d.notifyFailedChecks(ctx, id, ev)
		return
	}
	heard := d.live.Current().PassesGitHubWords(ev.Repo, ev.Author, ev.Association)
	msg := githubNotice(id, ev, heard)
	if msg == "" {
		return
	}
	if err := d.agents.NoticeExternal(ctx, id, msg); err != nil && !errors.Is(err, agents.ErrNoLiveAgent) {
		d.opts.Logger.Warn("github: telling an agent of an event", "ticket", id, "err", err)
	}
}

// causedByUs reports whether slop-bot or one of its agents caused the event:
// an agent told of its own comment would answer it. Agents usually share the
// user's GitHub login, so the login alone never decides about words, only
// about events that carry none (a push, a PR opened).
func (d *Daemon) causedByUs(ctx context.Context, id ident.TicketID, ev *githubhook.Event) bool {
	switch ev.Kind {
	case "issue_comment":
		return d.markedByAgent(ctx, ev, ev.CommentBody) || d.postedComment(ctx, id, ev.CommentID)
	case "pull_request_review_comment":
		return d.markedByAgent(ctx, ev, ev.CommentBody)
	case "pull_request_review":
		return d.markedByAgent(ctx, ev, ev.Body)
	case "pull_request", "issues":
		return ev.Actor != "" && strings.EqualFold(ev.Actor, d.githubLogin(ctx))
	}
	// A check's result is news, whoever pushed the commit it ran on.
	return false
}

// markedByAgent reports whether text ends with the marker of one of this
// slop-bot's agents. Anyone can copy a marker, so only one posted under the
// agents' own login counts.
func (d *Daemon) markedByAgent(ctx context.Context, ev *githubhook.Event, text string) bool {
	agent := githubhook.MarkedBy(text)
	if agent == "" || ev.Author == "" || !strings.EqualFold(ev.Author, d.githubLogin(ctx)) {
		return false
	}
	_, err := d.state.Agents.Get(ctx, agent)
	return err == nil
}

// postedComment reports whether the comment was posted through slop-bot, by
// an agent's or the user's `ticket comment`. The user's has reached the agent
// already, as the user's.
func (d *Daemon) postedComment(ctx context.Context, id ident.TicketID, comment string) bool {
	s, ok := d.tickets.(interface {
		Posted(ctx context.Context, id ident.TicketID, commentID string) (bool, error)
	})
	if !ok {
		return false
	}
	ours, err := s.Posted(ctx, id, comment)
	if err != nil {
		d.opts.Logger.Warn("github: looking up who posted a comment", "ticket", id, "err", err)
	}
	return ours
}

// githubLogin is the login agents' gh uses, or "" when it can't be told.
func (d *Daemon) githubLogin(ctx context.Context) string {
	if u, ok := d.tickets.(interface{ User() tickets.UserID }); ok {
		return string(u.User())
	}
	login, err := d.ghLogin.get(ctx)
	if err != nil {
		d.opts.Logger.Warn("github: asking gh for its login", "err", err)
	}
	return login
}

// ghLogin asks gh who it is logged in as, once it can say.
type ghLogin struct {
	commands execx.Runner
	mu       sync.Mutex
	login    string
}

func (g *ghLogin) get(ctx context.Context) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.login != "" {
		return g.login, nil
	}
	gh, err := g.commands.LookPath("gh")
	if err != nil {
		return "", err
	}
	res, err := g.commands.Run(ctx, &execx.Command{Path: gh, Args: []string{"api", "user", "--jq", ".login"}})
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return "", errors.New("gh api user: " + strings.TrimSpace(res.Stderr))
	}
	g.login = strings.TrimSpace(res.Stdout)
	return g.login, nil
}
