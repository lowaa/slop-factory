package cli

import (
	"context"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/statusview"
)

func TestTheTUIFeedSendsASnapshotPerDaemonEvent(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	// The feed's windows run on a fake clock the test fires once an event has
	// armed one, so a loaded machine can only delay the test, not change what
	// it sees; and each wait gets its own deadline, as the e2e steps do.
	clk := clock.NewFake(time.Unix(0, 0))
	runCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	snaps := make(chan *api.Status, 256)
	feed := &statusFeed{client: control.NewClient(e.h.runtime+"/slop-bot/slop-bot.sock", ""), clock: clk}
	done := make(chan error, 1)
	go func() {
		done <- feed.Run(runCtx, func(m tea.Msg) { snaps <- m.(statusview.SnapshotMsg).Status })
	}()
	// The first snapshot is the state before any agent exists.
	ctx := e.ctx()
	select {
	case first := <-snaps:
		require.Empty(t, first.Agents)
	case <-ctx.Done():
		require.FailNow(t, "no first snapshot", ctx.Err().Error())
	}

	e.h.ticket(t, "ticket", "create", "--title", "Add export", "--assign")
	s, err := e.ctl.Next(e.ctx())
	require.NoError(t, err)
	_, err = s.Expect(e.ctx(), fake.RepUser)
	require.NoError(t, err)
	e.do(s, fake.CmdTurnStart)
	e.agent(s, "ask", "CSV or XLSX?")
	e.do(s, fake.CmdTurnEnd)

	var got *api.AgentStatus
	var pools []api.PoolUsage
	ctx = e.ctx()
	for got == nil {
		// Every event the daemon sends arms a snapshot, so one is always on
		// its way until the agent's waiting state has been shown.
		blockUntilArmed(ctx, t, clk)
		clk.Advance(snapshotWindow)
		select {
		case st := <-snaps:
			for i := range st.Agents {
				if st.Agents[i].State == "waiting_user" {
					got, pools = &st.Agents[i], st.Pools
				}
			}
		case <-ctx.Done():
			require.FailNow(t, "no snapshot showed the agent waiting", ctx.Err().Error())
		}
	}
	assert.Equal(t, "Add export", got.Title)
	assert.NotEmpty(t, got.TicketStatus)
	assert.NotEmpty(t, got.Pool)
	assert.Equal(t, []api.PoolUsage{{Pool: "normal", Max: 4}, {Pool: "urgent", Max: 1}}, pools, "waiting agents hold no slot")

	cancel()
	require.NoError(t, <-done)
}

// blockUntilArmed waits for a timer to be waiting on clk.
func blockUntilArmed(ctx context.Context, t *testing.T, clk *clock.Fake) {
	t.Helper()
	armed := make(chan struct{})
	go func() { clk.BlockUntil(1); close(armed) }()
	select {
	case <-armed:
	case <-ctx.Done():
		require.FailNow(t, "no snapshot was armed", ctx.Err().Error())
	}
}
