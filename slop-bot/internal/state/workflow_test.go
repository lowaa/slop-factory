package state_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

func TestWorkflowUpsertEnsureAndFind(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	id := ident.TicketID("7")
	_, err := f.Workflow.Get(ctx, id)
	assert.ErrorIs(t, err, state.ErrNotFound)

	wf, err := f.Workflow.Ensure(ctx, &state.Workflow{TicketID: id, Kind: "epic", Role: "lead", Stage: "lead_intake"})
	require.NoError(t, err)
	assert.Equal(t, "lead", wf.Role)
	assert.Equal(t, t0, wf.CreatedAt)

	// Ensure is idempotent and doesn't overwrite an existing row.
	wf2, err := f.Workflow.Ensure(ctx, &state.Workflow{TicketID: id, Kind: "task", Role: "dev", Stage: "dev_ready"})
	require.NoError(t, err)
	assert.Equal(t, "epic", wf2.Kind)
	assert.Equal(t, "lead", wf2.Role)

	f.clock.Advance(time.Minute)
	wf2.Stage = "in_review"
	wf2.Role = "review"
	wf2.PR = "https://example.test/pr/1"
	wf2.DevAgent, wf2.ResumeAgent = "a1", "a1"
	require.NoError(t, f.Workflow.Upsert(ctx, wf2))

	got, err := f.Workflow.Find(ctx, id)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "review", got.Role)
	assert.Equal(t, "in_review", got.Stage)
	assert.Equal(t, "https://example.test/pr/1", got.PR)
	assert.Equal(t, ident.AgentID("a1"), got.ResumeAgent)
	assert.Equal(t, t0, got.CreatedAt, "created_at is preserved")
	assert.Equal(t, t0.Add(time.Minute), got.UpdatedAt)

	all, err := f.Workflow.List(ctx)
	require.NoError(t, err)
	assert.Len(t, all, 1)

	require.NoError(t, f.Workflow.Delete(ctx, id))
	nilWF, err := f.Workflow.Find(ctx, id)
	require.NoError(t, err)
	assert.Nil(t, nilWF)
}

func TestWorkflowSessionsLatestForRoleAndArmRevival(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	f.createAgent(t, "a2", "2")
	f.setState(t, "a1", state.StateDone)
	f.createAgent(t, "a3", "1")
	require.NoError(t, f.WorkflowSessions.Add(ctx, "a1", "1", "lead"))
	f.clock.Advance(time.Second)
	require.NoError(t, f.WorkflowSessions.Add(ctx, "a3", "1", "dev"))
	f.clock.Advance(time.Second)
	require.NoError(t, f.WorkflowSessions.Add(ctx, "a1", "1", "lead"))

	got, err := f.WorkflowSessions.LatestForRole(ctx, "1", "lead")
	require.NoError(t, err)
	assert.Equal(t, ident.AgentID("a1"), got)
	got, err = f.WorkflowSessions.LatestForRole(ctx, "1", "dev")
	require.NoError(t, err)
	assert.Equal(t, ident.AgentID("a3"), got)
	got, err = f.WorkflowSessions.LatestForRole(ctx, "1", "review")
	require.NoError(t, err)
	assert.Empty(t, got)
	got, err = f.WorkflowSessions.LatestForRole(ctx, "2", "lead")
	require.NoError(t, err)
	assert.Empty(t, got)

	// ArmRevival only works on ended agents and leaves an existing move alone.
	require.ErrorIs(t, f.Agents.ArmRevival(ctx, "a2", state.MoveTarget{Harness: "claude-code"}), state.ErrConflict)
	require.NoError(t, f.Agents.ArmRevival(ctx, "a1", state.MoveTarget{Harness: "claude-code"}))
	f.setState(t, "a2", state.StateDone)
	require.NoError(t, f.Agents.ArmRevival(ctx, "a2", state.MoveTarget{Harness: "pi"}))
	require.NoError(t, f.Agents.ArmRevival(ctx, "a2", state.MoveTarget{Harness: "codex"}), "an existing move is kept")
	rec, err := f.Agents.Get(ctx, "a2")
	require.NoError(t, err)
	assert.Equal(t, "pi", rec.MovedTo.Harness)
}

func TestWorkflowNeedsATicketID(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for _, w := range []*state.Workflow{nil, {Kind: "epic", Role: "lead"}} {
		require.ErrorContains(t, f.Workflow.Upsert(t.Context(), w), "needs a ticket id")
	}
	assert.Zero(t, f.count(t, "workflow_tickets"))
}

func TestWorkflowSessionNeedsAnAgentTicketAndRole(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.createAgent(t, "a1", "1")
	for _, tc := range []struct {
		agent  ident.AgentID
		ticket ident.TicketID
		role   string
	}{
		{"", "1", "lead"},
		{"a1", "", "lead"},
		{"a1", "1", ""},
	} {
		require.ErrorContains(t, f.WorkflowSessions.Add(t.Context(), tc.agent, tc.ticket, tc.role), "needs an agent, ticket and role")
	}
	assert.Zero(t, f.count(t, "workflow_sessions"))
}

func TestAWorkflowThatCantBeWrittenIsAnError(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	w := &state.Workflow{TicketID: "1", Kind: "epic", Role: "lead", Stage: "planning"}
	require.NoError(t, f.Workflow.Upsert(t.Context(), w))
	assert.Equal(t, w.CreatedAt, w.UpdatedAt)
	assert.False(t, w.CreatedAt.IsZero(), "the times it was written with are the caller's to see")

	require.NoError(t, f.exec(t, `CREATE TRIGGER no_updates BEFORE UPDATE ON workflow_tickets
		BEGIN SELECT RAISE(ABORT, 'updates refused'); END`))
	require.ErrorContains(t, f.Workflow.Upsert(t.Context(), w), "updates refused")
}
