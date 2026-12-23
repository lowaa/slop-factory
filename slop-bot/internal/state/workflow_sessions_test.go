package state_test

import (
	"testing"
	"testing/fstest"
	"time"

	clock "github.com/lowaa/go-server-kit/clock"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
)

// Whoever holds a role now is its latest agent, however the earlier ones'
// names sort and however long ago each was recorded.
func TestTheCurrentHolderOfARoleIsItsLatestAgent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	devs := map[ident.AgentID]string{"dev-a": "dev", "dev-b": "dev", "dev-c": "dev", "dev-late": "dev", "rev": "review"}
	for _, now := range []ident.AgentID{"dev-c", "dev-a", "dev-b"} {
		// Another dev was recorded after this one first was.
		f.clock.Advance(time.Minute)
		require.NoError(t, f.WorkflowSessions.Add(ctx, "dev-late", "1", "dev"))
		f.clock.Advance(time.Minute)
		require.NoError(t, f.WorkflowSessions.ReplaceForTicketWithCurrent(ctx, "1", devs,
			map[ident.AgentID]bool{now: true, "rev": true}))
		got, err := f.WorkflowSessions.LatestForRole(ctx, "1", "dev")
		require.NoError(t, err)
		assert.Equal(t, now, got)
		got, err = f.WorkflowSessions.LatestForRole(ctx, "1", "review")
		require.NoError(t, err)
		assert.Equal(t, ident.AgentID("rev"), got)
	}
	none, err := f.WorkflowSessions.LatestForRole(ctx, "1", "lead")
	require.NoError(t, err)
	assert.Empty(t, none)
}

func TestWorkflowStoresReportADatabaseTheyCannotUse(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := state.New(sqlitextest.Open(t, fstest.MapFS{"00001_dummy.sql": &fstest.MapFile{
		Data: []byte("-- +goose Up\nCREATE TABLE dummy (id INTEGER);\n-- +goose Down\nDROP TABLE dummy;")}}), clock.NewFake(t0))
	require.Error(t, st.WorkflowSessions.Add(ctx, "a", "1", "dev"))
	require.Error(t, st.WorkflowSessions.ReplaceForTicket(ctx, "1", map[ident.AgentID]string{"a": "dev"}))
	_, err := st.WorkflowSessions.ForTicket(ctx, "1")
	require.Error(t, err)
	_, err = st.WorkflowSessions.LatestForRole(ctx, "1", "dev")
	require.Error(t, err)
	_, err = st.WorkflowDeliveries.Delivered(ctx, "1", 1)
	require.Error(t, err)
	require.Error(t, st.WorkflowDeliveries.Mark(ctx, "1", 1))
	require.Error(t, st.WorkflowJournal.Save(ctx, nil), "an entry without a request id")
}
