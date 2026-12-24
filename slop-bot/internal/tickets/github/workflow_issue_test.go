package github

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// The issue is closed on GitHub (a "Fixes #42" merge, or gh issue close).
func TestIssueClosedOnGitHub(t *testing.T) {
	ctx := t.Context()
	s, f, a := setupWorkflowIssue(t)
	done := a
	done.State, done.Reason = "closed", "completed"
	f.reply("GET "+left+"/42", done)
	tk, err := s.Get(ctx, "alpha:42")
	require.NoError(t, err)
	wf, err := s.GetWorkflow(ctx, "alpha:42")
	require.NoError(t, err)
	assert.False(t, tk.Status == tickets.StatusDone && wf.Stage != tickets.StageDone, "status %s, stage %s", tk.Status, wf.Stage)
}

// A person reopens the GitHub issue after the workflow row finished.
func TestIssueReopenedOnGitHubBecomesAChartEvent(t *testing.T) {
	ctx := t.Context()
	s, f, a := setupWorkflowIssue(t)
	closed := a
	closed.State, closed.Reason, closed.Updated = "closed", "completed", time.Unix(120, 0).UTC()
	f.reply("GET "+left+"/42", closed)
	_, err := s.Get(ctx, "alpha:42")
	require.NoError(t, err)
	wf, err := s.GetWorkflow(ctx, "alpha:42")
	require.NoError(t, err)
	require.Equal(t, tickets.StageDone, wf.Stage)

	reopened := closed
	reopened.State, reopened.Reason, reopened.Updated = "open", "reopened", time.Unix(200, 0).UTC()
	f.reply("GET "+left+"/42", reopened)
	tk, err := s.Get(ctx, "alpha:42")
	require.NoError(t, err)
	wf, err = s.GetWorkflow(ctx, "alpha:42")
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDevReady, wf.Stage)
	assert.Equal(t, tickets.StatusOpen, tk.Status)

	// A stale open read after our own close must not reopen the finished row.
	s2, f2, a2 := setupWorkflowIssue(t)
	closed2 := a2
	closed2.State, closed2.Reason = "closed", "completed"
	f2.reply("PATCH "+left+"/42", closed2)
	f2.reply("GET "+left+"/42", a2)
	_, err = s2.ChangeWorkflow(ctx, ident.UserPrincipal(), "alpha:42", &tickets.WorkflowChange{
		Event: tickets.WorkflowMarkDone{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}},
	})
	require.NoError(t, err)
	tk, err = s2.Get(ctx, "alpha:42")
	require.NoError(t, err)
	wf, err = s2.GetWorkflow(ctx, "alpha:42")
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDone, wf.Stage)
	assert.Equal(t, tickets.StatusDone, tk.Status)
}

func TestIssueClosedOnAnEpicWithChildrenGoesBackOpen(t *testing.T) {
	ctx := t.Context()
	opts, f := fixture(t)
	s := start(t, opts, f)
	a := example("one/app", 111)
	epicIssue := a
	epicIssue.ID, epicIssue.Number = 112, 43
	f.reply("GET "+left+list, []issue{a, epicIssue})
	f.reply("GET "+right+list, []issue{})
	s.poll(ctx)
	u := ident.UserPrincipal()
	_, err := s.ImportWorkflow(ctx, u, &tickets.Workflow{
		Ticket: "alpha:43", Stage: tickets.StageLeadWorking,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead"},
	})
	require.NoError(t, err)
	_, err = s.ImportWorkflow(ctx, u, &tickets.Workflow{
		Ticket: "alpha:42", Stage: tickets.StageDevReady, Parent: "2", Epic: "2",
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	route, _, err := s.route("alpha:42")
	require.NoError(t, err)
	closed := example("one/app", 111)
	closed.State, closed.Reason = "closed", "completed"
	f.reply("PATCH "+left+"/42", closed)
	require.NoError(t, s.markIssueDone(ctx, route, &closed, "alpha:43"))
	assert.Contains(t, f.writes, `PATCH repos/one/app/issues/42 {"state":"open","state_reason":"reopened"}`)

	// A refused reopen is ignored; markIssueDone returns a real failure.
	require.NoError(t, s.reopenIssue(ctx, "alpha:42"))
	require.Error(t, s.markIssueDone(ctx, route, &issue{Number: 42}, "does-not-exist"))
}

func TestWorkflowIssueChangeErrorPathsAndCancelledStage(t *testing.T) {
	ctx := t.Context()
	s, f, a := setupWorkflowIssue(t)
	route, _, err := s.route("alpha:42")
	require.NoError(t, err)
	// No workflow row: nothing to change and no override.
	_, override, err := s.workflowIssueChange(ctx, route, &issue{Number: 42, State: "open"}, "missing", &tickets.Workflow{Stage: tickets.StageDevReady})
	require.NoError(t, err)
	assert.False(t, override)
	// A failed close and a failed reopen surface their errors.
	closed := a
	closed.State, closed.Reason = "closed", "completed"
	_, _, err = s.workflowIssueChange(ctx, route, &closed, "missing", &tickets.Workflow{Stage: tickets.StageDevReady})
	require.Error(t, err)
	reopened := a
	reopened.State, reopened.Reason, reopened.Updated = "open", "reopened", time.Unix(300, 0).UTC()
	_, _, err = s.workflowIssueChange(ctx, route, &reopened, "missing", &tickets.Workflow{Stage: tickets.StageDone})
	require.Error(t, err)

	// A cancelled row pins the local status, and a wrong-repo PATCH reply
	// fails the check in markIssueDone.
	cancelledIssue := a
	cancelledIssue.State, cancelledIssue.Reason = "closed", "not_planned"
	f.reply("GET "+left+"/42"+blocking, []issue{})
	f.reply("PATCH "+left+"/42", cancelledIssue)
	res, err := s.ChangeWorkflow(ctx, ident.UserPrincipal(), "alpha:42", &tickets.WorkflowChange{
		Event: tickets.WorkflowCancel{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}, WithChildren: true},
	})
	require.NoError(t, err)
	t.Log("after cancel", res.Workflow.Stage)
	staleOpen := a
	staleOpen.State, staleOpen.Reason, staleOpen.Updated = "open", "", time.Unix(1, 0).UTC()
	status, override, err := s.workflowIssueChange(ctx, route, &staleOpen, "alpha:42", res.Workflow)
	require.NoError(t, err)
	assert.True(t, override)
	assert.Equal(t, tickets.StatusCancelled, status)
}

func TestNotPlannedCloseOnActiveWorkflowCancelsThroughTheChart(t *testing.T) {
	ctx := t.Context()
	s, _, a := setupWorkflowIssue(t)
	route, _, err := s.route("alpha:42")
	require.NoError(t, err)
	wf, err := s.GetWorkflow(ctx, "alpha:42")
	require.NoError(t, err)
	closed := a
	closed.State, closed.Reason = "closed", "not_planned"
	status, override, err := s.workflowIssueChange(ctx, route, &closed, "alpha:42", wf)
	require.NoError(t, err)
	assert.True(t, override)
	assert.Equal(t, tickets.StatusCancelled, status)
	got, err := s.GetWorkflow(ctx, "alpha:42")
	require.NoError(t, err)
	assert.Equal(t, tickets.StageCancelled, got.Stage)
}

func TestNotPlannedCloseOnAnEpicWithChildrenGoesBackOpen(t *testing.T) {
	ctx := t.Context()
	opts, f := fixture(t)
	s := start(t, opts, f)
	a := example("one/app", 111)
	epicIssue := a
	epicIssue.ID, epicIssue.Number = 112, 43
	f.reply("GET "+left+list, []issue{a, epicIssue})
	f.reply("GET "+right+list, []issue{})
	s.poll(ctx)
	u := ident.UserPrincipal()
	_, err := s.ImportWorkflow(ctx, u, &tickets.Workflow{
		Ticket: "alpha:43", Stage: tickets.StageLeadWorking,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead"},
	})
	require.NoError(t, err)
	_, err = s.ImportWorkflow(ctx, u, &tickets.Workflow{
		Ticket: "alpha:42", Stage: tickets.StageDevReady, Parent: "2", Epic: "2",
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	route, _, err := s.route("alpha:43")
	require.NoError(t, err)
	closed := epicIssue
	closed.State, closed.Reason = "closed", "not_planned"
	opened := closed
	opened.State, opened.Reason = "open", "reopened"
	f.reply("PATCH "+left+"/43", opened)
	require.NoError(t, s.markIssueTerminal(ctx, route, &closed, "alpha:43", tickets.StatusCancelled))
	assert.Contains(t, f.writes, `PATCH repos/one/app/issues/43 {"state":"open","state_reason":"reopened"}`)
	wf, err := s.GetWorkflow(ctx, "alpha:43")
	require.NoError(t, err)
	assert.Equal(t, tickets.StageLeadWorking, wf.Stage)
}

func TestWorkflowIssueChangeMissingRowErrorsAndPatchFailure(t *testing.T) {
	ctx := t.Context()
	opts, f := fixture(t)
	s := start(t, opts, f)
	a := example("one/app", 111)
	epicIssue := a
	epicIssue.ID, epicIssue.Number = 112, 43
	f.reply("GET "+left+list, []issue{a, epicIssue})
	f.reply("GET "+right+list, []issue{})
	s.poll(ctx)
	u := ident.UserPrincipal()
	_, err := s.ImportWorkflow(ctx, u, &tickets.Workflow{
		Ticket: "alpha:43", Stage: tickets.StageLeadWorking,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead"},
	})
	require.NoError(t, err)
	_, err = s.ImportWorkflow(ctx, u, &tickets.Workflow{
		Ticket: "alpha:42", Stage: tickets.StageDevReady, Parent: "2", Epic: "2",
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	route42, _, err := s.route("alpha:42")
	require.NoError(t, err)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, _, err = s.workflowIssueChange(canceled, route42, &a, "alpha:42", &tickets.Workflow{Stage: tickets.StageDevReady})
	require.Error(t, err)

	// A refused cancel on an epic with a child puts the issue back; a failed
	// PATCH surfaces its error.
	route43, _, err := s.route("alpha:43")
	require.NoError(t, err)
	f.reply("PATCH "+left+"/43", errors.New("offline"))
	require.Error(t, s.markIssueTerminal(ctx, route43, &epicIssue, "alpha:43", tickets.StatusCancelled))
}

func TestAFinishedTicketWithAPendingChangeIsLeftAlone(t *testing.T) {
	ctx := t.Context()
	s, f, a := setupWorkflowIssue(t)
	closed := a
	closed.State, closed.Reason, closed.Updated = "closed", "completed", time.Unix(120, 0).UTC()
	f.reply("GET "+left+"/42", closed)
	_, err := s.Get(ctx, "alpha:42")
	require.NoError(t, err)
	wf, err := s.GetWorkflow(ctx, "alpha:42")
	require.NoError(t, err)
	require.Equal(t, tickets.StageDone, wf.Stage)

	reopened := closed
	reopened.State, reopened.Reason = "open", "reopened"
	reopened.Updated = wf.UpdatedAt.Add(time.Hour)
	s.pending = func(context.Context, ident.TicketID) (bool, error) { return true, nil }
	r, _, err := s.route("alpha:42")
	require.NoError(t, err)
	before := len(f.writes)
	status, override, err := s.workflowIssueChange(ctx, r, &reopened, "alpha:42", wf)
	require.NoError(t, err)
	assert.True(t, override)
	assert.Equal(t, tickets.StatusDone, status)
	assert.Equal(t, before, len(f.writes), "a pending close leaves the issue alone")
	wf, err = s.GetWorkflow(ctx, "alpha:42")
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDone, wf.Stage)

	s.pending = func(context.Context, ident.TicketID) (bool, error) { return false, errors.New("boom") }
	_, _, err = s.workflowIssueChange(ctx, r, &reopened, "alpha:42", wf)
	require.Error(t, err)
}
