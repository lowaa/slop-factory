package cli

import (
	"context"
	"errors"
	"net/url"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/spf13/cobra"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/statusview"
)

func (a *app) tuiCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "tui",
		Short: "Show every agent in a live, read-only table",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := a.client()
			if err != nil {
				return err
			}
			p := tea.NewProgram(statusview.New(&statusview.Options{Clock: a.clock()}),
				tea.WithInput(cmd.InOrStdin()), tea.WithOutput(cmd.OutOrStdout()))
			ctx, cancel := context.WithCancel(cmd.Context())
			defer cancel()
			feedErr := make(chan error, 1)
			go func() {
				err := (&statusFeed{client: c, clock: a.clock()}).Run(ctx, p.Send)
				if err != nil {
					p.Quit()
				}
				feedErr <- err
			}()
			_, runErr := p.Run()
			cancel()
			if err := <-feedErr; runErr == nil {
				return err
			}
			return runErr
		},
	}
}

// snapshotWindow is how long a burst of events is gathered into one
// snapshot. Each snapshot is a daemon round trip with a query per table, so
// a burst of state changes (an agent starting, its ticket moving) should
// cost one; a quarter second still reads as live.
const snapshotWindow = 250 * time.Millisecond

// statusFeed turns the daemon's event log into status snapshots. It never
// polls: an event that can change what GetStatus shows arms a
// snapshot, taken once snapshotWindow has passed, which the TUI then shows.
// The time-in-state column only moves on those snapshots, so it can read
// stale until the next event.
type statusFeed struct {
	client *control.Client
	// clock and window default to the real clock and snapshotWindow; tests
	// inject their own.
	clock  clock.Clock
	window time.Duration
	// fetch defaults to reading GetStatus; tests replace it.
	fetch func(ctx context.Context) (*api.Status, error)

	mu      sync.Mutex
	pending bool
	wg      sync.WaitGroup
}

// Run sends a snapshot now and another per burst of events until ctx ends.
// It opens the stream before the first snapshot, so no change falls between
// them. Through a daemon restart it carries on, with a snapshot once it is
// back. A snapshot still waiting out its window is dropped when Run returns.
func (f *statusFeed) Run(ctx context.Context, send func(tea.Msg)) error {
	defer f.wg.Wait()
	err := control.Follow(ctx, &control.FollowOptions[api.Event]{
		Open: func(ctx context.Context) (*control.StreamReader[api.Event], error) {
			return control.OpenStream(ctx, f.client, api.EventsRoute, nil, control.Query(url.Values{"follow": {""}, "after": {"now"}}))
		},
		Opened:     func(ctx context.Context, _ bool) error { return control.AsLost(f.snapshot(ctx, send)) },
		Each:       func(e *api.Event, _ []byte) error { f.event(ctx, e, send); return nil },
		RetryEvery: retryEvery, RetryMax: retryMax, Clock: f.clock,
	})
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.New("the daemon closed the event stream")
}

// changesStatus reports whether an event can change what GetStatus shows.
// An agent's conversation can't, and a chatty one would make the TUI hammer
// the daemon, except harness.limit, which updates the plan limits in the
// header, and harness.reconnecting, which shows the agent waiting.
func changesStatus(t api.EventType) bool {
	return !t.IsHarness() || t == api.EventLimit || t == api.EventReconnecting
}

// event arms a snapshot for the end of the window; events inside the window
// share it.
func (f *statusFeed) event(ctx context.Context, e *api.Event, send func(tea.Msg)) {
	if !changesStatus(e.Type) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pending {
		return
	}
	f.pending = true
	// Armed here, not in the goroutine, so the window starts at the event.
	fire := clock.Or(f.clock).After(f.windowOrDefault())
	f.wg.Add(1)
	go func() {
		defer f.wg.Done()
		select {
		case <-fire:
		case <-ctx.Done():
			return
		}
		// Cleared before the read, so an event during it arms another
		// snapshot rather than being lost.
		f.mu.Lock()
		f.pending = false
		f.mu.Unlock()
		// A failed read leaves the table as it was until the next event; a
		// daemon that is really gone ends the stream, and Opened refreshes.
		_ = f.snapshot(ctx, send)
	}()
}

func (f *statusFeed) windowOrDefault() time.Duration {
	if f.window > 0 {
		return f.window
	}
	return snapshotWindow
}

func (f *statusFeed) snapshot(ctx context.Context, send func(tea.Msg)) error {
	fetch := f.fetch
	if fetch == nil {
		fetch = func(ctx context.Context) (*api.Status, error) {
			return control.Call(ctx, f.client, api.StatusRoute, nil)
		}
	}
	st, err := fetch(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	send(statusview.SnapshotMsg{Status: st})
	return nil
}
