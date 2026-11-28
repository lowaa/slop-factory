package cli

import (
	"context"
	"errors"
	"net/url"

	tea "charm.land/bubbletea/v2"
	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/go-clock"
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
			p := tea.NewProgram(statusview.New(&statusview.Options{Clock: clock.Real{}}),
				tea.WithInput(cmd.InOrStdin()), tea.WithOutput(cmd.OutOrStdout()))
			ctx, cancel := context.WithCancel(cmd.Context())
			defer cancel()
			feedErr := make(chan error, 1)
			go func() {
				err := (&statusFeed{client: c}).Run(ctx, p.Send)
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

// statusFeed turns the daemon's event log into status snapshots. It never
// polls: each event re-reads GET /v1/status, which the TUI then shows. The
// time-in-state column only moves on those snapshots, so it can read stale
// until the next event.
type statusFeed struct {
	client *control.Client
}

// Run sends a snapshot now and another per event until ctx ends. It opens
// the stream before the first snapshot, so no change falls between them.
// Through a daemon restart it carries on, with a snapshot once it is back.
func (f *statusFeed) Run(ctx context.Context, send func(tea.Msg)) error {
	first := true
	err := control.Follow(ctx, &control.FollowOptions[api.Event]{
		Open: func(ctx context.Context) (*control.StreamReader[api.Event], error) {
			s, err := control.OpenStream(ctx, f.client, api.EventsRoute, nil, control.Query(url.Values{"follow": {""}, "after": {"now"}}))
			if err != nil || !first {
				return s, err
			}
			first = false
			if err := f.snapshot(ctx, send); err != nil {
				_ = s.Close()
				return nil, err
			}
			return s, nil
		},
		Each:        func(*api.Event, []byte) error { return control.AsLost(f.snapshot(ctx, send)) },
		Reconnected: func(ctx context.Context) error { return control.AsLost(f.snapshot(ctx, send)) },
		RetryEvery:  retryEvery, RetryMax: retryMax,
	})
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.New("the daemon closed the event stream")
}

func (f *statusFeed) snapshot(ctx context.Context, send func(tea.Msg)) error {
	st, err := control.Call(ctx, f.client, api.StatusRoute, nil)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	send(statusview.SnapshotMsg{Status: st})
	return nil
}
