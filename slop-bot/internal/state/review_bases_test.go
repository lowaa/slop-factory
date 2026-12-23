package state_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

func TestReviewBasesSaveGetAndErrors(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	heads, ok, err := f.ReviewBases.Get(ctx, "1", "a1")
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Nil(t, heads)
	require.NoError(t, f.ReviewBases.Save(ctx, "1", "a1", map[string]string{"pr-1": "h1"}))
	heads, ok, err = f.ReviewBases.Get(ctx, "1", "a1")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, map[string]string{"pr-1": "h1"}, heads)
	require.NoError(t, f.ReviewBases.Save(ctx, "1", "a1", nil))
	heads, ok, err = f.ReviewBases.Get(ctx, "1", "a1")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Empty(t, heads)
	require.NoError(t, f.exec(t, `UPDATE review_bases SET heads = 'not json'`))
	_, _, err = f.ReviewBases.Get(ctx, "1", "a1")
	require.ErrorContains(t, err, "decoding review basis")
}

func TestLegacyRowsIgnoreFinishedRows(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	require.NoError(t, f.exec(t, `INSERT INTO workflow_tickets (ticket_id, kind, role, stage, created_at, updated_at) VALUES
		('1','task','dev','done',1,1), ('2','task','dev','cancelled',1,1), ('3','task','dev','dev_working',1,1)`))
	n, err := f.WorkflowJournal.LegacyRows(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	require.NoError(t, f.exec(t, `DROP TABLE workflow_tickets`))
	n, err = f.WorkflowJournal.LegacyRows(ctx)
	require.NoError(t, err)
	assert.Zero(t, n)
}

func TestReviewBasesKeyedByAgent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	require.NoError(t, f.ReviewBases.Save(ctx, ident.TicketID("2"), ident.AgentID("a1"), map[string]string{"p": "h"}))
	_, ok, err := f.ReviewBases.Get(ctx, "2", "a2")
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestReviewBasesReportsAClosedStore(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	require.NoError(t, f.db.Close())
	require.Error(t, f.ReviewBases.Save(ctx, ident.TicketID("1"), ident.AgentID("a"), map[string]string{"p": "h"}))
	_, _, err := f.ReviewBases.Get(ctx, "1", "a")
	require.Error(t, err)
}
