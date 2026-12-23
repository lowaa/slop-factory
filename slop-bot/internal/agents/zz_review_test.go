package agents_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type zzReviews struct{ rvs []state.Review }

func (s zzReviews) Check(_ context.Context, _ ident.TicketID, url string) (*state.Review, error) {
	for i := range s.rvs {
		if s.rvs[i].URL == url {
			return &s.rvs[i], nil
		}
	}
	return nil, nil
}
func (s zzReviews) Refresh(context.Context, ident.TicketID) []state.Review { return s.rvs }
func (s zzReviews) RefreshSoon(ident.TicketID)                             {}

var zzSystem = tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}}

// The reviewer read h1; h2 lands; its approve must not cover h2.
func TestZZReviewerApprovesUnseenCommit(t *testing.T) {
	f := newFixture(t, roleCfg)
	f.reviews = zzReviews{[]state.Review{{URL: "https://example.test/pr/1", Head: "h1", State: "open"}}}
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
	f.await(agents.EventFinished, of(dev.ID))
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s2 := f.session()
	f.user(s2)
	rev := f.agentFor(tk.ID)
	require.Equal(t, state.PoolReview, rev.Pool)
	_, err := f.flowChange(ctx, tk.ID, tickets.WorkflowPRHeadMoved{WorkflowEventBase: zzSystem, PR: "https://example.test/pr/1", Head: "h2"}, nil)
	require.NoError(t, err)
	t.Logf("reviewer was told of h2: %v", strings.Contains(f.messageText(rev.ID), "h2"))
	f.roleTurn(s2, func() {
		err = f.mgr.Review(ctx, ident.AgentPrincipal(rev.ID, tk.ID), "approve", "", "h1 looks good")
	})
	wf, gErr := f.workflow(ctx, tk.ID)
	require.NoError(t, gErr)
	assert.Error(t, err, "stage %s approved %v", wf.Stage, wf.Ctx.Approved)
}

// Two open PRs, the dev names one.
func TestZZSubmitHidesSecondPR(t *testing.T) {
	f := newFixture(t, roleCfg)
	f.reviews = zzReviews{[]state.Review{
		{URL: "https://example.test/pr/1", Head: "h1", State: "open", Repo: "app"},
		{URL: "https://example.test/pr/2", Head: "k1", State: "open", Repo: "lib"},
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

// slop-bot dies after ticketing took the submit, before the hand-over.
func TestZZCrashBetweenSubmitAndHandover(t *testing.T) {
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	tk := f.workflowTask("x")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s1 := f.session()
	f.user(s1)
	f.turn(s1, nil)
	dev := f.agentFor(tk.ID)
	f.restartWith(func() {
		by := ident.AgentPrincipal(dev.ID, tk.ID)
		// The change committed with its message; the journal entry is as
		// flow.runPending leaves it after journal.Save.
		_, err := f.tickets.ChangeWorkflow(ctx, by, tk.ID, &tickets.WorkflowChange{
			Event: tickets.WorkflowSubmit{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: dev.ID}},
				PRs: []tickets.PullRequest{{ID: "https://example.test/pr/1", Head: "h1"}}},
			Message: &tickets.NewWorkflowMessage{Body: "Review ticket: HANDOVER"},
		})
		require.NoError(t, err)
	})
	ok := assert.Eventually(t, func() bool {
		f.mgr.Kick()
		a, err := f.state.Agents.LiveForTicket(ctx, tk.ID)
		return err == nil && a.ID != dev.ID && a.Pool == state.PoolReview
	}, 5*time.Second, 50*time.Millisecond, "no reviewer ever started")
	if !ok {
		a, err := f.state.Agents.LiveForTicket(ctx, tk.ID)
		require.NoError(t, err)
		t.Logf("live agent %s (dev was %s) pool %s state %s", a.ID, dev.ID, a.Pool, a.State)
		t.Logf("dev was sent the reviewer's hand-over: %v", strings.Contains(f.messageText(dev.ID), "HANDOVER"))
		wf, _ := f.workflow(ctx, tk.ID)
		done, _ := f.state.WorkflowDeliveries.Delivered(ctx, tk.ID, wf.Messages[0].ID)
		t.Logf("stage %s reviewer %q message marked delivered %v", wf.Stage, wf.Ctx.Reviewer, done)
	}
}

// The user is told twice when the progress write after the effect fails.
func TestZZUserToldTwice(t *testing.T) {
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	tk, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "t", Status: tickets.StatusOpen})
	require.NoError(t, err)
	f.importWorkflow(ctx, &tickets.Workflow{Ticket: tk.ID, Stage: tickets.StageInReview,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, PRs: []tickets.PullRequest{{ID: "pr", Head: "h"}}}})
	// Stand-in for a crash after the effect: its progress can't be saved.
	f.failOn("BEFORE UPDATE ON workflow_journal WHEN NEW.applied > 0")
	_, err = f.flowChange(ctx, tk.ID, tickets.WorkflowPRMerged{WorkflowEventBase: zzSystem, PR: "pr", Head: "h"}, nil)
	require.Error(t, err)
	f.dropFailure()
	f.restartWith(nil)
	msgs, err := f.state.Messages.Log(ctx, &state.LogQuery{Party: state.UserParty, Limit: 100})
	require.NoError(t, err)
	n := 0
	for _, m := range msgs {
		if strings.Contains(m.Body, "was merged before the ticket was approved") {
			n++
		}
	}
	assert.Equal(t, 1, n)
}
