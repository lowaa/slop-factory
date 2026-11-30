package agents

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// A blocker notice the machine asks for is queued once, by the agent's
// record: offered again before or after it is recorded, it isn't queued
// twice; and the record says told only once the notice is queued. A
// change back is told in its turn.
func TestABlockerNoticeIsToldOnceByItsRecord(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 4)
	m.opts.Logger = slog.New(slog.DiscardHandler)
	m.opts.State = openState(t, clock.Real{})
	m.wire()
	ctx := context.Background()
	a := idleAgent("a1", time.Time{})
	a.m = m
	_, err := m.opts.State.Agents.Create(ctx, &state.NewAgent{
		ID: a.id, Ticket: a.ticket, Harness: "claude-code", Driver: "rpc", Pool: state.PoolNormal,
		State: state.StateWorking, Reason: "test", TokenHash: strings.Repeat("0", 64),
	})
	require.NoError(t, err)
	blocked := agentfsm.Notify{Notice: agentfsm.NoticeBlocked, Detail: "now blocked by 2"}
	unblocked := agentfsm.Notify{Notice: agentfsm.NoticeUnblocked, Detail: "blockers done"}

	for range 3 {
		require.True(t, a.runBooks(ctx, blocked, nil))
	}
	assert.Equal(t, 1, a.pendingWith(t, "now blocked"))
	rec, err := m.opts.State.Agents.Get(ctx, a.id)
	require.NoError(t, err)
	assert.True(t, rec.BlockedTold)

	require.True(t, a.runBooks(ctx, unblocked, nil))
	require.True(t, a.runBooks(ctx, unblocked, nil))
	assert.Equal(t, 1, a.pendingWith(t, "blockers done"))
	rec, err = m.opts.State.Agents.Get(ctx, a.id)
	require.NoError(t, err)
	assert.False(t, rec.BlockedTold)
}

// A notice that couldn't be queued leaves the record untold, so the next
// offer tells it: once, and recorded then.
func TestABlockerNoticeThatCantBeQueuedIsToldWhenOfferedAgain(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 4)
	m.opts.Logger = slog.New(slog.DiscardHandler)
	db := sqlitextest.Open(t, state.Migrations())
	m.opts.State = state.New(db, clock.Real{})
	m.wire()
	ctx := context.Background()
	a := idleAgent("a2", time.Time{})
	a.m = m
	_, err := m.opts.State.Agents.Create(ctx, &state.NewAgent{
		ID: a.id, Ticket: a.ticket, Harness: "claude-code", Driver: "rpc", Pool: state.PoolNormal,
		State: state.StateWorking, Reason: "test", TokenHash: strings.Repeat("0", 64),
	})
	require.NoError(t, err)
	blocked := agentfsm.Notify{Notice: agentfsm.NoticeBlocked, Detail: "now blocked by 2"}
	// Only the inbox fails: the record's own write still goes through.
	require.NoError(t, sqlitextest.Exec(t, db,
		"CREATE TRIGGER inject_failure BEFORE INSERT ON messages BEGIN SELECT RAISE(ABORT, 'injected'); END"))

	require.True(t, a.runBooks(ctx, blocked, nil))

	rec, err := m.opts.State.Agents.Get(ctx, a.id)
	require.NoError(t, err)
	assert.False(t, rec.BlockedTold, "untold, for the next offer")

	require.NoError(t, sqlitextest.Exec(t, db, "DROP TRIGGER inject_failure"))
	require.True(t, a.runBooks(ctx, blocked, nil))
	require.True(t, a.runBooks(ctx, blocked, nil))
	assert.Equal(t, 1, a.pendingWith(t, "now blocked"))
	rec, err = m.opts.State.Agents.Get(ctx, a.id)
	require.NoError(t, err)
	assert.True(t, rec.BlockedTold)
}

// pendingWith counts a's pending messages that contain text.
func (a *agent) pendingWith(t *testing.T, text string) int {
	t.Helper()
	msgs, err := a.m.opts.State.Messages.Pending(context.Background(), state.AgentParty(a.id))
	require.NoError(t, err)
	n := 0
	for _, msg := range msgs {
		if strings.Contains(msg.Body, text) {
			n++
		}
	}
	return n
}
