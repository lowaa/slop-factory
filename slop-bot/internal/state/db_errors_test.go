package state_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
)

// A database call that fails is reported with the operation it was part of.
// An already-cancelled context fails a statement deterministically.
func TestDatabaseFailuresAreWrappedWithTheirOperation(t *testing.T) {
	t.Parallel()
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	tests := []struct {
		name    string
		call    func(ctx context.Context, f *fixture) error
		wantMsg string
	}{
		{
			name:    "listing live agents",
			call:    func(ctx context.Context, f *fixture) error { _, err := f.Agents.ListLive(ctx); return err },
			wantMsg: "state: listing live agents",
		},
		{
			name:    "reading an agent",
			call:    func(ctx context.Context, f *fixture) error { _, err := f.Agents.Get(ctx, "a1"); return err },
			wantMsg: "state: reading an agent",
		},
		{
			name:    "reading a setting",
			call:    func(ctx context.Context, f *fixture) error { _, _, err := f.Settings.Autonomy(ctx); return err },
			wantMsg: "state: reading setting",
		},
		{
			// Not "making the machine id": what couldn't be read must not be
			// replaced.
			name:    "reading the machine id",
			call:    func(ctx context.Context, f *fixture) error { _, err := f.Settings.MachineID(ctx); return err },
			wantMsg: "state: reading setting",
		},
		{
			name: "listing messages",
			call: func(ctx context.Context, f *fixture) error {
				_, err := f.Messages.Pending(ctx, state.UserParty)
				return err
			},
			wantMsg: "state: listing messages",
		},
		{
			name:    "revoking a merge grant",
			call:    func(ctx context.Context, f *fixture) error { return f.MergeGrants.Revoke(ctx, "7") },
			wantMsg: "state: revoking ticket 7's merge grant",
		},
		{
			name:    "reading reviews",
			call:    func(ctx context.Context, f *fixture) error { _, err := f.Reviews.ForTicket(ctx, "7"); return err },
			wantMsg: "state: reading reviews",
		},
		{
			name:    "reading a debt item",
			call:    func(ctx context.Context, f *fixture) error { _, err := f.Debts.Get(ctx, 1); return err },
			wantMsg: "state: reading debt item 1",
		},
		{
			name: "listing debt items",
			call: func(ctx context.Context, f *fixture) error {
				_, err := f.Debts.List(ctx, &state.DebtQuery{})
				return err
			},
			wantMsg: "state: listing debt items",
		},
		{
			name:    "counting open debt items",
			call:    func(ctx context.Context, f *fixture) error { _, err := f.Debts.OpenCounts(ctx); return err },
			wantMsg: "state: counting open debt items",
		},
		{
			name:    "settling a ticket's debt items",
			call:    func(ctx context.Context, f *fixture) error { return f.Debts.TicketEnded(ctx, "7", true) },
			wantMsg: "state: settling ticket 7's debt items",
		},
		{
			name:    "reading a merge grant",
			call:    func(ctx context.Context, f *fixture) error { _, err := f.MergeGrants.Granted(ctx, "7"); return err },
			wantMsg: "state: reading ticket 7's merge grant",
		},
		{
			name: "checking a ticket for a released agent",
			call: func(ctx context.Context, f *fixture) error {
				_, err := f.Agents.ReleasedForTicket(ctx, "7")
				return err
			},
			wantMsg: "state: checking ticket 7 for a released agent",
		},
		{
			name:    "reading an agent's history",
			call:    func(ctx context.Context, f *fixture) error { _, err := f.Agents.History(ctx, "a1"); return err },
			wantMsg: "state: reading history of agent a1",
		},
		{
			name:    "reading the latest event",
			call:    func(ctx context.Context, f *fixture) error { _, err := f.Events.Latest(ctx); return err },
			wantMsg: "state: reading the latest event",
		},
		{
			name:    "reading an ask",
			call:    func(ctx context.Context, f *fixture) error { _, err := f.Messages.GetAsk(ctx, 1); return err },
			wantMsg: "state: reading ask 1",
		},
		{
			name: "finding a permission ask",
			call: func(ctx context.Context, f *fixture) error {
				_, err := f.Messages.OpenPermissionAsk(ctx, "a1", "req-1")
				return err
			},
			wantMsg: "state: finding agent a1's ask for request req-1",
		},
		{
			name:    "setting a cursor",
			call:    func(ctx context.Context, f *fixture) error { return f.Cursors.Set(ctx, "local", "1") },
			wantMsg: "state: setting cursor of local",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			err := tc.call(cancelled, f)
			require.Error(t, err)
			assert.ErrorContains(t, err, tc.wantMsg)
			assert.ErrorIs(t, err, context.Canceled)
		})
	}
}

func TestSetStateReportsAFailedUpdate(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	err := sqlitextest.Exec(t, f.db, `CREATE TRIGGER no_agent_updates BEFORE UPDATE ON agents
		BEGIN SELECT RAISE(ABORT, 'agent updates refused'); END`)
	require.NoError(t, err)

	changed, err := f.Agents.SetState(ctx, &state.Transition{Agent: "a1", To: state.StateReleased})
	require.Error(t, err)
	assert.False(t, changed)
	assert.ErrorContains(t, err, "state: setting agent a1 to "+string(state.StateReleased))
	assert.ErrorContains(t, err, "agent updates refused")
}

func TestCreateReportsAFailedRunInsert(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	err := sqlitextest.Exec(t, f.db, `CREATE TRIGGER no_runs BEFORE INSERT ON agent_runs
		BEGIN SELECT RAISE(ABORT, 'run refused'); END`)
	require.NoError(t, err)

	_, err = f.Agents.Create(ctx, newAgent("a1", "1"))
	require.ErrorContains(t, err, "state: creating the run of agent a1")
	assert.ErrorContains(t, err, "run refused")
	// No agent without its run.
	assert.Zero(t, f.count(t, "agents"))
}

func TestCreateReportsAFailedStateHistoryInsert(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	err := sqlitextest.Exec(t, f.db, `CREATE TRIGGER no_history BEFORE INSERT ON agent_state_changes
		BEGIN SELECT RAISE(ABORT, 'history refused'); END`)
	require.NoError(t, err)

	_, err = f.Agents.Create(ctx, newAgent("a1", "1"))
	require.Error(t, err)
	assert.ErrorContains(t, err, "state: recording state change of agent a1")
	assert.ErrorContains(t, err, "history refused")
	// The agent insert is rolled back with the history it could not record.
	assert.Zero(t, f.count(t, "agents"))
}

// Reads that fail against a table the database can't serve are
// reported with their operation.
func TestStoreCallsReportAFailedStatementWithTheirOperation(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		drop    string
		call    func(ctx context.Context, f *fixture) error
		wantMsg string
	}{
		{
			name:    "reading a cursor",
			drop:    "cursors",
			call:    func(ctx context.Context, f *fixture) error { _, _, err := f.Cursors.Get(ctx, "local"); return err },
			wantMsg: "state: reading cursor of local",
		},
		{
			name:    "listing transcripts",
			drop:    "transcripts",
			call:    func(ctx context.Context, f *fixture) error { _, err := f.Transcripts.Expired(ctx, t0); return err },
			wantMsg: "state: listing transcripts",
		},
		{
			name:    "listing agents",
			drop:    "agents",
			call:    func(ctx context.Context, f *fixture) error { _, err := f.Agents.ListLive(ctx); return err },
			wantMsg: "state: listing live agents",
		},
		{
			name: "setting the host's state",
			drop: "settings",
			call: func(ctx context.Context, f *fixture) error {
				return f.Settings.SetHostService(ctx, &state.HostService{State: state.HostDraining, Since: t0}, &state.NewEvent{Type: "host.draining"})
			},
			wantMsg: "state: setting host.service",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			require.NoError(t, f.exec(t, "DROP TABLE "+tc.drop))

			err := tc.call(context.Background(), f)
			require.Error(t, err)
			assert.ErrorContains(t, err, tc.wantMsg)
			assert.ErrorContains(t, err, "no such table")
		})
	}
}
