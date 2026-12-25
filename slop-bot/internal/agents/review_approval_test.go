package agents_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type feedbackReviews struct{ rvs []state.Review }

func (s feedbackReviews) Check(_ context.Context, _ ident.TicketID, url string) (*state.Review, error) {
	for i := range s.rvs {
		if s.rvs[i].URL == url {
			return &s.rvs[i], nil
		}
	}
	return nil, nil
}
func (s feedbackReviews) PullRequest(context.Context, ident.TicketID, string) (*forge.Review, error) {
	return nil, nil
}
func (s feedbackReviews) Refresh(context.Context, ident.TicketID) []state.Review { return s.rvs }
func (s feedbackReviews) RefreshSoon(ident.TicketID)                             {}

var feedbackSystem = tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}}

// reviewing is a task whose reviewer, rev, was started on head h1 of its PR;
// turn runs one turn of it, with mid inside.
func reviewing(t *testing.T) (f *fixture, tk *tickets.Ticket, rev *state.Agent, turn func(mid func())) {
	t.Helper()
	f = newFixture(t, roleCfg)
	f.reviews = feedbackReviews{[]state.Review{{URL: "https://example.test/pr/1", Head: "h1", State: "open", Verified: true}}}
	f.restartWith(nil)
	ctx := context.Background()
	tk = f.workflowTask("x")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s1 := f.session()
	f.user(s1)
	dev := f.agentFor(tk.ID)
	f.roleTurn(s1, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(dev.ID, tk.ID), "submit", "https://example.test/pr/1", "ready"))
	})
	f.await(agents.EventFinished, of(dev.ID))
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s2 := f.session()
	f.user(s2)
	rev = f.agentFor(tk.ID)
	require.Equal(t, state.PoolReview, rev.Pool)
	return f, tk, rev, func(mid func()) { f.roleTurn(s2, mid) }
}

// The reviewer read h1; h2 lands; its approve must not cover h2.
func TestReviewerApprovesUnseenCommit(t *testing.T) {
	f, tk, rev, turn := reviewing(t)
	ctx := context.Background()
	_, err := f.flowChange(ctx, tk.ID, tickets.WorkflowPRHeadMoved{WorkflowEventBase: feedbackSystem, PR: "https://example.test/pr/1", Head: "h2"}, nil)
	require.NoError(t, err)
	t.Logf("reviewer was told of h2: %v", strings.Contains(f.messageText(rev.ID), "h2"))
	turn(func() {
		err = f.mgr.Review(ctx, ident.AgentPrincipal(rev.ID, tk.ID), "approve", "", "h1 looks good")
	})
	wf, gErr := f.workflow(ctx, tk.ID)
	require.NoError(t, gErr)
	assert.Error(t, err, "stage %s approved %v", wf.Stage, wf.Ctx.Approved)
}

// What the reviewer read is unknown, and h2 landed since it started.
func TestApprovalIsRefusedWithoutTheReviewersSavedHeads(t *testing.T) {
	t.Parallel()
	f, tk, rev, turn := reviewing(t)
	ctx := context.Background()
	err := f.stateDB.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewRaw("DELETE FROM review_bases").Exec(ctx)
		return err
	})
	require.NoError(t, err)
	_, err = f.flowChange(ctx, tk.ID, tickets.WorkflowPRHeadMoved{WorkflowEventBase: feedbackSystem, PR: "https://example.test/pr/1", Head: "h2"}, nil)
	require.NoError(t, err)
	turn(func() { err = f.mgr.Review(ctx, ident.AgentPrincipal(rev.ID, tk.ID), "approve", "", "h1 looks good") })
	wf, gErr := f.workflow(ctx, tk.ID)
	require.NoError(t, gErr)
	assert.ErrorIs(t, err, tickets.ErrVersionChanged, "stage %s approved %v", wf.Stage, wf.Ctx.Approved)
}

// Two open PRs, the dev names one.
func TestSubmitHidesSecondPR(t *testing.T) {
	f := newFixture(t, roleCfg)
	f.reviews = feedbackReviews{[]state.Review{
		{URL: "https://example.test/pr/1", Head: "h1", State: "open", Repo: "app", Verified: true},
		{URL: "https://example.test/pr/2", Head: "k1", State: "open", Repo: "lib", Verified: true},
	}}
	f.restartWith(nil)
	ctx := context.Background()
	tk := f.workflowTask("x")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s1 := f.session()
	f.user(s1)
	dev := f.agentFor(tk.ID)
	f.roleTurn(s1, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(dev.ID, tk.ID), "submit", "https://example.test/pr/1", "ready"))
	})
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Len(t, wf.Ctx.PRs, 2, "%+v", wf.Ctx.PRs)
}
