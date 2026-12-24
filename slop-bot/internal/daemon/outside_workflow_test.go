package daemon

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const (
	workflowOff = "user: ada\nharnesses: {claude-code: {}}\n"
	workflowOn  = "user: ada\nharnesses: {claude-code: {}}\nworkflow: {enabled: true}\n"
)

// An agent's filing outside the workflow is another agent's to finish once
// it is taken on: filing it gives no right to mark it done. An installation
// that has never used the workflow has no workflow rows and behaves as
// before.
func TestOutsideTheWorkflowAFilerCantFinishItsFiling(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte(workflowOff))
	run(t, d, p)
	ctx := context.Background()
	user := userClient(p)
	mine, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "mine"})
	require.NoError(t, err)
	agent := liveAgent(t, d, p, mine.ID)
	filed, err := control.Call(ctx, agent, api.CreateTicketRoute, &api.NewTicket{Title: "follow-up"})
	require.NoError(t, err)
	assert.Equal(t, mine.ID, filed.Parent)
	for _, st := range []string{"open", "in_progress"} {
		_, err = control.Call(ctx, user, api.UpdateTicketRoute, &api.TicketChange{Status: new(st)}, control.Params(filed.ID))
		require.NoError(t, err)
	}

	_, err = control.Call(ctx, agent, api.UpdateTicketRoute, &api.TicketChange{Status: new("done"), Comment: new("merged")}, control.Params(filed.ID))
	require.ErrorIs(t, err, tickets.ErrNotPermitted)
	assert.ErrorContains(t, err, "an agent moves only its own ticket's status")
	shown, err := control.Call(ctx, user, api.GetTicketRoute, nil, control.Params(filed.ID))
	require.NoError(t, err)
	assert.Equal(t, "in_progress", shown.Status)
}

// Work under way finishes while blocked outside the workflow, as it always
// has; the workflow holds a blocked ticket back from done (even when the
// workflow default is off, if the ticket has an explicit workflow row).
func TestABlockedTicketUnderWayCanBeMarkedDoneOnlyOutsideTheWorkflow(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		cfg     string
		row     bool
		refused bool
	}{
		"workflow off":                 {cfg: workflowOff},
		"workflow off, explicit row":   {cfg: workflowOff, row: true, refused: true},
		"workflow on, not in it":       {cfg: workflowOn},
		"workflow on, a workflow task": {cfg: workflowOn, row: true, refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := testPaths(t)
			d := newDaemonWithConfig(t, p, []byte(tc.cfg))
			run(t, d, p)
			ctx := context.Background()
			user := userClient(p)
			workTk, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "work", Status: tickets.StatusOpen})
			require.NoError(t, err)
			blockerTk, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "blocker"})
			require.NoError(t, err)
			_, err = control.Call(ctx, user, api.UpdateTicketRoute, &api.TicketChange{Status: new("in_progress")}, control.Params(string(workTk.ID)))
			require.NoError(t, err)
			_, err = control.Call(ctx, user, api.AddBlockerRoute, &api.NewBlocker{On: string(blockerTk.ID)}, control.Params(string(workTk.ID)))
			require.NoError(t, err)
			if tc.row {
				_, err = d.tickets.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
					Ticket: workTk.ID, Stage: tickets.StageDevWorking,
					Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
				})
				require.NoError(t, err)
			}

			before, err := d.tickets.Get(ctx, workTk.ID)
			require.NoError(t, err)
			title, note, done := "renamed", "closing note", "done"
			_, err = control.Call(ctx, user, api.UpdateTicketRoute, &api.TicketChange{
				Title: &title, Status: &done, Comment: &note,
			}, control.Params(string(workTk.ID)))
			if tc.refused {
				require.ErrorIs(t, err, tickets.ErrBlocked)
				after, err := d.tickets.Get(ctx, workTk.ID)
				require.NoError(t, err)
				assert.Equal(t, before.Version, after.Version, "a refusal writes nothing")
				assert.Equal(t, "work", after.Title)
				assert.Equal(t, tickets.StatusInProgress, after.Status)
				assert.Equal(t, before.Comments, after.Comments)
				if tc.row {
					wf, err := d.tickets.GetWorkflow(ctx, workTk.ID)
					require.NoError(t, err)
					assert.Equal(t, tickets.StageDevWorking, wf.Stage)
				}
				return
			}
			require.NoError(t, err)
			after, err := d.tickets.Get(ctx, workTk.ID)
			require.NoError(t, err)
			assert.Equal(t, "renamed", after.Title)
			assert.Equal(t, tickets.StatusDone, after.Status)
			require.NotEmpty(t, after.Comments)
			assert.Equal(t, "closing note", after.Comments[len(after.Comments)-1].Body)
		})
	}
}

// state.db rows from the old slop-bot stage machine are never silently
// ignored: starting the workflow refuses with a plain message.
func TestOldWorkflowRowsRefuseToStartTheWorkflow(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	ctx := context.Background()
	db, err := sqlitex.Open(ctx, &sqlitex.Options{Path: p.StateDB(), Migrations: state.Migrations(), Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	now := int64(1)
	err = db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewRaw(`INSERT INTO workflow_tickets
			(ticket_id, kind, role, stage, created_at, updated_at)
			VALUES ('1', 'epic', 'lead', 'lead_intake', ?, ?)`, now, now).Exec(ctx)
		return err
	})
	require.NoError(t, err)
	require.NoError(t, db.Close())
	d := newDaemonWithConfig(t, p, []byte(workflowOn))
	runErr := d.Run(ctx)
	require.Error(t, runErr)
	assert.Contains(t, runErr.Error(), "old workflow row")
	assert.Contains(t, runErr.Error(), "workflow_tickets")
	assert.Contains(t, runErr.Error(), "slop-bot cordon")
	assert.Contains(t, runErr.Error(), "copy state.db and tickets.db while stopped")
	assert.NotContains(t, runErr.Error(), "DROP")
}

// migrationsThrough keeps the goose files at version n or below: a
// database as an older slop-bot left it.
func migrationsThrough(t *testing.T, all fs.FS, n int) fs.FS {
	t.Helper()
	entries, err := fs.ReadDir(all, ".")
	require.NoError(t, err)
	out := fstest.MapFS{}
	for _, e := range entries {
		var v int
		_, err := fmt.Sscanf(e.Name(), "%d_", &v)
		require.NoError(t, err)
		if v > n {
			continue
		}
		b, err := fs.ReadFile(all, e.Name())
		require.NoError(t, err)
		out[e.Name()] = &fstest.MapFile{Data: b}
	}
	return out
}

// seedOldDatabases makes a state.db at schema 37 and a tickets.db at schema
// 12; stage, when set, adds one unfinished old workflow row to state.db.
func seedOldDatabases(t *testing.T, p *paths.Paths, stage string) {
	t.Helper()
	ctx := context.Background()
	logger := slog.New(slog.DiscardHandler)
	stateDB, err := sqlitex.Open(ctx, &sqlitex.Options{
		Path: p.StateDB(), Migrations: migrationsThrough(t, state.Migrations(), 37), Logger: logger,
	})
	require.NoError(t, err)
	if stage != "" {
		require.NoError(t, stateDB.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
			_, err := tx.NewRaw(`INSERT INTO workflow_tickets
				(ticket_id, kind, role, stage, created_at, updated_at)
				VALUES ('1', 'epic', 'lead', ?, 1, 1)`, stage).Exec(ctx)
			return err
		}))
	}
	require.NoError(t, stateDB.Close())
	ticketsDB, err := sqlitex.Open(ctx, &sqlitex.Options{
		Path: p.TicketsDB(), Migrations: migrationsThrough(t, local.Migrations(), 12), Logger: logger, Durable: true,
	})
	require.NoError(t, err)
	require.NoError(t, ticketsDB.Close())
}

// A refused start must refuse before migrating either database, so an
// operator can still run the old binary on the files.
func TestOldWorkflowRowsRefuseBeforeMigratingEitherDatabase(t *testing.T) {
	t.Parallel()
	p := freshPaths(t)
	ctx := context.Background()
	seedOldDatabases(t, p, "lead_intake")
	stateBefore, err := os.ReadFile(p.StateDB()) // #nosec G304 -- the test's temp dir
	require.NoError(t, err)
	ticketsBefore, err := os.ReadFile(p.TicketsDB()) // #nosec G304 -- the test's temp dir
	require.NoError(t, err)

	runErr := newDaemonWithConfig(t, p, []byte(workflowOn)).Run(ctx)
	require.Error(t, runErr)
	assert.Contains(t, runErr.Error(), "old workflow row")
	assert.NotContains(t, runErr.Error(), "DROP")

	stateAfter, err := os.ReadFile(p.StateDB()) // #nosec G304 -- the test's temp dir
	require.NoError(t, err)
	assert.Equal(t, stateBefore, stateAfter, "state.db must be unchanged")
	ticketsAfter, err := os.ReadFile(p.TicketsDB()) // #nosec G304 -- the test's temp dir
	require.NoError(t, err)
	assert.Equal(t, ticketsBefore, ticketsAfter, "tickets.db must be unchanged")

	for _, db := range []struct {
		name, path string
		version    int
		newTable   string
	}{
		{"state.db", p.StateDB(), 37, "review_bases"},
		{"tickets.db", p.TicketsDB(), 12, "store"},
	} {
		require.NoError(t, sqlitex.ReadFile(ctx, db.path, func(ctx context.Context, q sqlitex.Q) error {
			var version int
			require.NoError(t, q.NewRaw(`SELECT max(version_id) FROM goose_db_version`).Scan(ctx, &version))
			assert.Equal(t, db.version, version, db.name)
			var tables int
			require.NoError(t, q.NewRaw(
				`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, db.newTable).Scan(ctx, &tables))
			assert.Zero(t, tables, db.name+" must not have new tables")
			return nil
		}))
	}
}

// When the check does not refuse, old databases migrate as before: no old
// rows with the workflow on, or unfinished rows with the workflow off
// (which ignores the old stage machine).
func TestOldDatabasesMigrateWhenStartIsNotRefused(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		cfg, stage string
	}{
		"workflow on, no old rows":     {cfg: workflowOn},
		"workflow off, unfinished row": {cfg: workflowOff, stage: "lead_intake"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := freshPaths(t)
			seedOldDatabases(t, p, tc.stage)
			stop := run(t, newDaemonWithConfig(t, p, []byte(tc.cfg)), p)
			require.NoError(t, stop())
			assertSchemaVersion(t, p.StateDB(), 38)
			assertSchemaVersion(t, p.TicketsDB(), 13)
		})
	}
}

// A state.db the pre-migration check cannot read is an error, not a reason
// to create or migrate anything.
func TestLegacyWorkflowPreflightReportsReadError(t *testing.T) {
	t.Parallel()
	p := freshPaths(t)
	require.NoError(t, os.MkdirAll(p.StateDB(), 0o700))
	runErr := newDaemonWithConfig(t, p, []byte(workflowOn)).Run(context.Background())
	require.Error(t, runErr)
	assert.ErrorContains(t, runErr, "state: counting old workflow rows")
	assert.NoFileExists(t, p.TicketsDB(), "tickets.db must not be created")
}

func assertSchemaVersion(t *testing.T, path string, want int) {
	t.Helper()
	require.NoError(t, sqlitex.ReadFile(context.Background(), path, func(ctx context.Context, q sqlitex.Q) error {
		var got int
		if err := q.NewRaw(`SELECT max(version_id) FROM goose_db_version`).Scan(ctx, &got); err != nil {
			return err
		}
		assert.Equal(t, want, got, path)
		return nil
	}))
}
