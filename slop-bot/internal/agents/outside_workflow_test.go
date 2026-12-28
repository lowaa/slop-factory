package agents_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// underWay walks ticket id on to in_progress.
func (f *fixture) underWay(id ident.TicketID) {
	f.t.Helper()
	for _, st := range []tickets.Status{tickets.StatusOpen, tickets.StatusInProgress} {
		if f.ticket(id).Status == tickets.StatusInProgress {
			return
		}
		_, err := f.tickets.Update(context.Background(), ident.UserPrincipal(), id, &tickets.TicketChange{Status: new(st)})
		require.NoError(f.t, err)
	}
}

// Outside the workflow a ticket comment of "merge" is a go-ahead only as a
// tell of it is: to an agent waiting on one.
func TestOutsideTheWorkflowAMergeCommentGrantsOnlyAnAgentWaitingToMerge(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	f.warnsOfNothing()
	ctx := f.ctx()
	s, tk, by := f.startedAgent("t", nil)

	f.mgr.NoticeComment(ctx, ident.UserPrincipal(), tk.ID, "merge")
	assert.False(t, f.mergeGranted(tk.ID), "the agent is working: \"merge\" is just a comment")

	f.turn(s, func() { require.NoError(t, f.mgr.ReadyToMerge(ctx, by, "")) })
	f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == by.Agent && toState(state.StateWaitingMerge)(e) })
	f.mgr.NoticeComment(ctx, ident.UserPrincipal(), tk.ID, "don't merge yet")
	assert.False(t, f.mergeGranted(tk.ID), "only the bare word")
	f.mgr.NoticeComment(ctx, ident.UserPrincipal(), tk.ID, "Merge.")
	assert.True(t, f.mergeGranted(tk.ID), "waiting on the go-ahead")
}

// Outside the workflow an agent finishes its ticket's work while the
// ticket is blocked, as before the workflow.
func TestOutsideTheWorkflowAnAgentFinishesItsBlockedTicketUnderWay(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	ctx := f.ctx()
	s, tk, by := f.startedAgent("t", nil)
	f.underWay(tk.ID)
	blocker, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "blocker"})
	require.NoError(t, err)
	_, err = f.tickets.AddBlocker(ctx, ident.UserPrincipal(), tk.ID, blocker.ID)
	require.NoError(t, err)
	assert.Contains(t, f.user(s).Text, "blocked", "the agent hears of its blocker first")

	f.turn(s, func() { require.NoError(t, f.mgr.Done(ctx, by, "shipped")) })
	f.await(agents.EventFinished, of(by.Agent))
	assert.Equal(t, tickets.StatusDone, f.ticket(tk.ID).Status)
}

// In the workflow the same agent is held back until its blockers are done.
func TestInTheWorkflowABlockedTicketCantBeFinished(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := f.ctx()
	tk := f.workflowTask("blocked dev work")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s := f.session()
	f.user(s)
	dev := f.agentFor(tk.ID)
	f.underWay(tk.ID)
	blocker, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "blocker"})
	require.NoError(t, err)
	_, err = f.tickets.AddBlocker(ctx, ident.UserPrincipal(), tk.ID, blocker.ID)
	require.NoError(t, err)

	f.roleTurn(s, func() {
		require.ErrorIs(t, f.mgr.Done(ctx, ident.AgentPrincipal(dev.ID, tk.ID), "shipped"), agents.ErrCantFinish)
	})
	assert.Equal(t, tickets.StatusInProgress, f.ticket(tk.ID).Status)
}

func TestReviewOutsideTheWorkflowIsRefusedAsWorkflowOff(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	ctx := context.Background()
	plain, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{
		Title: "Plain ticket", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusOpen,
	})
	require.NoError(t, err)
	f.mgr.Kick()
	f.await(agents.EventSpawned, heldFor(plain.ID))
	f.mgr.WaitStarts()
	s := f.session()
	f.user(s)
	dev := f.agentFor(plain.ID)
	f.roleTurn(s, func() {
		require.ErrorIs(t, f.mgr.Review(ctx, ident.AgentPrincipal(dev.ID, plain.ID), "submit", "", "done"), agents.ErrWorkflowOff)
	})
}

// An explicit workflow task uses its chart even when workflow.enabled is off.
func TestAnExplicitWorkflowTaskUsesTheChartWithTheDefaultOff(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	ctx := f.ctx()
	tk, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{
		Title: "explicit task", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusOpen,
		Workflow: &tickets.Workflow{Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}},
	})
	require.NoError(t, err)
	f.mgr.Kick()
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s := f.session()
	k := f.user(s)
	assert.Contains(t, k.Text, "You are the dev for ticket")
	dev := f.agentFor(tk.ID)
	assert.Equal(t, state.PoolDev, dev.Pool)
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, "dev_working", string(wf.Stage), "the dev's start advances the chart even with the default off")
}

// The manager's late check still refuses old rows if a start reaches it.
func TestStartRefusesLegacyWorkflowRows(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	tk, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "old"})
	require.NoError(t, err)
	require.NoError(t, f.mgr.Stop(ctx))
	require.NoError(t, f.stateDB.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewRaw(`INSERT INTO workflow_tickets
			(ticket_id, kind, role, stage, created_at, updated_at)
			VALUES (?, 'epic', 'lead', 'lead_intake', 1, 1)`, string(tk.ID)).Exec(ctx)
		return err
	}))
	m := f.newManager(&fakeHarness{h: f.fakeHarness(), names: f.names, hooks: f.hooks})
	err = m.Start(ctx)
	require.Error(t, err)
	assert.ErrorContains(t, err, "old workflow row")
	assert.Contains(t, err.Error(), "slop-bot cordon")
}
