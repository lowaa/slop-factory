package daemon

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type failingTicketGet struct {
	tickets.TicketingSystem
	ticket ident.TicketID
	err    error
}

func (f *failingTicketGet) Get(ctx context.Context, id ident.TicketID) (*tickets.Ticket, error) {
	if id == f.ticket {
		return nil, f.err
	}
	return f.TicketingSystem.Get(ctx, id)
}

func TestActiveChildrenLogsATicketLookupFailure(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	d := &Daemon{
		opts:    &Options{Logger: slog.New(slog.NewTextHandler(&logs, nil))},
		tickets: &failingTicketGet{ticket: "2", err: errors.New("lookup exploded")},
	}
	rows := []*tickets.Workflow{
		{Ticket: "1", Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}},
		{Ticket: "2", Parent: "1", Stage: tickets.StageDevWorking, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}},
	}
	assert.Empty(t, d.activeChildren(t.Context(), rows, "1"))
	logged := logs.String()
	assert.Contains(t, logged, "workflow: periodic lead sweep reading a child")
	assert.Contains(t, logged, "epic=1")
	assert.Contains(t, logged, "ticket=2")
	assert.Contains(t, logged, "lookup exploded")
}

type blockingSweepGet struct {
	tickets.TicketingSystem
	epic    ident.TicketID
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
}

func (b *blockingSweepGet) Get(ctx context.Context, id ident.TicketID) (*tickets.Ticket, error) {
	if id == b.epic && b.armed.CompareAndSwap(true, false) {
		close(b.entered)
		<-b.release
	}
	return b.TicketingSystem.Get(ctx, id)
}

func TestALeadSweepHoldsTheSweepLockWhileItRuns(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	ctx := t.Context()
	d := newDaemonWithConfig(t, p, []byte("user: ada\nharnesses: {claude-code: {}}\nworkflow: {enabled: true}\n"))
	require.NoError(t, d.open(ctx))
	t.Cleanup(func() { _ = d.close() })
	_, err := d.build(ctx)
	require.NoError(t, err)

	tk, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "epic"})
	require.NoError(t, err)
	epic := ident.TicketID(tk.ID)
	_, err = d.tickets.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: epic, Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic},
	})
	require.NoError(t, err)

	blocking := &blockingSweepGet{
		TicketingSystem: d.tickets, epic: epic,
		entered: make(chan struct{}), release: make(chan struct{}),
	}
	blocking.armed.Store(true)
	d.tickets = blocking
	done := make(chan error, 1)
	go func() { done <- d.askLeads(ctx) }()
	<-blocking.entered
	if !assert.False(t, d.leadSweeps.TryLock(), "a sweep in flight holds the lock until its notice is written") {
		d.leadSweeps.Unlock()
	}
	close(blocking.release)
	require.NoError(t, <-done)
	require.True(t, d.leadSweeps.TryLock(), "the sweep releases the lock when it is done")
	d.leadSweeps.Unlock()
}
