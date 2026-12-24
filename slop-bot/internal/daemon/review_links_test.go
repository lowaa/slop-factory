package daemon

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/reviews"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// linksForge answers the forge's questions from what a test gives it, by
// URL: a review, or the error the forge gave for it.
type linksForge struct {
	forge.Forge
	byURL map[string]*forge.Review
	errs  map[string]error
}

func (l *linksForge) Review(_ context.Context, _ *forge.Project, url string) (*forge.Review, error) {
	if err := l.errs[url]; err != nil {
		return nil, err
	}
	return l.byURL[url], nil
}

func (l *linksForge) Resolve(string, *forge.Setting) (forge.Forge, *forge.Project, error) {
	return l, &forge.Project{Host: "github.com", Path: "owner/app"}, nil
}

// noGit stands in for a clone that can say nothing: no review in these
// tests is judged by its commits.
type noGit struct{}

func (noGit) Run(context.Context, string, ...string) (string, error) {
	return "", errors.New("git: not asked in this test")
}

// linkChecker is the daemon's job over fake's answers, on the forgeDaemon's
// own tickets and state. A Daemon of its own, so the running one's review
// service isn't replaced under it.
func (f *forgeDaemon) linkChecker(fake *linksForge) *Daemon {
	f.t.Helper()
	svc := reviews.New(&reviews.Options{
		Store: f.state.Reviews, Agents: f.state.Agents, Names: f.names, Repos: f.live,
		Git: noGit{}, Forges: fake, Logger: f.opts.Logger, Clock: f.opts.Clock,
	})
	f.t.Cleanup(svc.Close)
	return &Daemon{opts: f.opts, state: f.state, tickets: f.tickets, reviews: svc}
}

func (f *forgeDaemon) link(id ident.TicketID, url string, number int) *state.Review {
	f.t.Helper()
	r := &state.Review{Ticket: id, Repo: "app", URL: url, Number: number, State: "open"}
	require.NoError(f.t, f.state.Reviews.Put(f.t.Context(), r))
	return r
}

func (f *forgeDaemon) commentsOn(id ident.TicketID) []string {
	f.t.Helper()
	tk, err := f.tickets.Get(f.t.Context(), id)
	require.NoError(f.t, err)
	var out []string
	for _, c := range tk.Comments {
		out = append(out, c.Body)
	}
	return out
}

func TestRecheckingReviewLinksTellsATicketOfOnlyTheLinkItLost(t *testing.T) {
	t.Parallel()
	f := newForgeDaemon(t, "")
	const (
		otherURL = "https://github.com/owner/app/pull/30"
		keptURL  = "https://github.com/owner/app/pull/31"
		doneURL  = "https://github.com/owner/app/pull/32"
	)
	// pull12 merges a branch under f.ticket's store-named prefix, which
	// proves its link.
	prefix, err := f.names.Prefix(t.Context(), f.ticket)
	require.NoError(t, err)
	require.NotEqual(t, "slop-bot/t"+string(f.ticket)+"/", prefix, "the daemon's store has an id")
	f.link(f.ticket, pull12, 12)
	lost := f.task("lost", "")
	f.link(lost, otherURL, 30)
	unsure := f.task("unsure", "")
	f.link(unsure, keptURL, 31)
	finished := f.task("finished", "")
	f.link(finished, doneURL, 32)
	f.cancel(finished)

	fake := &linksForge{
		byURL: map[string]*forge.Review{
			pull12:   {URL: pull12, Number: 12, Branch: prefix + "work"},
			otherURL: {URL: otherURL, Number: 30},
			doneURL:  {URL: doneURL, Number: 32},
		},
		errs: map[string]error{keptURL: errors.New("forge is down")},
	}
	require.NoError(t, f.linkChecker(fake).recheckReviewLinks(t.Context()))

	msgs := f.commentsOn(lost)
	require.Len(t, msgs, 1)
	assert.Contains(t, msgs[0], otherURL)
	assert.Contains(t, msgs[0], "`slop-bot branches "+string(lost)+"`")
	assert.Empty(t, f.commentsOn(f.ticket), "a verified link is no news")
	assert.Empty(t, f.commentsOn(unsure), "a link kept unverified is no news")
	assert.Empty(t, f.commentsOn(finished), "a finished ticket's link is history")

	dropped, err := f.state.Reviews.Dropped(t.Context())
	require.NoError(t, err)
	require.Len(t, dropped, 1)
	assert.Equal(t, lost, dropped[0].Ticket)
	left, err := f.state.Reviews.Unverified(t.Context())
	require.NoError(t, err)
	assert.Len(t, left, 2, "the kept and the finished ticket's are as they were")

	require.NoError(t, f.linkChecker(fake).recheckReviewLinks(t.Context()))
	assert.Len(t, f.commentsOn(lost), 1, "a link already dropped isn't told again")
}

func TestRecheckingReviewLinksOfAnUnreadableTicketLeavesThemAlone(t *testing.T) {
	t.Parallel()
	f := newForgeDaemon(t, "")
	f.link("999999", "https://github.com/owner/app/pull/40", 40)
	fake := &linksForge{byURL: map[string]*forge.Review{}}
	require.NoError(t, f.linkChecker(fake).recheckReviewLinks(t.Context()))
	dropped, err := f.state.Reviews.Dropped(t.Context())
	require.NoError(t, err)
	assert.Empty(t, dropped)
}

// The poll reports a ticket's open review to its workflow only once the link
// is proven: until then it may be another slop-bot's ticket's PR, which
// would then count as this ticket's own.
func TestOnlyAVerifiedLinkJoinsTheWorkflow(t *testing.T) {
	t.Parallel()
	f := newForgeDaemon(t, "")
	ctx := t.Context()
	id := f.task("in review", "")
	prs := func() []tickets.PullRequest {
		wf, err := f.tickets.GetWorkflow(ctx, id)
		require.NoError(t, err)
		return wf.Ctx.PRs
	}
	wf, err := f.tickets.GetWorkflow(ctx, id)
	require.NoError(t, err)
	link := state.Review{Ticket: id, Repo: "app", URL: pull12, Number: 12, State: "open", Head: "h1"}

	f.sweepTicket(ctx, wf, []state.Review{link})
	assert.Empty(t, prs(), "an unverified link joins no workflow")

	link.Verified = true
	f.sweepTicket(ctx, wf, []state.Review{link})
	got := prs()
	require.Len(t, got, 1)
	assert.Equal(t, pull12, got[0].ID)
}
