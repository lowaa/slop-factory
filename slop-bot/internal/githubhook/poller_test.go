package githubhook_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/githubhook"
)

// ticker collects Tick calls on a channel so the test synchronises on events
// rather than on time passing.
type ticker struct {
	ticks chan []string
	fn    func(ctx context.Context, repos []string) error
}

func newTicker() *ticker { return &ticker{ticks: make(chan []string, 16)} }

func (tk *ticker) Tick(_ context.Context, repos []string) error {
	if tk.fn != nil {
		if err := tk.fn(context.Background(), repos); err != nil {
			return err
		}
	}
	tk.ticks <- append([]string(nil), repos...)
	return nil
}

// next waits for one Tick and fails on timeout: a missed tick must fail the
// test rather than hang it.
func (tk *ticker) next(t *testing.T) []string {
	t.Helper()
	select {
	case repos := <-tk.ticks:
		return repos
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for a poll tick")
		return nil
	}
}

// none asserts no Tick arrives. It is only meaningful after the poller has
// stopped, when any Tick would be a leak, or alongside a synchronisation
// point that proves the loop went back to waiting.
func (tk *ticker) none(t *testing.T) {
	t.Helper()
	select {
	case repos := <-tk.ticks:
		t.Fatalf("unexpected poll tick: %v", repos)
	default:
	}
}

func TestPollerTicksImmediatelyThenOnInterval(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clk := clock.NewFake(start)
	tk := newTicker()
	p := githubhook.NewPoller(githubhook.PollerOptions{
		Interval: time.Minute,
		Clock:    clk,
		Repos:    []string{"owner/repo"},
		Tick:     tk.Tick,
	})
	ctx := t.Context()
	p.Start(ctx)

	// First tick happens at once, before any time moves, with the repos.
	assert.Equal(t, []string{"owner/repo"}, tk.next(t))

	// The loop only waits on the ticker once the first tick returned; wait
	// for that waiter rather than racing Advance against it.
	clk.BlockUntil(1)
	clk.Advance(time.Minute)
	assert.Equal(t, []string{"owner/repo"}, tk.next(t))

	clk.BlockUntil(1)
	clk.Advance(time.Minute)
	assert.Equal(t, []string{"owner/repo"}, tk.next(t))

	require.NoError(t, p.Stop(ctx))
}

func TestPollerStopsOnContextCancel(t *testing.T) {
	clk := clock.NewFake(time.Unix(0, 0))
	tk := newTicker()
	p := githubhook.NewPoller(githubhook.PollerOptions{
		Interval: time.Minute,
		Clock:    clk,
		Tick:     tk.Tick,
	})
	ctx, cancel := context.WithCancel(t.Context())
	p.Start(ctx)
	tk.next(t)

	clk.BlockUntil(1)
	cancel()
	// Stop waits for the loop goroutine: after it returns no tick can
	// arrive, because the loop that would issue one is gone.
	require.NoError(t, p.Stop(t.Context()))

	clk.Advance(10 * time.Minute)
	tk.none(t)
}

func TestPollerStopWaitsForInFlightTick(t *testing.T) {
	clk := clock.NewFake(time.Unix(0, 0))
	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	p := githubhook.NewPoller(githubhook.PollerOptions{
		Interval: time.Minute,
		Clock:    clk,
		Tick: func(ctx context.Context, _ []string) error {
			if calls.Add(1) == 1 {
				close(entered)
				<-release
			}
			return nil
		},
	})
	p.Start(t.Context())
	<-entered

	// Stop must not return while the tick is running: the loop still owns
	// the Tick call, and returning early would let a caller tear down state
	// under it. A cancelled context exposes the wait without timing: Stop
	// sees the tick still in flight and gives up with ctx.Err(), where an
	// immediately-returning Stop would return nil.
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, p.Stop(cancelled), context.Canceled)

	close(release)
	require.NoError(t, p.Stop(t.Context()))
	assert.Equal(t, int32(1), calls.Load(), "no tick should start after Stop was requested")
}

func TestPollerTickErrorKeepsPolling(t *testing.T) {
	clk := clock.NewFake(time.Unix(0, 0))
	tk := newTicker()
	var calls atomic.Int32
	p := githubhook.NewPoller(githubhook.PollerOptions{
		Interval: time.Minute,
		Clock:    clk,
		Tick: func(_ context.Context, repos []string) error {
			if calls.Add(1) == 1 {
				return errors.New("github unavailable")
			}
			return tk.Tick(context.Background(), repos)
		},
	})
	ctx := t.Context()
	p.Start(ctx)

	// First tick failed, so nothing arrives on tk.ticks; wait for the loop
	// to reach the ticker, then advance and expect the second tick.
	clk.BlockUntil(1)
	clk.Advance(time.Minute)
	tk.next(t)

	require.NoError(t, p.Stop(ctx))
}

func TestPollerStopWithoutStartAndTwice(t *testing.T) {
	clk := clock.NewFake(time.Unix(0, 0))
	tk := newTicker()
	p := githubhook.NewPoller(githubhook.PollerOptions{
		Interval: time.Minute,
		Clock:    clk,
		Tick:     tk.Tick,
	})
	require.NoError(t, p.Stop(t.Context()))
	require.NoError(t, p.Stop(t.Context()))

	// Stop before Start means Start does nothing: no immediate tick.
	p.Start(t.Context())
	clk.Advance(time.Minute)
	tk.none(t)
}

func TestPollerStopAfterStartAndTwice(t *testing.T) {
	clk := clock.NewFake(time.Unix(0, 0))
	tk := newTicker()
	p := githubhook.NewPoller(githubhook.PollerOptions{
		Interval: time.Minute,
		Clock:    clk,
		Tick:     tk.Tick,
	})
	p.Start(t.Context())
	tk.next(t)
	require.NoError(t, p.Stop(t.Context()))
	require.NoError(t, p.Stop(t.Context()))
}

func TestPollerStartIsIdempotent(t *testing.T) {
	clk := clock.NewFake(time.Unix(0, 0))
	tk := newTicker()
	p := githubhook.NewPoller(githubhook.PollerOptions{
		Interval: time.Minute,
		Clock:    clk,
		Tick:     tk.Tick,
	})
	ctx := t.Context()
	p.Start(ctx)
	p.Start(ctx)
	tk.next(t)

	clk.BlockUntil(1)
	clk.Advance(time.Minute)
	tk.next(t)
	// Two Start calls must not produce two loops: one tick per interval.
	clk.BlockUntil(1)
	clk.Advance(time.Minute)
	tk.next(t)
	require.NoError(t, p.Stop(ctx))
	tk.none(t)
}

func TestPollerReleasesTicker(t *testing.T) {
	clk := clock.NewFake(time.Unix(0, 0))
	p := githubhook.NewPoller(githubhook.PollerOptions{
		Interval: time.Minute,
		Clock:    clk,
		Tick:     func(context.Context, []string) error { return nil },
	})
	p.Start(t.Context())
	clk.BlockUntil(1)
	require.Equal(t, 1, clk.Waiters())
	require.NoError(t, p.Stop(t.Context()))
	assert.Equal(t, 0, clk.Waiters(), "the ticker must be stopped on exit")
}

func TestPollerStopHonoursCancelledContext(t *testing.T) {
	clk := clock.NewFake(time.Unix(0, 0))
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	p := githubhook.NewPoller(githubhook.PollerOptions{
		Interval: time.Minute,
		Clock:    clk,
		Tick: func(context.Context, []string) error {
			once.Do(func() { close(entered) })
			<-release
			return nil
		},
	})
	p.Start(t.Context())
	<-entered

	stopCtx, cancel := context.WithCancel(t.Context())
	cancel()
	err := p.Stop(stopCtx)
	require.ErrorIs(t, err, context.Canceled)

	// The loop still finishes once the tick does; a later Stop sees it done.
	close(release)
	require.NoError(t, p.Stop(t.Context()))
}

func TestNewPollerRejectsBadOptions(t *testing.T) {
	assert.Panics(t, func() {
		githubhook.NewPoller(githubhook.PollerOptions{Interval: 0, Tick: func(context.Context, []string) error { return nil }})
	})
	assert.Panics(t, func() {
		githubhook.NewPoller(githubhook.PollerOptions{Interval: time.Second})
	})
}
