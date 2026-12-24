package agents

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type legacyCfg struct{ c *config.Config }

func (l legacyCfg) Current() *config.Config { return l.c }

type legacyTickets struct {
	tickets.TicketingSystem
	getErr error
}

func (l legacyTickets) ListWorkflows(context.Context, bool) ([]*tickets.Workflow, error) {
	return nil, nil
}
func (l legacyTickets) Get(context.Context, ident.TicketID) (*tickets.Ticket, error) {
	return nil, l.getErr
}

func TestCheckLegacyWorkflowUsesTicketingAndRefuses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	st, err := state.Open(ctx, &state.Options{Path: path, Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	db, err := sqlitex.Open(ctx, &sqlitex.Options{Path: path, Migrations: state.Migrations(), Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	require.NoError(t, db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewRaw(`INSERT INTO workflow_tickets
			(ticket_id, kind, role, stage, created_at, updated_at) VALUES ('1', 'epic', 'lead', 'lead_intake', 0, 0)`).Exec(ctx)
		return err
	}))
	require.NoError(t, db.Close())

	cfg := &config.Config{Concurrency: config.Concurrency{MaxLive: 1}}
	cfg.Workflow.Enabled = true
	m := newManager(&Options{Config: legacyCfg{cfg}, State: st, Tickets: legacyTickets{getErr: errors.New("boom")}})
	err = m.checkLegacyWorkflow(ctx)
	require.ErrorContains(t, err, "checking the old workflow rows against ticketing")

	m.opts.Tickets = nil
	err = m.checkLegacyWorkflow(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "workflow_tickets")
}

type failingRows struct {
	tickets.TicketingSystem
	err error
}

func (f failingRows) ListWorkflows(context.Context, bool) ([]*tickets.Workflow, error) {
	return nil, f.err
}

func TestAWorkflowRowsReadErrorKeepsTheKnownPools(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{Concurrency: config.Concurrency{MaxLive: 1}}
	m := newManager(&Options{Config: legacyCfg{cfg}, Concurrency: cfg, Logger: slog.New(slog.DiscardHandler)})
	m.flow = teamflow.New(teamflow.Options{Tickets: failingRows{err: errors.New("boom")}})
	m.workflowInUse.Store(true)

	m.readWorkflowRows(context.Background(), false)
	require.True(t, m.workflowInUse.Load(), "one failed read must not hide the role pools")

	var leads bool
	for _, u := range m.PoolUsage() {
		if u.Pool == state.PoolLead {
			leads = true
		}
	}
	assert.True(t, leads, "the role pools stay visible after a failed read")
}

func TestASuccessfulEmptyRowsReadClearsTheWorkflowPools(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{Concurrency: config.Concurrency{MaxLive: 1}}
	m := newManager(&Options{Config: legacyCfg{cfg}, Concurrency: cfg, Logger: slog.New(slog.DiscardHandler)})
	m.flow = teamflow.New(teamflow.Options{Tickets: legacyTickets{}})
	m.workflowInUse.Store(true)

	m.readWorkflowRows(context.Background(), false)
	assert.False(t, m.workflowInUse.Load())
}
