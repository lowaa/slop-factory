package agents

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
)

// openState is a real state.db of the test's own.
func openState(t *testing.T, clk clock.Clock) *state.State {
	t.Helper()
	return openStateAt(t, clk, filepath.Join(t.TempDir(), "state.db"))
}

func openStateAt(t *testing.T, clk clock.Clock, path string) *state.State {
	t.Helper()
	sqlitextest.Seed(t, path, state.Migrations())
	st, err := state.Open(context.Background(), &state.Options{Path: path, Logger: slog.New(slog.DiscardHandler), Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// storedAgent is a bare agent of a bare manager over a real state.db holding
// its record, for the moves that read the store. It runs no actor: its
// status is published by hand, as working with a conversation up.
func storedAgent(t *testing.T) *agent {
	t.Helper()
	return storedAgentAt(t, filepath.Join(t.TempDir(), "state.db"))
}

// storedAgentAt is storedAgent with its state.db at path, for a test that
// changes the database under it.
func storedAgentAt(t *testing.T, path string) *agent {
	t.Helper()
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC))
	st := openStateAt(t, clk, path)
	_, err := st.Agents.Create(ctx, &state.NewAgent{
		ID: "a1", Ticket: "1", Harness: "claude-code", Driver: "test", Pool: state.PoolNormal,
		State: state.StateWorking, Reason: "test", TokenHash: control.HashToken("token"),
	})
	require.NoError(t, err)
	m := bareManager(t, 1)
	m.opts.State, m.opts.Clock, m.opts.Logger = st, clk, slog.New(slog.DiscardHandler)
	m.opts.Credentials = control.AgentTokens{}
	// A briefing names the ticket's branches; a test that needs more of the
	// worktrees sets its own.
	m.opts.Worktrees = prefixOnly{}
	m.wire()
	m.cfg().Agents.Nudges = 3
	m.kick = make(chan struct{}, 1)
	a := &agent{deps: m.agentDeps, id: "a1", ticket: "1", pool: state.PoolNormal}
	a.status.Store(&agentfsm.Status{State: state.StateWorking, Active: true, ConvUp: true, Turning: true})
	a.setSession(&session{conv: idleConv{}, exited: make(chan struct{})})
	return a
}
