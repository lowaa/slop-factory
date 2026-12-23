package agents_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type listFailTickets struct {
	tickets.TicketingSystem
	err       error
	getErr    error
	ensureErr error
	noRow     bool
}

func (l listFailTickets) ListWorkflows(context.Context, bool) ([]*tickets.Workflow, error) {
	return nil, l.err
}

func (l listFailTickets) GetWorkflow(ctx context.Context, id ident.TicketID) (*tickets.Workflow, error) {
	if l.noRow {
		return nil, nil
	}
	if l.getErr != nil {
		return nil, l.getErr
	}
	return l.TicketingSystem.GetWorkflow(ctx, id)
}

func (l listFailTickets) EnsureWorkflow(ctx context.Context, by ident.Principal, wf *tickets.Workflow) (*tickets.Workflow, error) {
	if l.ensureErr != nil {
		return nil, l.ensureErr
	}
	return l.TicketingSystem.EnsureWorkflow(ctx, by, wf)
}

func TestDeferRowlessAndWorkflowRowReadErrors(t *testing.T) {
	t.Parallel()
	f := newFixture(t, rolePoolCfg)
	tk := &tickets.Ticket{ID: "task"}
	assert.False(t, f.mgr.DeferRowlessForTest(nil, tk))
	rows := &teamflow.Rows{}
	assert.True(t, f.mgr.DeferRowlessForTest(rows, tk))
	assert.False(t, f.mgr.DeferRowlessForTest(rows, tk))
	rows.Put(&tickets.Workflow{Ticket: tk.ID})
	assert.False(t, f.mgr.DeferRowlessForTest(rows, tk))
	off := newFixture(t, "harnesses: {claude-code: {}}\n")
	assert.False(t, off.mgr.DeferRowlessForTest(&teamflow.Rows{}, tk))
	base := f.racing.TicketingSystem
	f.restartWith(func() {
		f.racing.TicketingSystem = listFailTickets{TicketingSystem: base, err: errors.New("down")}
	})
	assert.Empty(t, f.mgr.ReadWorkflowRowsForTest(f.ctx(), false).All())
}

func TestWorkflowForAndStartedWorkReadFreshRows(t *testing.T) {
	t.Parallel()
	f := newFixture(t, rolePoolCfg)
	ctx := f.ctx()
	tk := &tickets.Ticket{ID: "task"}
	rows := &teamflow.Rows{}
	boom := errors.New("boom")
	base := f.racing.TicketingSystem
	f.restartWith(func() {
		f.racing.TicketingSystem = listFailTickets{TicketingSystem: base, getErr: boom}
	})
	_, _, err := f.mgr.WorkflowForForTest(ctx, rows, tk)
	assert.ErrorIs(t, err, boom)
	f.restartWith(func() {
		f.racing.TicketingSystem = listFailTickets{TicketingSystem: base, noRow: true, ensureErr: boom}
	})
	_, _, err = f.mgr.WorkflowForForTest(ctx, rows, tk)
	assert.ErrorIs(t, err, boom)
	f.restartWith(func() { f.racing.TicketingSystem = base })

	real, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "t", Status: tickets.StatusOpen})
	assert.NoError(t, err)
	_, err = f.mgr.Flow().Ensure(ctx, &tickets.Workflow{
		Ticket: real.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	assert.NoError(t, err)
	assert.False(t, f.mgr.TicketStartedWorkForTest(ctx, &teamflow.Rows{}, &tickets.Ticket{ID: real.ID, Status: tickets.StatusOpen}))
}
