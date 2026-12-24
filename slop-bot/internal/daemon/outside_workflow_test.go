package daemon

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketsvc"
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
// ignored when their ticket is still live: starting the workflow refuses
// with a plain message, before migrating state.db, saying how to clear them.
func TestOldWorkflowRowsRefuseToStartTheWorkflow(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	ctx := context.Background()
	ticket := seedLocalTicket(t, p, tickets.StatusOpen)
	seedOldWorkflowRows(t, p, string(ticket), "99")
	d := newDaemonWithConfig(t, p, []byte(workflowOn))
	runErr := d.Run(ctx)
	require.Error(t, runErr)
	assert.Contains(t, runErr.Error(), "old workflow row")
	assert.Contains(t, runErr.Error(), "workflow_tickets")
	assert.Contains(t, runErr.Error(), "DELETE FROM workflow_tickets")
}

// Old rows whose tickets are finished or gone do not stop the workflow
// starting.
func TestOldWorkflowRowsForFinishedOrGoneTicketsAreIgnored(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	ctx := context.Background()
	done := seedLocalTicket(t, p, tickets.StatusOpen)
	sys, err := local.Open(ctx, &local.Options{Path: p.TicketsDB(), Config: tickets.Config{AgentsMaySetUrgent: true}, Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}})
	require.NoError(t, err)
	for _, st := range []tickets.Status{tickets.StatusInProgress, tickets.StatusDone} {
		_, err = sys.Update(ctx, ident.UserPrincipal(), done, &tickets.TicketChange{Status: statusPtr(st)})
		require.NoError(t, err)
	}
	require.NoError(t, sys.Close())
	seedOldWorkflowRows(t, p, string(done), "99")
	d := newDaemonWithConfig(t, p, []byte(workflowOn))
	run(t, d, p)
}

// A refusal leaves state.db at the schema the old binary wrote, so rolling
// back to it still opens the database.
func TestOldWorkflowRowsRefusalDoesNotMigrateStateDB(t *testing.T) {
	t.Parallel()
	p := freshPaths(t)
	ctx := context.Background()
	old := migrationsBeforeLast(t)
	db, err := sqlitex.Open(ctx, &sqlitex.Options{Path: p.StateDB(), Migrations: old, Logger: slog.New(slog.DiscardHandler)})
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
	ticket := seedLocalTicket(t, p, tickets.StatusOpen)
	assert.Equal(t, ident.TicketID("1"), ticket)
	d := newDaemonWithConfig(t, p, []byte(workflowOn))
	require.Error(t, d.Run(ctx))
	// The older binary's migrations still open it: nothing migrated it on
	// to the current schema.
	check, err := sqlitex.Open(ctx, &sqlitex.Options{Path: p.StateDB(), Migrations: old, Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	require.NoError(t, check.Close())
}

func seedLocalTicket(t *testing.T, p *paths.Paths, status tickets.Status) ident.TicketID {
	t.Helper()
	ctx := context.Background()
	sys, err := local.Open(ctx, &local.Options{Path: p.TicketsDB(), Config: tickets.Config{AgentsMaySetUrgent: true}, Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}})
	require.NoError(t, err)
	tk, err := sys.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "old", Status: status})
	require.NoError(t, err)
	require.NoError(t, sys.Close())
	return tk.ID
}

func seedOldWorkflowRows(t *testing.T, p *paths.Paths, ids ...string) {
	t.Helper()
	ctx := context.Background()
	db, err := sqlitex.Open(ctx, &sqlitex.Options{Path: p.StateDB(), Migrations: state.Migrations(), Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	now := int64(1)
	for _, id := range ids {
		err = db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
			_, err := tx.NewRaw(`INSERT INTO workflow_tickets
				(ticket_id, kind, role, stage, created_at, updated_at)
				VALUES (?, 'epic', 'lead', 'lead_intake', ?, ?)`, id, now, now).Exec(ctx)
			return err
		})
		require.NoError(t, err)
	}
	require.NoError(t, db.Close())
}

func migrationsBeforeLast(t *testing.T) fs.FS {
	t.Helper()
	entries, err := fs.ReadDir(state.Migrations(), ".")
	require.NoError(t, err)
	require.Greater(t, len(entries), 1)
	out := fstest.MapFS{}
	for _, e := range entries[:len(entries)-1] {
		b, err := fs.ReadFile(state.Migrations(), e.Name())
		require.NoError(t, err)
		out[e.Name()] = &fstest.MapFile{Data: b}
	}
	return out
}

func statusPtr(s tickets.Status) *tickets.Status { return &s }

// A ticket's explicit in/out workflow choice wins either way; the default
// applies only to new tickets and never converts one that already exists.
func TestPerTicketWorkflowChoiceAndDefaultChange(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte(workflowOff))
	run(t, d, p)
	ctx := context.Background()
	user := userClient(p)
	row := func(id string) *tickets.Workflow {
		t.Helper()
		wf, err := d.agents.Flow().Of(ctx, ident.TicketID(id))
		require.NoError(t, err)
		return wf
	}

	plain, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "default out"})
	require.NoError(t, err)
	assert.Nil(t, row(plain.ID))

	task, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "explicit task", Kind: "task"})
	require.NoError(t, err)
	assert.Equal(t, "open", task.Status, "a human task starts dev-ready")
	require.NotNil(t, row(task.ID))
	assert.Equal(t, tickets.WorkflowTask, row(task.ID).Ctx.Kind)
	assert.Equal(t, tickets.StageDevReady, row(task.ID).Stage)

	epic, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "explicit epic", Workflow: new(true)})
	require.NoError(t, err)
	require.NotNil(t, row(epic.ID))
	assert.Equal(t, tickets.WorkflowEpic, row(epic.ID).Ctx.Kind)

	out, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "explicit out", Workflow: new(false)})
	require.NoError(t, err)
	assert.Nil(t, row(out.ID))

	_, err = control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "conflict", Kind: "task", Workflow: new(false)})
	require.ErrorIs(t, err, tickets.ErrInvalid)

	// Turning the default on affects only new tickets, and keeps each
	// existing ticket's kind and stage as it started.
	seen := d.live.WorkflowDefault()
	require.NoError(t, d.live.OverrideSwitch(ctx, ident.UserPrincipal(), &seen, new(true)))
	assert.Nil(t, row(plain.ID), "an existing rowless ticket is never turned into an epic")
	assert.Equal(t, tickets.WorkflowTask, row(task.ID).Ctx.Kind)
	assert.Equal(t, tickets.StageDevReady, row(task.ID).Stage)
	assert.Equal(t, tickets.WorkflowEpic, row(epic.ID).Ctx.Kind)
	assert.Equal(t, tickets.StageLeadIntake, row(epic.ID).Stage)

	newDefault, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "default in"})
	require.NoError(t, err)
	require.NotNil(t, row(newDefault.ID))
	assert.Equal(t, tickets.WorkflowEpic, row(newDefault.ID).Ctx.Kind)

	newOut, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "explicit out under default on", Workflow: new(false)})
	require.NoError(t, err)
	assert.Nil(t, row(newOut.ID))
}

// oldTickets is a slop-tickets server from before NewTicket carried Workflow:
// it drops the field on Create, and can be made to fail the fallback.
type oldTickets struct {
	tickets.TicketingSystem
	failGet    error
	failEnsure error
}

func (o oldTickets) Create(ctx context.Context, by ident.Principal, nt *tickets.NewTicket) (*tickets.Ticket, error) {
	c := *nt
	c.Workflow = nil
	return o.TicketingSystem.Create(ctx, by, &c)
}

func (o oldTickets) GetWorkflow(ctx context.Context, id ident.TicketID) (*tickets.Workflow, error) {
	if o.failGet != nil {
		return nil, o.failGet
	}
	return o.TicketingSystem.GetWorkflow(ctx, id)
}

func (o oldTickets) EnsureWorkflow(ctx context.Context, by ident.Principal, w *tickets.Workflow) (*tickets.Workflow, error) {
	if o.failEnsure != nil {
		return nil, o.failEnsure
	}
	return o.TicketingSystem.EnsureWorkflow(ctx, by, w)
}

type staticConfig struct{ c *config.Config }

func (s staticConfig) Current() *config.Config { return s.c }

func oldServerRoutes(srv tickets.TicketingSystem) *ticketRoutes {
	agentsUrgent := true
	cfg := &config.Config{DefaultHarness: "claude-code", AgentsMaySetUrgent: &agentsUrgent,
		Harnesses: map[string]*config.HarnessConfig{"claude-code": {}}}
	cfg.Workflow.Enabled = true
	flow := teamflow.New(teamflow.Options{Tickets: srv})
	svc := ticketsvc.New(&ticketsvc.Options{Tickets: srv, Config: staticConfig{cfg}, User: "ada", Workflow: flow})
	return &ticketRoutes{svc: svc, views: &views{svc: svc, workflow: flow}, cfg: staticConfig{cfg}}
}

func TestCreateRouteFilesTheWorkflowRowWhenAnOldServerDropsIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sys, err := local.Open(ctx, &local.Options{
		Path: filepath.Join(t.TempDir(), "tickets.db"), Config: tickets.Config{AgentsMaySetUrgent: true},
		Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sys.Close() })

	// The old server drops NewTicket.Workflow on Create; the route reads the
	// row back, finds it missing, and files it with EnsureWorkflow.
	old := oldTickets{TicketingSystem: sys}
	tr := oldServerRoutes(old)
	r := &control.Request{Request: httptest.NewRequest(http.MethodPost, "/", nil), By: ident.UserPrincipal()}
	tk, err := tr.create(r, &api.NewTicket{Title: "task", Kind: "task"})
	require.NoError(t, err)
	got, err := sys.GetWorkflow(ctx, ident.TicketID(tk.ID))
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDevReady, got.Stage)
	assert.Equal(t, tickets.WorkflowTask, got.Ctx.Kind)

	// If the fallback itself fails, the request fails clearly, not silently.
	failing := oldTickets{TicketingSystem: sys, failEnsure: errors.New("old server has no workflow route")}
	tr = oldServerRoutes(failing)
	_, err = tr.create(r, &api.NewTicket{Title: "task 2", Kind: "task"})
	require.ErrorContains(t, err, "upgrade slop-tickets")

	// A failed read of the row also fails the request.
	readFailing := oldTickets{TicketingSystem: sys, failGet: errors.New("read failed")}
	tr = oldServerRoutes(readFailing)
	_, err = tr.create(r, &api.NewTicket{Title: "task 3", Kind: "task"})
	require.ErrorContains(t, err, "read failed")
}

// With the default off, an agent's ticket follows the ticket it was filed
// from: only the user puts work in the workflow.
func TestAnAgentsTicketFollowsTheOneItWasFiledFrom(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte(workflowOff))
	run(t, d, p)
	ctx := context.Background()
	svc := ticketsvc.New(&ticketsvc.Options{Tickets: d.tickets, Config: d.live, User: "ada", Workflow: d.agents.Flow()})
	plain, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "plain"})
	require.NoError(t, err)
	epic, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "epic",
		Workflow: &tickets.Workflow{Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}}})
	require.NoError(t, err)

	for name, hint := range map[string][2]string{"parent": {"", string(plain.ID)}, "kind": {"task", ""}} {
		wf, err := svc.NewWorkflow(ctx, ident.AgentPrincipal("a", plain.ID), nil, hint[0], hint[1])
		if err == nil {
			assert.Nil(t, wf, "%s from an agent on a plain ticket put it in the workflow the user has off", name)
		}
	}
	wf, err := svc.NewWorkflow(ctx, ident.AgentPrincipal("lead", epic.ID), nil, "", "")
	require.NoError(t, err)
	if assert.NotNil(t, wf, "a lead's child ticket is left out of its epic's workflow") {
		assert.Equal(t, epic.ID, wf.Epic)
	}
}

func TestAnAgentsFilingFollowsItsParentWhateverItPasses(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte(workflowOff))
	run(t, d, p)
	ctx := context.Background()
	svc := ticketsvc.New(&ticketsvc.Options{Tickets: d.tickets, Config: d.live, User: "ada", Workflow: d.agents.Flow()})
	plain, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "plain"})
	require.NoError(t, err)
	epic, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "epic",
		Workflow: &tickets.Workflow{Stage: tickets.StageLeadIntake,
			Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead1"}}})
	require.NoError(t, err)

	_, err = svc.NewWorkflow(ctx, ident.AgentPrincipal("a", plain.ID), new(true), "", "")
	require.ErrorIs(t, err, tickets.ErrNotPermitted, "an agent outside may not put its ticket in the workflow")

	// Hints do not pull an agent's plain ticket into the workflow.
	wf, err := svc.NewWorkflow(ctx, ident.AgentPrincipal("a", plain.ID), new(false), "task", string(plain.ID))
	require.NoError(t, err)
	assert.Nil(t, wf)

	// Inside the workflow it is a task under its parent's epic, hints ignored.
	wf, err = svc.NewWorkflow(ctx, ident.AgentPrincipal("lead", epic.ID), new(true), "epic", string(plain.ID))
	require.NoError(t, err)
	require.NotNil(t, wf)
	assert.Equal(t, tickets.StageDevReady, wf.Stage)
	assert.Equal(t, tickets.WorkflowTask, wf.Ctx.Kind)
	assert.Equal(t, epic.ID, wf.Epic)
	assert.Equal(t, ident.TicketID(epic.ID), wf.Parent)
	assert.Equal(t, ident.AgentID("lead1"), wf.Ctx.Lead)

	_, err = svc.NewWorkflow(ctx, ident.AgentPrincipal("lead", epic.ID), new(false), "", "")
	require.ErrorIs(t, err, tickets.ErrNotPermitted, "an agent in the workflow may not take its ticket out")

	// A child filed from a task stays under the same epic, not a new one.
	task, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "task",
		Workflow: &tickets.Workflow{Stage: tickets.StageDevReady, Parent: epic.ID, Epic: epic.ID,
			Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead1"}}})
	require.NoError(t, err)
	wf, err = svc.NewWorkflow(ctx, ident.AgentPrincipal("dev", task.ID), nil, "", "")
	require.NoError(t, err)
	require.NotNil(t, wf)
	assert.Equal(t, task.ID, wf.Parent)
	assert.Equal(t, epic.ID, wf.Epic)
	assert.Equal(t, tickets.WorkflowTask, wf.Ctx.Kind)
}

func TestAnUnreadableParentRowFailsTheFiling(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte(workflowOff))
	run(t, d, p)
	ctx := context.Background()
	plain, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "plain"})
	require.NoError(t, err)
	epic, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "epic",
		Workflow: &tickets.Workflow{Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}}})
	require.NoError(t, err)
	broken := oldTickets{TicketingSystem: d.tickets, failGet: errors.New("read failed")}
	svc := ticketsvc.New(&ticketsvc.Options{Tickets: broken, Config: d.live, User: "ada",
		Workflow: teamflow.New(teamflow.Options{Tickets: broken})})

	_, err = svc.NewWorkflow(ctx, ident.AgentPrincipal("lead", epic.ID), nil, "", "")
	require.ErrorContains(t, err, "read failed")

	_, err = svc.NewWorkflow(ctx, ident.UserPrincipal(), nil, "", string(plain.ID))
	require.ErrorContains(t, err, "read failed")
}
