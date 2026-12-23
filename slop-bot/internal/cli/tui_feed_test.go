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
	"github.com/lowaa/slop-factory/slop-bot/internal/statusview"
)

// feedUnderTest is a statusFeed on a fake clock whose snapshots are counted
// by what send receives.
type feedUnderTest struct {
	feed  *statusFeed
	clk   *clock.Fake
	snaps chan *api.Status
	ctx   context.Context
}

func newFeedUnderTest(t *testing.T) *feedUnderTest {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	f := &feedUnderTest{clk: clock.NewFake(time.Unix(0, 0)), snaps: make(chan *api.Status, 64), ctx: ctx}
	f.feed = &statusFeed{
		clock:  f.clk,
		window: time.Second,
		fetch:  func(context.Context) (*api.Status, error) { return &api.Status{}, nil },
	}
	t.Cleanup(func() {
		cancel()
		f.feed.wg.Wait()
	})
	return f
}

func (f *feedUnderTest) send(m tea.Msg) { f.snaps <- m.(statusview.SnapshotMsg).Status }

func (f *feedUnderTest) event(typ api.EventType) {
	f.feed.event(f.ctx, &api.Event{Type: typ}, f.send)
}

func TestTheTUIFeedIgnoresAnAgentsConversation(t *testing.T) {
	t.Parallel()
	f := newFeedUnderTest(t)
	for _, typ := range []api.EventType{api.EventText, api.EventToolStarted, api.EventToolEnded, api.EventUsage, api.EventWarning} {
		f.event(typ)
	}
	assert.Zero(t, f.clk.Waiters(), "no snapshot was armed")
	f.clk.Advance(time.Hour)
	f.feed.wg.Wait()
	assert.Empty(t, f.snaps)
}

func TestTheTUIFeedTakesOneSnapshotPerBurstOfEvents(t *testing.T) {
	t.Parallel()
	f := newFeedUnderTest(t)
	for range 5 {
		f.event(api.EventState)
	}
	f.event(api.EventText)
	f.clk.BlockUntil(1)
	assert.Empty(t, f.snaps, "nothing is sent before the window ends")
	f.clk.Advance(time.Second)
	<-f.snaps
	f.feed.wg.Wait()
	assert.Empty(t, f.snaps, "the burst shares one snapshot")

	// The next event arms a fresh window.
	f.event(api.EventState)
	f.clk.BlockUntil(1)
	f.clk.Advance(time.Second)
	<-f.snaps
}

func TestTheTUIFeedKeepsTheHarnessEventsStatusShowsAsTriggers(t *testing.T) {
	t.Parallel()
	for _, e := range []api.EventType{api.EventLimit, api.EventReconnecting} {
		f := newFeedUnderTest(t)
		f.event(e)
		f.clk.BlockUntil(1)
		f.clk.Advance(time.Second)
		<-f.snaps
	}
}

func TestTheTUIFeedDropsAPendingSnapshotWhenItsContextEnds(t *testing.T) {
	t.Parallel()
	f := newFeedUnderTest(t)
	ctx, cancel := context.WithCancel(f.ctx)
	f.feed.event(ctx, &api.Event{Type: api.EventState}, f.send)
	f.clk.BlockUntil(1)
	cancel()
	f.feed.wg.Wait()
	f.clk.Advance(time.Hour)
	assert.Empty(t, f.snaps)
}

func TestTheTUIFeedsOpenedSnapshotIsImmediate(t *testing.T) {
	t.Parallel()
	f := newFeedUnderTest(t)
	require.NoError(t, f.feed.snapshot(f.ctx, f.send))
	assert.Len(t, f.snaps, 1, "no window to wait out")
	assert.Zero(t, f.clk.Waiters())
}
