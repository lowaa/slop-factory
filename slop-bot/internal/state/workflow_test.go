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
