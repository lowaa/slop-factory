package daemon

import (
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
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
}
