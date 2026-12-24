package agents_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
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

func TestWorkflowRowReadErrorsAndRowlessTicketsStayOut(t *testing.T) {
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
	_, _, err = f.mgr.WorkflowForForTest(ctx, nil, tk)
	assert.ErrorIs(t, err, boom)
	f.restartWith(func() { f.racing.TicketingSystem = base })

	// Existing rowless ticket stays outside even while new tickets default in.
	wf, role, err := f.mgr.WorkflowForForTest(ctx, rows, tk)
	assert.NoError(t, err)
	assert.Nil(t, wf, "no row is created for a rowless ticket")
	assert.Empty(t, role)
	assert.Empty(t, f.mgr.ReadWorkflowRowsForTest(ctx, true).All(), "the rowless ticket stays out of the workflow")

	real, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "t", Status: tickets.StatusOpen})
	assert.NoError(t, err)
	_, err = f.mgr.Flow().Ensure(ctx, &tickets.Workflow{
		Ticket: real.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	assert.NoError(t, err)
	assert.False(t, f.mgr.TicketStartedWorkForTest(ctx, &teamflow.Rows{}, &tickets.Ticket{ID: real.ID, Status: tickets.StatusOpen}))
}

func TestWorkflowMessageRoleAndEmptyPRs(t *testing.T) {
	t.Parallel()
	f := newFixture(t, rolePoolCfg)
	wf := &tickets.Workflow{Ticket: "1", Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "dev"}}
	assert.Equal(t, "", f.mgr.WorkflowMessageRole(nil, tickets.WorkflowMessage{}))
	assert.Equal(t, "", f.mgr.WorkflowMessageRole(wf, tickets.WorkflowMessage{Kind: "outbox"}))
	assert.NotEmpty(t, f.mgr.WorkflowMessageRole(wf, tickets.WorkflowMessage{Stage: tickets.StageDevWorking}))
	open := map[string]string{}
	agents.AddWorkflowPRsForTest(open, &tickets.Workflow{Ctx: tickets.WorkflowCtx{PRs: []tickets.PullRequest{{}, {ID: "p", Head: "h"}}}})
	assert.Equal(t, map[string]string{"p": "h"}, open)
}
