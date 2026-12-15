package agents

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// These test the sweeps at their own seam, over a real state.db: what the
// lease sweep hands back (it owns no agent, so the hand-back is a fake that
// records what it was asked and runs the release it was given), and what
// the user is reminded of.

type sweeping struct {
	s      *sweeper
	r      *agent
	clk    *clock.Fake
	back   []string
	events []string
	logs   bytes.Buffer
}

func newSweeping(t *testing.T) *sweeping {
	t.Helper()
	r := storedAgent(t)
	r.mgr().opts.Config.Agents.AttachLease = config.Duration(time.Minute)
	x := &sweeping{s: r.mgr().sweep, r: r, clk: r.mgr().opts.Clock.(*clock.Fake)}
	x.s.logger = slog.New(slog.NewTextHandler(&x.logs, nil))
	x.s.streaming = func(ident.AgentID) bool { return false }
	x.s.handBack = func(ctx context.Context, req *handBackReq) (HandBackOutcome, error) {
		x.back = append(x.back, string(req.id)+": "+req.why)
		return Resumed, req.release(ctx)
	}
	x.s.event = func(_ context.Context, typ string, _ ident.AgentID, _ ident.TicketID, _ any) {
		x.events = append(x.events, typ)
	}
	return x
}

// An attach whose lease has expired is handed back, its lease let go of; one
// whose CLI streams to this daemon is left, as its heartbeat is coming.
func TestTheLeaseSweepHandsBackAnExpiredAttach(t *testing.T) {
	t.Parallel()
	x := newSweeping(t)
	ctx := context.Background()
	require.NoError(t, x.r.mgr().handOver.take(ctx, x.r.id, "cli-1"))

	x.s.sweepLeases(ctx)
	assert.Empty(t, x.back, "not expired yet")

	x.clk.Advance(time.Minute)
	x.s.streaming = func(ident.AgentID) bool { return true }
	x.s.sweepLeases(ctx)
	assert.Empty(t, x.back, "its CLI is streaming")

	x.s.streaming = func(ident.AgentID) bool { return false }
	x.s.sweepLeases(ctx)
	assert.Equal(t, []string{"a1: its attach lease expired"}, x.back)
	a, err := x.r.mgr().opts.State.Agents.Get(ctx, x.r.id)
	require.NoError(t, err)
	assert.Nil(t, a.Lease, "released")
	assert.Empty(t, x.logs.String())
}

// A heartbeat that renews the lease between the sweep's look and its
// release wins: the release fails, and that is no failure to report.
func TestAHeartbeatThatBeatsTheSweepWins(t *testing.T) {
	t.Parallel()
	x := newSweeping(t)
	ctx := context.Background()
	require.NoError(t, x.r.mgr().handOver.take(ctx, x.r.id, "cli-1"))
	x.clk.Advance(time.Minute)
	x.s.handBack = func(ctx context.Context, req *handBackReq) (HandBackOutcome, error) {
		x.clk.Advance(time.Second)
		require.NoError(t, x.r.mgr().handOver.renew(ctx, x.r.id, "cli-1"))
		return "", req.release(ctx)
	}

	x.s.sweepLeases(ctx)

	a, err := x.r.mgr().opts.State.Agents.Get(ctx, x.r.id)
	require.NoError(t, err)
	assert.NotNil(t, a.Lease, "still the CLI's")
	assert.Empty(t, x.logs.String())
}

// An ask left open past ask_reminder_after is brought back to the user once;
// with reminders off, never.
func TestAnOpenAskIsRemindedOnce(t *testing.T) {
	t.Parallel()
	x := newSweeping(t)
	ctx := context.Background()
	_, err := x.r.mgr().opts.State.Messages.Ask(ctx, &state.NewAsk{From: x.r.id, Question: "which way?"})
	require.NoError(t, err)
	x.clk.Advance(time.Hour)

	x.s.remindAsks(ctx)
	assert.Empty(t, x.events, "reminders are off")

	x.r.mgr().opts.Config.Agents.AskReminderAfter = config.Duration(30 * time.Minute)
	x.s.remindAsks(ctx)
	x.s.remindAsks(ctx)

	assert.Equal(t, []string{EventAskReminded, EventUserTold}, x.events)
	inbox, err := x.r.mgr().opts.State.Messages.Pending(ctx, state.UserParty)
	require.NoError(t, err)
	require.Len(t, inbox, 2, "the ask, and one reminder of it")
	assert.Contains(t, inbox[1].Body, "Reminder: agent a1 (ticket 1) asked 1h0m0s ago")
}
