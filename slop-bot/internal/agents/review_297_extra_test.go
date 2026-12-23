package agents_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type listFailTickets struct {
	tickets.TicketingSystem
	err error
}

func (l listFailTickets) ListWorkflows(context.Context, bool) ([]*tickets.Workflow, error) {
	return nil, l.err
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
	f.racing.TicketingSystem = listFailTickets{TicketingSystem: f.racing.TicketingSystem, err: errors.New("down")}
	assert.Empty(t, f.mgr.ReadWorkflowRowsForTest(f.ctx(), false).All())
}
