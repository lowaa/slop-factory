package state_test

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	clock "github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/state/statetest"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
)

var t0 = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

type fixture struct {
	*state.State
	db    *sqlitex.DB
	clock *clock.Fake
}

// newFixture is a fresh state.db of the test's own, on a fake clock at t0.
func newFixture(t *testing.T, with ...func(*sqlitex.Options)) *fixture {
	t.Helper()
	db := sqlitextest.Open(t, state.Migrations(), with...)
	clk := clock.NewFake(t0)
	s := state.New(db, clk)
	t.Cleanup(func() { _ = s.Close() })
	return &fixture{State: s, db: db, clock: clk}
}

// newAgent is a minimal valid NewAgent; the token is derived from the id.
func newAgent(id ident.AgentID, ticket ident.TicketID) *state.NewAgent {
	return &state.NewAgent{
		ID: id, Ticket: ticket, Harness: "claude-code", Driver: "rpc",
		Pool: state.PoolNormal, State: state.StateStarting, TokenHash: control.HashToken("token-" + string(id)),
	}
}

func (f *fixture) createAgent(t *testing.T, id ident.AgentID, ticket ident.TicketID) *state.Agent {
	t.Helper()
	a, err := f.Agents.Create(context.Background(), newAgent(id, ticket))
	require.NoError(t, err)
	return a
}

// askers creates live agents, each on a ticket of its own: an ask must come
// from one.
func (f *fixture) askers(t *testing.T, ids ...ident.AgentID) {
	t.Helper()
	for _, id := range ids {
		f.createAgent(t, id, ident.TicketID("t-"+string(id)))
	}
}

func (f *fixture) setState(t *testing.T, id ident.AgentID, to state.AgentState) {
	t.Helper()
	changed, err := f.Agents.SetState(context.Background(), &state.Transition{Agent: id, To: to})
	require.NoError(t, err)
	require.True(t, changed)
}

// park records agent id, in starting, parked at t0.
func (f *fixture) park(t *testing.T, id ident.AgentID) {
	t.Helper()
	_, err := f.Agents.SetState(context.Background(), &state.Transition{Agent: id, To: state.StateStarting, Run: &state.Run{ParkedAt: ptr(t0)}})
	require.NoError(t, err)
}

func (f *fixture) count(t *testing.T, table string) int64 {
	t.Helper()
	n, err := f.db.Reader().NewSelect().Table(table).Count(context.Background())
	require.NoError(t, err)
	return n
}

// exec runs one statement behind the stores' backs.
func (f *fixture) exec(t *testing.T, query string, args ...any) error {
	t.Helper()
	return sqlitextest.Exec(t, f.db, query, args...)
}

// insertOldAgent records a starting agent and its first state change in a
// database an older slop-bot left (migrationsUpTo), in columns every version
// has: Create writes today's columns, which an older schema lacks.
func insertOldAgent(t *testing.T, db *sqlitex.DB, id ident.AgentID, ticket ident.TicketID) {
	t.Helper()
	require.NoError(t, sqlitextest.Exec(t, db, `INSERT INTO agents
		(id, ticket_id, harness, driver, pool, state, state_since, token_hash, created_at)
		VALUES (?, ?, 'claude-code', 'rpc', 'normal', 'starting', 0, ?, 0)`,
		string(id), string(ticket), control.HashToken("token-"+string(id))))
	require.NoError(t, sqlitextest.Exec(t, db,
		`INSERT INTO agent_state_changes (agent_id, to_state, at) VALUES (?, 'starting', 0)`, string(id)))
}

// migrationsUpTo is state.db's migrations through version n.
func migrationsUpTo(t *testing.T, n int) fs.FS { return statetest.MigrationsUpTo(t, n) }

// upgraded is the stores over a database an older slop-bot left: migrated by
// old alone, given rows by populate, then opened with today's migrations.
func upgraded(t *testing.T, old fs.FS, populate func(*sqlitex.DB)) *fixture {
	t.Helper()
	path := t.TempDir() + "/state.db"
	before, err := sqlitex.Open(t.Context(), &sqlitex.Options{Path: path, Migrations: old, Logger: discardLogger()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = before.Close() })
	populate(before)
	require.NoError(t, before.Close())

	db, err := sqlitex.Open(t.Context(), &sqlitex.Options{Path: path, Migrations: state.Migrations(), Logger: discardLogger()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	clk := newFakeClock()
	s := state.New(db, clk)
	t.Cleanup(func() { _ = s.Close() })
	return &fixture{State: s, db: db, clock: clk}
}

func isConflict(err error) bool { return errors.Is(err, state.ErrConflict) }

func ptr[T any](v T) *T { return &v }

func discardLogger() *slog.Logger { return slog.New(slog.DiscardHandler) }

func newFakeClock() *clock.Fake { return clock.NewFake(t0) }
