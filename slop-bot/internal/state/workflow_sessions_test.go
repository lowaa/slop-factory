package state_test

import (
	"fmt"
	"testing"
	"testing/fstest"
	"time"

	clock "github.com/lowaa/go-server-kit/clock"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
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

func TestAWorkflowSessionNeedsAllItsParts(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for _, missing := range []struct {
		agent  ident.AgentID
		ticket ident.TicketID
		role   string
	}{{"", "1", "dev"}, {"a", "", "dev"}, {"a", "1", ""}} {
		require.ErrorContains(t, f.WorkflowSessions.Add(t.Context(), missing.agent, missing.ticket, missing.role),
			"needs an agent, ticket and role", "%+v", missing)
	}
	assert.Empty(t, f.sessionRows(t))
}

// A rebuild keeps when each session was recorded, new ones at its own time:
// only a current holder moves up. What names no agent or no role is no
// session.
func TestARebuildKeepsWhenEachSessionWasRecorded(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	require.NoError(t, f.WorkflowSessions.Add(ctx, "old", "1", "dev"))
	require.NoError(t, f.WorkflowSessions.Add(ctx, "rev", "1", "review"))
	f.clock.Advance(time.Minute)
	require.NoError(t, f.WorkflowSessions.ReplaceForTicketWithCurrent(ctx, "1",
		map[ident.AgentID]string{"old": "dev", "new": "dev", "rev": "review", "": "dev", "none": ""},
		map[ident.AgentID]bool{"rev": true}))
	then, now := t0.UnixMilli(), t0.Add(time.Minute).UnixMilli()
	assert.Equal(t, []string{
		fmt.Sprintf("1 new dev %d", now),
		fmt.Sprintf("1 old dev %d", then),
		fmt.Sprintf("1 rev review %d", now),
	}, f.sessionRows(t))
}

// Sessions recorded at the same time are in the order of their agents' names,
// with a current holder after them all, so the latest is never up to a map.
func TestARebuildOrdersSessionsOfTheSameTime(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	devs := map[ident.AgentID]string{"a": "dev", "b": "dev", "c": "dev", "d": "dev"}
	for _, tc := range []struct {
		current map[ident.AgentID]bool
		latest  ident.AgentID
	}{{nil, "d"}, {map[ident.AgentID]bool{"b": true}, "b"}} {
		require.NoError(t, f.WorkflowSessions.ReplaceForTicketWithCurrent(ctx, "1", devs, tc.current))
		got, err := f.WorkflowSessions.LatestForRole(ctx, "1", "dev")
		require.NoError(t, err)
		assert.Equal(t, tc.latest, got)
	}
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
	require.Error(t, st.WorkflowJournal.Save(ctx, nil), "an entry without a request id")
}

// sessionRows is workflow_sessions whole, as "ticket agent role created_at".
func (f *fixture) sessionRows(t *testing.T) []string {
	t.Helper()
	var rows []string
	require.NoError(t, f.db.Reader().NewRaw(`SELECT ticket_id || ' ' || agent_id || ' ' || role || ' ' || created_at
		FROM workflow_sessions ORDER BY ticket_id, agent_id`).Scan(t.Context(), &rows))
	return rows
}

// Migration 00025 starts workflow_sessions from what the workflow rows know:
// each ticket's dev and reviewer, and an epic's agents as its leads.
func TestTheWorkflowSessionsMigrationRecordsTheSessionsThereWere(t *testing.T) {
	t.Parallel()
	f := upgraded(t, migrationsUpTo(t, 24), func(db *sqlitex.DB) {
		insertOldAgent(t, db, "lead", "1")
		require.NoError(t, sqlitextest.Exec(t, db, "UPDATE agents SET created_at = 5 WHERE id = 'lead'"))
		insertOldAgent(t, db, "dev", "2")
		insertOldAgent(t, db, "solo", "4")
		require.NoError(t, sqlitextest.Exec(t, db, `INSERT INTO workflow_tickets
			(ticket_id, kind, role, stage, dev_agent, review_agent, created_at, updated_at) VALUES
			('1', 'epic', 'lead', 'working', '', '', 1, 10),
			('2', 'task', 'dev', 'review', 'dev', 'rev', 1, 20),
			('3', 'task', 'dev', 'open', '', '', 1, 30)`))
	})
	assert.Equal(t, []string{"1 lead lead 5", "2 dev dev 20", "2 rev review 20"}, f.sessionRows(t))
}

// Migration 00033 rebuilds workflow_sessions to key it by ticket too.
func TestTheSessionsPerTicketMigrationKeepsEverySession(t *testing.T) {
	t.Parallel()
	f := upgraded(t, migrationsUpTo(t, 32), func(db *sqlitex.DB) {
		require.NoError(t, sqlitextest.Exec(t, db, `INSERT INTO workflow_sessions (agent_id, ticket_id, role, created_at) VALUES
			('lead', '1', 'lead', 10), ('dev-late', '2', 'dev', 30), ('dev-old', '2', 'dev', 20)`))
	})
	assert.Equal(t, []string{"1 lead lead 10", "2 dev-late dev 30", "2 dev-old dev 20"}, f.sessionRows(t))
	// The new key: one agent on a second ticket.
	require.NoError(t, f.WorkflowSessions.Add(t.Context(), "lead", "2", "dev"))
	assert.Len(t, f.sessionRows(t), 4)
}
