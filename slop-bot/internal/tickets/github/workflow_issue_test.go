package github

import (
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
