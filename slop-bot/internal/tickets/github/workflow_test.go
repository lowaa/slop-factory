package github

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestWorkflowTerminalAndReopenPatchTheGitHubIssue(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts, f := fixture(t)
	s := start(t, opts, f)
	u := ident.UserPrincipal()
	a := example("one/app", 111)
	const get = "GET " + left + "/42"
	f.reply("GET "+left+list, []issue{a})
	f.reply("GET "+right+list, []issue{})
	s.poll(ctx)
	_, err := s.EnsureWorkflow(ctx, u, &tickets.Workflow{
		Ticket: "alpha:42", Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead"},
	})
	require.NoError(t, err)

	// Marking done closes the issue and the next refresh keeps it done.
	done := a
	done.State, done.Reason = "closed", "completed"
	f.reply("PATCH "+left+"/42", done)
	res, err := s.ChangeWorkflow(ctx, u, "alpha:42", &tickets.WorkflowChange{
		Event: tickets.WorkflowMarkDone{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}},
	})
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDone, res.Workflow.Stage)
	assert.Contains(t, f.writes, `PATCH repos/one/app/issues/42 {"state":"closed","state_reason":"completed"}`)
	f.reply(get, done)
	got, err := s.Get(ctx, "alpha:42")
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusDone, got.Status)

	// Reopening through the chart reopens the issue and stays open.
	open := done
	open.State, open.Reason = "open", "reopened"
	f.reply("PATCH "+left+"/42", open)
	res, err = s.ChangeWorkflow(ctx, u, "alpha:42", &tickets.WorkflowChange{
		Event: tickets.WorkflowReopen{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}},
	})
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDevReady, res.Workflow.Stage)
	assert.Contains(t, f.writes, `PATCH repos/one/app/issues/42 {"state":"open","state_reason":"reopened"}`)
	f.reply(get, open)
	got, err = s.Get(ctx, "alpha:42")
	require.NoError(t, err)
	assert.False(t, got.Status.Terminal())
}
