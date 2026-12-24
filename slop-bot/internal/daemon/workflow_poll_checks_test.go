package daemon

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// The poll is the backstop when no webhook arrives: it reads the check
// results itself and raises the same notice, through the same dedup, as
// the webhook path.

func TestThePollFindsAFailedRequiredCheckOnAnApprovedPR(t *testing.T) {
	t.Parallel()
	f, _, _, _ := newCheckFixture(t, nil)
	require.NoError(t, f.sweepWorkflow(t.Context()))
	msgs := userInbox(t, f.Daemon)
	require.Len(t, msgs, 1)
	assert.Contains(t, msgs[0].Body, "ci-ok")
	assert.Contains(t, msgs[0].Body, "required check")
}

func TestThePollNoticesAnApprovedPRWhoseDevHasEndedToTheLead(t *testing.T) {
	t.Parallel()
	f, _, _ := newCheckDaemon(t)
	epic := f.workflowTicket("epic", &tickets.Workflow{Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{
		Kind: tickets.WorkflowEpic, Lead: "lead",
	}})
	_, err := f.state.Agents.Create(t.Context(), &state.NewAgent{
		ID: "lead", Ticket: epic, Harness: "claude-code", Driver: "stream-json",
		Pool: state.PoolNormal, State: state.StateStarting, TokenHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	})
	require.NoError(t, err)
	task := addCheckTask(t, f, &tickets.Workflow{
		Stage: tickets.StageApproved, Parent: epic, Epic: epic,
		Ctx: tickets.WorkflowCtx{
			Kind: tickets.WorkflowTask, Lead: "lead",
			PRs: []tickets.PullRequest{{ID: pull12, Head: "h1"}},
		},
	})
	_, err = f.state.Agents.Create(t.Context(), &state.NewAgent{
		ID: "dev", Ticket: task, Harness: "claude-code", Driver: "stream-json",
		Pool: state.PoolNormal, State: state.StateWorking, TokenHash: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	})
	require.NoError(t, err)
	_, err = f.state.Agents.SetState(t.Context(), &state.Transition{Agent: "dev", To: state.StateDone})
	require.NoError(t, err)

	require.NoError(t, f.sweepWorkflow(t.Context()))
	// The running daemon's own periodic sweep may have written to the lead too.
	lead := slices.DeleteFunc(messagesTo(t, f.Daemon, state.AgentParty("lead")), func(m state.Message) bool { return state.IsLeadSweep(&m) })
	require.Len(t, lead, 1)
	assert.Contains(t, lead[0].Body, "ci-ok")
	assert.Empty(t, messagesTo(t, f.Daemon, state.AgentParty("dev")))
	assert.Empty(t, userInbox(t, f.Daemon))
}

func TestThePollIgnoresNonRequiredAndUnfinishedChecks(t *testing.T) {
	t.Parallel()
	f, cf, _, _ := newCheckFixture(t, nil)
	cf.runs["h1"] = []forge.CheckRun{
		{Name: "macos", ID: "2", Status: "completed", Conclusion: "failure", Completed: true},
		{Name: "ci-ok", ID: "1", Status: "in_progress", Conclusion: "failure", Completed: false},
	}
	require.NoError(t, f.sweepWorkflow(t.Context()))
	assert.Empty(t, userInbox(t, f.Daemon))
}

func TestThePollIgnoresRunsOnASupersededCommit(t *testing.T) {
	t.Parallel()
	f, cf, _, _ := newCheckFixture(t, nil)
	// The live head moved on; only the superseded commit has a failed run.
	cf.rv.Head = "h2"
	require.NoError(t, f.sweepWorkflow(t.Context()))
	assert.Empty(t, userInbox(t, f.Daemon))
}

func TestThePollDoesNotNotifyTwiceForTheSameRun(t *testing.T) {
	t.Parallel()
	f, _, _, _ := newCheckFixture(t, nil)
	require.NoError(t, f.sweepWorkflow(t.Context()))
	require.NoError(t, f.sweepWorkflow(t.Context()))
	assert.Len(t, userInbox(t, f.Daemon), 1)
}

func TestThePollCatchesARunTheAPIListsAsFinishedLate(t *testing.T) {
	t.Parallel()
	f, cf, _, _ := newCheckFixture(t, nil)
	// The webhook already said completed, but the API still lists the run
	// as unfinished: the poll waits for the API to catch up.
	cf.runs["h1"] = []forge.CheckRun{{Name: "ci-ok", ID: "1", Status: "in_progress", Conclusion: "failure", Completed: false}}
	require.NoError(t, f.sweepWorkflow(t.Context()))
	assert.Empty(t, userInbox(t, f.Daemon))

	cf.runs["h1"][0].Status = "completed"
	cf.runs["h1"][0].Completed = true
	require.NoError(t, f.sweepWorkflow(t.Context()))
	assert.Len(t, userInbox(t, f.Daemon), 1)
}

func TestAWebhookAndThePollNotifyOnceForTheSameRun(t *testing.T) {
	t.Parallel()
	t.Run("webhook then poll", func(t *testing.T) {
		t.Parallel()
		f, _, _, _ := newCheckFixture(t, nil)
		f.dispatchGitHub(t.Context(), checkEvent("completed", "ci-ok", "failure", "h1"))
		require.Len(t, userInbox(t, f.Daemon), 1)
		require.NoError(t, f.sweepWorkflow(t.Context()))
		assert.Len(t, userInbox(t, f.Daemon), 1)
	})
	t.Run("poll then webhook", func(t *testing.T) {
		t.Parallel()
		f, _, _, _ := newCheckFixture(t, nil)
		require.NoError(t, f.sweepWorkflow(t.Context()))
		require.Len(t, userInbox(t, f.Daemon), 1)
		f.dispatchGitHub(t.Context(), checkEvent("completed", "ci-ok", "failure", "h1"))
		assert.Len(t, userInbox(t, f.Daemon), 1)
	})
}

func TestThePollSurvivesCheckReadErrors(t *testing.T) {
	t.Parallel()
	f, cf, _, _ := newCheckFixture(t, nil)
	cf.checksErr = assert.AnError
	require.NoError(t, f.sweepWorkflow(t.Context()))
	assert.Empty(t, userInbox(t, f.Daemon))
	cf.checksErr = nil
	cf.reviewErr = assert.AnError
	require.NoError(t, f.sweepWorkflow(t.Context()))
	assert.Empty(t, userInbox(t, f.Daemon))
}

func TestThePollSkipsALiveReviewThatIsNoLongerOpen(t *testing.T) {
	t.Parallel()
	f, cf, _, _ := newCheckFixture(t, nil)
	cf.rv.State = forge.StateMerged
	require.NoError(t, f.sweepWorkflow(t.Context()))
	assert.Empty(t, userInbox(t, f.Daemon))
}

func TestThePollFallsBackToTheStoredHeadWhenTheLiveHeadIsEmpty(t *testing.T) {
	t.Parallel()
	f, cf, _, _ := newCheckFixture(t, nil)
	cf.rv.Head = ""
	// The stored head (h1) is what the checks are read under, and what
	// the notice is keyed on.
	cf.runs["h1"] = []forge.CheckRun{{Name: "ci-ok", ID: "1", Status: "completed", Conclusion: "failure", Completed: true}}
	require.NoError(t, f.sweepWorkflow(t.Context()))
	msgs := userInbox(t, f.Daemon)
	require.Len(t, msgs, 1)
	assert.Contains(t, msgs[0].Body, "commit h1")
}

func TestThePollSkipsAReviewWithNoHeadAnywhere(t *testing.T) {
	t.Parallel()
	f, cf, _ := newCheckDaemon(t)
	id := f.workflowTicket("task", &tickets.Workflow{
		Stage: tickets.StageApproved,
		Ctx: tickets.WorkflowCtx{
			Kind: tickets.WorkflowTask,
			PRs:  []tickets.PullRequest{{ID: pull12}},
		},
	})
	stored := &state.Review{Ticket: id, Repo: "app", URL: pull12, Number: 12, State: "open", Verified: true}
	require.NoError(t, f.state.Reviews.Put(t.Context(), stored))
	cf.rv.Head = ""
	require.NoError(t, f.sweepWorkflow(t.Context()))
	assert.Empty(t, userInbox(t, f.Daemon))
}

func TestThePollStopsWhenItsContextIsCancelled(t *testing.T) {
	t.Parallel()
	f, _, id, _ := newCheckFixture(t, nil)
	stored := &state.Review{Ticket: id, Repo: "app", URL: pull12, State: "open", Head: "h1", Verified: true}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	f.sweepChecks(ctx, &tickets.Workflow{Ticket: id}, []state.Review{*stored})
	assert.Empty(t, userInbox(t, f.Daemon))
}

func TestThePollNoticesARerunFailingAgainOnTheSameCommit(t *testing.T) {
	t.Parallel()
	f, cf, _, _ := newCheckFixture(t, nil)
	require.NoError(t, f.sweepWorkflow(t.Context()))
	require.Len(t, userInbox(t, f.Daemon), 1)
	cf.runs["h1"][0].ID = "2"
	require.NoError(t, f.sweepWorkflow(t.Context()))
	assert.Len(t, userInbox(t, f.Daemon), 2)
}
