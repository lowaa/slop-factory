package github

import (
	"context"
	"errors"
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

func setupWorkflowIssue(t *testing.T) (*System, *script, issue) {
	t.Helper()
	opts, f := fixture(t)
	s := start(t, opts, f)
	u := ident.UserPrincipal()
	a := example("one/app", 111)
	f.reply("GET "+left+list, []issue{a})
	f.reply("GET "+right+list, []issue{})
	s.poll(t.Context())
	_, err := s.EnsureWorkflow(t.Context(), u, &tickets.Workflow{
		Ticket: "alpha:42", Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead"},
	})
	require.NoError(t, err)
	return s, f, a
}

func TestWorkflowStatusErrorPathsAndCancel(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	u := ident.UserPrincipal()
	done := tickets.WorkflowChange{Event: tickets.WorkflowMarkDone{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}}}

	t.Run("invalid change and refused event", func(t *testing.T) {
		s, f, _ := setupWorkflowIssue(t)
		_, err := s.ChangeWorkflow(ctx, u, "alpha:42", nil)
		require.ErrorIs(t, err, tickets.ErrInvalid)
		_, err = s.ChangeWorkflow(ctx, u, "alpha:42", &tickets.WorkflowChange{
			Event: tickets.WorkflowReopen{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}},
		})
		require.ErrorIs(t, err, tickets.ErrWorkflowRefused)
		// A non-terminal stage change leaves the GitHub issue alone.
		_, err = s.ChangeWorkflow(ctx, u, "alpha:42", &tickets.WorkflowChange{
			Event: tickets.WorkflowAppoint{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}}, Role: tickets.RoleLead, Agent: "lead2"},
		})
		require.NoError(t, err)
		assert.Empty(t, f.writes)
	})
	t.Run("cancel patches not_planned", func(t *testing.T) {
		s, f, a := setupWorkflowIssue(t)
		closed := a
		closed.State, closed.Reason = "closed", "not_planned"
		f.reply("GET "+left+"/42"+blocking, []issue{})
		f.reply("PATCH "+left+"/42", closed)
		res, err := s.ChangeWorkflow(ctx, u, "alpha:42", &tickets.WorkflowChange{
			Event: tickets.WorkflowCancel{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}},
		})
		require.NoError(t, err)
		assert.Equal(t, tickets.StageCancelled, res.Workflow.Stage)
		assert.Contains(t, f.writes, `PATCH repos/one/app/issues/42 {"state":"closed","state_reason":"not_planned"}`)
	})
	t.Run("patch failure and bad responses", func(t *testing.T) {
		s, f, _ := setupWorkflowIssue(t)
		f.reply("PATCH "+left+"/42", errors.New("boom"))
		_, err := s.ChangeWorkflow(ctx, u, "alpha:42", &done)
		require.ErrorContains(t, err, "boom")

		s, f, a := setupWorkflowIssue(t)
		wrong := a
		wrong.Number = 43
		f.reply("PATCH "+left+"/42", wrong)
		_, err = s.ChangeWorkflow(ctx, u, "alpha:42", &done)
		require.ErrorIs(t, err, tickets.ErrNotFound)

		s, f, _ = setupWorkflowIssue(t)
		f.reply("PATCH "+left+"/42", a) // still open while the stage is done
		_, err = s.ChangeWorkflow(ctx, u, "alpha:42", &done)
		require.ErrorIs(t, err, tickets.ErrVersionChanged)

		// A permanent refusal is not an unknown outcome: the caller can end
		// the journal entry and tell the user instead of retrying forever.
		s, f, _ = setupWorkflowIssue(t)
		f.reply("PATCH "+left+"/42", errors.New("gh: Not Found (HTTP 404)"))
		_, err = s.ChangeWorkflow(ctx, u, "alpha:42", &done)
		require.ErrorIs(t, err, tickets.ErrNotFound)
		assert.False(t, errors.Is(err, tickets.ErrOutcomeUnknown))

		s, f, _ = setupWorkflowIssue(t)
		f.reply("PATCH "+left+"/42", errors.New("gh: Forbidden (HTTP 403)"))
		_, err = s.ChangeWorkflow(ctx, u, "alpha:42", &done)
		require.ErrorIs(t, err, tickets.ErrNotPermitted)
		assert.False(t, errors.Is(err, tickets.ErrOutcomeUnknown))
	})
	t.Run("cancelled context and bad id", func(t *testing.T) {
		s, _, _ := setupWorkflowIssue(t)
		_, err := s.ChangeWorkflow(ctx, u, "nope", &done)
		require.Error(t, err)
		unlock, err := s.locks.Lock(ctx, "alpha")
		require.NoError(t, err)
		defer unlock()
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		_, err = s.ChangeWorkflow(cancelled, u, "alpha:42", &done)
		require.ErrorIs(t, err, context.Canceled)
	})
}
