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
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Workflow OFF, one finished old row: must start.
func TestLegacyRowsWithWorkflowOff(t *testing.T) {
	p := testPaths(t)
	ctx := context.Background()
	db, err := sqlitex.Open(ctx, &sqlitex.Options{Path: p.StateDB(), Migrations: state.Migrations(), Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	require.NoError(t, db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewRaw(`INSERT INTO workflow_tickets (ticket_id, kind, role, stage, created_at, updated_at) VALUES ('1','epic','','done',1,1)`).Exec(ctx)
		return err
	}))
	require.NoError(t, db.Close())
	run(t, newDaemonWithConfig(t, p, []byte(workflowOff)), p)
}

// An approval that names no commits.
func TestApproveWithoutReviewed(t *testing.T) {
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte(workflowOn))
	run(t, d, p)
	ctx := context.Background()
	user := userClient(p)
	raw, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "PR task", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = d.tickets.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{Ticket: raw.ID, Stage: tickets.StageInReview,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, PRs: []tickets.PullRequest{{ID: "pr-1", Head: "h1"}}}})
	require.NoError(t, err)
	d.reportPRHeadMoved(ctx, raw.ID, "pr-1", "h2-unseen")
	_, err = control.Call(ctx, user, api.ReviewDecisionRoute, &api.ReviewDecision{Action: "approve"}, control.Params(string(raw.ID)))
	wf, _ := d.tickets.GetWorkflow(ctx, raw.ID)
	assert.Error(t, err, "approved %v at %s", wf.Ctx.Approved, wf.Stage)
}

// done + title in one PATCH.
func TestDoneWithTitleReopens(t *testing.T) {
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte(workflowOn))
	run(t, d, p)
	ctx := context.Background()
	user := userClient(p)
	raw, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "x", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = d.tickets.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{Ticket: raw.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}})
	require.NoError(t, err)
	_, err = control.Call(ctx, user, api.UpdateTicketRoute, &api.TicketChange{Status: new("done"), Title: new("y")}, control.Params(string(raw.ID)))
	require.NoError(t, err)
	wf, err := d.tickets.GetWorkflow(ctx, raw.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDone, wf.Stage)
}

// Cancel through the Connect API.
func TestConnectCancel(t *testing.T) {
	b := openBrowser(t, testPaths(t))
	ctx := t.Context()
	id := b.file(t, &api.NewTicket{Title: "one"})
	_, err := b.d.tickets.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{Ticket: ident.TicketID(id), Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}})
	require.NoError(t, err)
	v := b.detail(t, id).Ticket.Version
	_, err = b.EditTicket(ctx, &pb.EditTicketRequest{Id: id, Version: v, Status: new("cancelled")})
	assert.NoError(t, err)
}

// Crash after the merge is recorded, before the system's close.
func TestMergedNoLeadNeverCloses(t *testing.T) {
	f := newForgeDaemon(t, "")
	ctx := context.Background()
	tk, err := f.Daemon.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "merged"})
	require.NoError(t, err)
	id := ident.TicketID(tk.ID)
	_, err = f.Daemon.tickets.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: id, Stage: tickets.StageApproved,
		Ctx: tickets.WorkflowCtx{
			Kind:     tickets.WorkflowTask,
			PRs:      []tickets.PullRequest{{ID: pull12, Head: pull12}},
			Approved: map[string]string{pull12: pull12},
		},
	})
	require.NoError(t, err)
	_, err = f.Daemon.agents.Flow().Change(ctx, ident.UserPrincipal(), id, &tickets.WorkflowChange{
		Event: tickets.WorkflowPRMerged{WorkflowEventBase: systemEventBase(), PR: pull12, Head: pull12}})
	require.NoError(t, err)
	// "restart": everything that could pick it up again.
	require.NoError(t, f.Daemon.agents.Flow().Resume(ctx))
	require.NoError(t, f.sweepWorkflow(ctx))
	f.reportPRMerged(ctx, id, pull12, pull12)
	assert.Equal(t, "done", f.stage(id))
}

// An approved no-PR task with no lead.
func TestNoPRNoLeadNeverCloses(t *testing.T) {
	f := newForgeDaemon(t, "")
	ctx := context.Background()
	tk, err := f.Daemon.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "investigate"})
	require.NoError(t, err)
	_, err = f.Daemon.tickets.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{Ticket: tk.ID, Stage: tickets.StageInReview,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, NoPR: true, NoPRReason: "investigation"}})
	require.NoError(t, err)
	_, err = control.Call(ctx, f.user, api.ReviewDecisionRoute, &api.ReviewDecision{Action: "approve"}, control.Params(string(tk.ID)))
	require.NoError(t, err)
	require.NoError(t, f.sweepWorkflow(ctx))
	assert.Equal(t, "done", f.stage(tk.ID))
}

// Cancelling an epic whose child has no workflow row.
func TestCancelEpicLeavesPlainChild(t *testing.T) {
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte(workflowOn))
	run(t, d, p)
	ctx := context.Background()
	user := userClient(p)
	epic, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "epic", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = d.tickets.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{Ticket: epic.ID, Stage: tickets.StageLeadWorking, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "a9"}})
	require.NoError(t, err)
	child, err := d.tickets.Create(ctx, ident.AgentPrincipal("a9", epic.ID), &tickets.NewTicket{Title: "child"})
	require.NoError(t, err)
	_, err = control.Call(ctx, user, api.UpdateTicketRoute, &api.TicketChange{Status: new("done")}, control.Params(string(epic.ID)))
	require.Error(t, err)
	t.Log("mark done says:", err)
	_, err = control.Call(ctx, user, api.UpdateTicketRoute, &api.TicketChange{Status: new("cancelled")}, control.Params(string(epic.ID)))
	require.Error(t, err, "cancelling an epic with open children needs an explicit choice")
	assert.Contains(t, err.Error(), string(child.ID), "the refusal lists the open child")
	_, err = control.Call(ctx, user, api.UpdateTicketRoute, &api.TicketChange{Status: new("cancelled"), WithChildren: true}, control.Params(string(epic.ID)))
	require.NoError(t, err)
	got, err := d.tickets.Get(ctx, child.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusCancelled, got.Status)
}

// A PR-closed notice while the owner has a question open to the user.
func TestPRClosedAnswersQuestion(t *testing.T) {
	f := newForgeDaemon(t, "")
	ctx := t.Context()
	_, err := f.Daemon.tickets.ChangeWorkflow(ctx, ident.UserPrincipal(), f.ticket, &tickets.WorkflowChange{
		Event: tickets.WorkflowAppoint{WorkflowEventBase: systemEventBase(), Role: tickets.RoleDev, Agent: "a1"}})
	require.NoError(t, err)
	_, err = f.state.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "?"})
	require.NoError(t, err)
	f.reportPRClosed(ctx, f.ticket, pull12)
	open, err := f.state.Messages.OpenAsksFrom(ctx, "a1")
	require.NoError(t, err)
	for _, m := range f.told() {
		t.Log(m.From, m.Kind, m.Body)
	}
	assert.Len(t, open, 1)
}

// The change that finishes a workflow ticket with no agent must not reopen it.
func TestPersonFinishingNoAgentTicketDoesNotReopenIt(t *testing.T) {
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte(workflowOn))
	run(t, d, p)
	ctx := context.Background()
	user := userClient(p)
	for _, status := range []string{"done", "cancelled"} {
		t.Run(status, func(t *testing.T) {
			tk, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "no agent " + status, Status: tickets.StatusOpen})
			require.NoError(t, err)
			_, err = d.tickets.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
				Ticket: tk.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
			})
			require.NoError(t, err)
			_, err = control.Call(ctx, user, api.UpdateTicketRoute, &api.TicketChange{Status: &status}, control.Params(string(tk.ID)))
			require.NoError(t, err)
			wf, err := d.tickets.GetWorkflow(ctx, tk.ID)
			require.NoError(t, err)
			got, err := d.tickets.Get(ctx, tk.ID)
			require.NoError(t, err)
			assert.Equal(t, tickets.Stage(status), wf.Stage)
			assert.Equal(t, tickets.Status(status), got.Status)
		})
	}
}
