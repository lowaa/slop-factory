package state_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	clock "github.com/lowaa/go-server-kit/clock"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
)

func TestWorkflowJournalCRUD(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	require.Error(t, f.WorkflowJournal.Put(ctx, nil))
	require.Error(t, f.WorkflowJournal.Put(ctx, &state.WorkflowJournalEntry{}))
	require.Error(t, f.WorkflowJournal.Put(ctx, &state.WorkflowJournalEntry{
		RequestID: "r", TicketID: "1", Meta: json.RawMessage("not json"),
	}))
	e := &state.WorkflowJournalEntry{
		RequestID: "req-1", TicketID: "1", Principal: "{}", Change: "{}",
		State: state.WorkflowPending, Effects: []string{"stop_live_agents"},
	}
	require.NoError(t, f.WorkflowJournal.Put(ctx, e))
	require.Error(t, f.WorkflowJournal.Put(ctx, e), "duplicate request id")
	got, err := f.WorkflowJournal.Get(ctx, "req-1")
	require.NoError(t, err)
	assert.Equal(t, e.Effects, got.Effects)
	_, err = f.WorkflowJournal.Get(ctx, "missing")
	require.ErrorIs(t, err, state.ErrNotFound)

	got.State = state.WorkflowWaiting
	got.WaitReason = "waiting for the user's decision"
	got.Applied = 1
	require.NoError(t, f.WorkflowJournal.Save(ctx, got))
	got, err = f.WorkflowJournal.Get(ctx, "req-1")
	require.NoError(t, err)
	assert.JSONEq(t, "{}", string(got.Meta))
	got.Meta = json.RawMessage(`{"open":["2"]}`)
	require.NoError(t, f.WorkflowJournal.Save(ctx, got))
	got, err = f.WorkflowJournal.Get(ctx, "req-1")
	require.NoError(t, err)
	assert.JSONEq(t, `{"open":["2"]}`, string(got.Meta))
	got.Meta = nil
	require.NoError(t, f.WorkflowJournal.Save(ctx, got))
	got, err = f.WorkflowJournal.Get(ctx, "req-1")
	require.NoError(t, err)
	assert.JSONEq(t, "{}", string(got.Meta))
	require.ErrorIs(t, f.WorkflowJournal.Save(ctx, &state.WorkflowJournalEntry{RequestID: "missing"}), state.ErrNotFound)
	list, err := f.WorkflowJournal.List(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, state.WorkflowWaiting, list[0].State)
	forTicket, err := f.WorkflowJournal.ForTicket(ctx, "1")
	require.NoError(t, err)
	require.Len(t, forTicket, 1)

	// A row whose effects column is malformed fails to decode.
	require.NoError(t, f.exec(t, `INSERT INTO workflow_journal
		(request_id, ticket_id, principal, change, state, effects, applied, wait_reason, meta, created_at, updated_at)
		VALUES ('bad', '1', '{}', '{}', 'pending', 'not json', 0, '', '{}', 0, 0)`))
	_, err = f.WorkflowJournal.Get(ctx, "bad")
	require.ErrorContains(t, err, "decoding workflow journal effects")
	_, err = f.WorkflowJournal.List(ctx)
	require.ErrorContains(t, err, "decoding workflow journal effects")
	_, err = f.WorkflowJournal.ForTicket(ctx, "1")
	require.ErrorContains(t, err, "decoding workflow journal effects")
	require.NoError(t, f.WorkflowJournal.Delete(ctx, "bad"))
	require.NoError(t, f.WorkflowJournal.Delete(ctx, "req-1"))
	empty, err := f.WorkflowJournal.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, empty)

	require.NoError(t, f.WorkflowSessions.ReplaceForTicketWithCurrent(ctx, "1", map[ident.AgentID]string{"a": "dev", "a2": "dev"}, map[ident.AgentID]bool{"a2": true}))
	latest, err := f.WorkflowSessions.LatestForRole(ctx, "1", "dev")
	require.NoError(t, err)
	assert.Equal(t, ident.AgentID("a2"), latest)
	require.NoError(t, f.WorkflowSessions.ReplaceForTicket(ctx, "1", map[ident.AgentID]string{"a": "dev", "": "dev", "b": ""}))
	roles, err := f.WorkflowSessions.ForTicket(ctx, "1")
	require.NoError(t, err)
	assert.Equal(t, "dev", roles["a"])
	require.NoError(t, f.WorkflowSessions.ReplaceForTicket(ctx, "1", map[ident.AgentID]string{"b": "review"}))
	roles, err = f.WorkflowSessions.ForTicket(ctx, "1")
	require.NoError(t, err)
	assert.Equal(t, map[ident.AgentID]string{"b": "review"}, roles)

	// Old slop-bot workflow rows are counted for the refusal check.
	n, err := f.WorkflowJournal.LegacyRows(ctx)
	require.NoError(t, err)
	assert.Zero(t, n)
	require.NoError(t, f.exec(t, `INSERT INTO workflow_tickets
		(ticket_id, kind, role, stage, created_at, updated_at) VALUES ('1', 'epic', 'lead', 'lead_intake', 0, 0)`))
	n, err = f.WorkflowJournal.LegacyRows(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
}

func TestWorkflowJournalErrorsOnUnmigratedDB(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := sqlitextest.Open(t, fstest.MapFS{"00001_dummy.sql": &fstest.MapFile{Data: []byte("-- +goose Up\nCREATE TABLE dummy (id INTEGER);\n-- +goose Down\nDROP TABLE dummy;")}})
	j := state.New(db, clock.NewFake(t0)).WorkflowJournal
	_, err := j.List(ctx)
	require.Error(t, err)
	_, err = j.ForTicket(ctx, "1")
	require.Error(t, err)
	_, err = j.Get(ctx, "1")
	require.Error(t, err)
	require.Error(t, j.Delete(ctx, "1"))
	require.Error(t, j.Save(ctx, &state.WorkflowJournalEntry{RequestID: "1"}))
	n, err := j.LegacyRows(ctx)
	require.NoError(t, err)
	assert.Zero(t, n, "no old workflow table means no old rows")
	require.Error(t, state.New(db, clock.NewFake(t0)).WorkflowSessions.ReplaceForTicketWithCurrent(ctx, "1", map[ident.AgentID]string{"a": "dev"}, nil))
}

func TestWorkflowJournalEmptyMetaAndClosedReader(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	require.NoError(t, f.WorkflowJournal.Put(ctx, &state.WorkflowJournalEntry{RequestID: "r", TicketID: "1", Principal: "{}", Change: "{}"}))
	require.NoError(t, f.exec(t, `UPDATE workflow_journal SET meta = '' WHERE request_id = 'r'`))
	got, err := f.WorkflowJournal.Get(ctx, "r")
	require.NoError(t, err)
	assert.JSONEq(t, "{}", string(got.Meta))
	require.NoError(t, f.db.Close())
	_, err = f.WorkflowJournal.ForTicket(ctx, "1")
	require.Error(t, err)
	_, err = f.WorkflowJournal.LegacyRows(ctx)
	require.Error(t, err)
}

func TestOpenNeedsAClockAndAUsablePath(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, err := state.Open(ctx, &state.Options{})
	require.Error(t, err)
	_, err = state.Open(ctx, &state.Options{Path: t.TempDir(), Clock: clock.Real{}})
	require.Error(t, err)
}

func TestLegacyWorkflowTicketIDsReadsWithoutCreatingOrMigrating(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.db")
	missingIDs, err := state.LegacyWorkflowTicketIDs(ctx, missing)
	require.NoError(t, err)
	assert.Empty(t, missingIDs)
	assert.NoFileExists(t, missing)

	path := filepath.Join(dir, "state.db")
	db, err := sqlitex.Open(ctx, &sqlitex.Options{Path: path, Migrations: migrationsUpTo(t, 37), Logger: discardLogger()})
	require.NoError(t, err)
	require.NoError(t, sqlitextest.Exec(t, db, `INSERT INTO workflow_tickets
		(ticket_id, kind, role, stage, created_at, updated_at) VALUES
		('1', 'epic', 'lead', 'lead_intake', 0, 0),
		('2', 'task', 'dev', 'done', 0, 0)`))
	require.NoError(t, db.Close())
	before, err := os.ReadFile(path) // #nosec G304 -- the test's temp dir
	require.NoError(t, err)

	ids, err := state.LegacyWorkflowTicketIDs(ctx, path)
	require.NoError(t, err)
	assert.Equal(t, []ident.TicketID{"1"}, ids)
	after, err := os.ReadFile(path) // #nosec G304 -- the test's temp dir
	require.NoError(t, err)
	assert.Equal(t, before, after, "the check must not modify the database")
	require.NoError(t, sqlitex.ReadFile(ctx, path, func(ctx context.Context, q sqlitex.Q) error {
		var version int
		require.NoError(t, q.NewRaw(`SELECT max(version_id) FROM goose_db_version`).Scan(ctx, &version))
		assert.Equal(t, 37, version)
		var reviewBases int
		require.NoError(t, q.NewRaw(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'review_bases'`).Scan(ctx, &reviewBases))
		assert.Zero(t, reviewBases)
		return nil
	}))
}

func TestLegacyWorkflowErrorAdvisesSafeSteps(t *testing.T) {
	t.Parallel()
	msg := state.LegacyWorkflowError(2, "").Error()
	for _, want := range []string{
		"2 unfinished old workflow row(s)",
		"Stay on the old binary",
		"slop-bot cordon",
		"let in-flight tickets finish or cancel unwanted ones",
		"copy state.db and tickets.db while stopped, then upgrade",
		"carry on outside the workflow",
	} {
		assert.Contains(t, msg, want)
	}
	assert.NotContains(t, msg, "DROP TABLE")
	assert.NotContains(t, msg, "DELETE FROM workflow_tickets")
}

func TestLegacyWorkflowTicketIDsBeforeMigrate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := sqlitex.Open(ctx, &sqlitex.Options{Path: path, Migrations: state.Migrations(), Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	require.NoError(t, db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewRaw(`INSERT INTO workflow_tickets
			(ticket_id, kind, role, stage, created_at, updated_at) VALUES
			('1', 'epic', 'lead', 'lead_intake', 0, 0),
			('2', 'epic', 'lead', 'done', 0, 0),
			('3', 'epic', 'lead', 'cancelled', 0, 0)`).Exec(ctx)
		return err
	}))
	require.NoError(t, db.Close())
	ids, err := state.LegacyWorkflowTicketIDs(ctx, path)
	require.NoError(t, err)
	assert.Equal(t, []ident.TicketID{"1"}, ids)

	ids, err = state.LegacyWorkflowTicketIDs(ctx, filepath.Join(t.TempDir(), "missing.db"))
	require.NoError(t, err)
	assert.Empty(t, ids)
	_, err = state.LegacyWorkflowTicketIDs(ctx, t.TempDir())
	require.Error(t, err)

	assert.Contains(t, state.LegacyWorkflowError(2, "").Error(), "state.db")
	assert.Contains(t, state.LegacyWorkflowError(1, "/x/state.db").Error(), "/x/state.db")
}
