package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/version"
)

// call makes one API call as this CLI, on cmd's context.
func call[In, Out any](a *app, cmd *cobra.Command, route api.Route[In, Out], in *In, opts ...control.CallOption) (*Out, error) {
	c, err := a.client()
	if err != nil {
		return nil, err
	}
	return control.Call(cmd.Context(), c, route, in, opts...)
}

// follow reads a stream through daemon restarts, saying on stderr when it
// loses the daemon and when it is back. Interrupted, it ends cleanly.
func follow[T any](a *app, cmd *cobra.Command, o *control.FollowOptions[T]) error {
	o.RetryEvery, o.RetryMax, o.Clock = retryEvery, retryMax, a.clock()
	o.Lost = func(error) {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "slop-bot: lost the daemon; reconnecting...")
	}
	opened := o.Opened
	o.Opened = func(ctx context.Context, resumed bool) error {
		if resumed {
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "slop-bot: reconnected.")
		}
		if opened != nil {
			return opened(ctx, resumed)
		}
		return nil
	}
	err := control.Follow(cmd.Context(), o)
	if cmd.Context().Err() != nil {
		return nil
	}
	return err
}

// skewNote warns when the daemon at the other end is another build than
// this CLI: after an upgrade, until the daemon restarts. "" when they match
// or no daemon answers. A daemon too old to answer even health is the skew too.
func (a *app) skewNote(ctx context.Context) string {
	c, err := a.client()
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	h, err := control.Call(ctx, c, api.HealthRoute, nil)
	if errors.Is(err, control.ErrVersionSkew) {
		return err.Error()
	}
	if err != nil {
		return ""
	}
	return skewOf(h)
}

// skewOf is the warning for a daemon, as health describes it, that isn't
// this CLI's version, or "". Another API version is the one that matters:
// every call but health is refused until they agree.
func skewOf(h *api.Health) string {
	switch {
	case h.APIVersion != api.Version:
		return control.APISkewError(&control.APISides{CLI: api.Version, Daemon: h.APIVersion,
			CLIBuild: version.String(), DaemonBuild: h.Version}).Error()
	case h.Version != version.String():
		return fmt.Sprintf("the daemon runs slop-bot %s and this CLI is %s: "+control.RestartHint, h.Version, version.String())
	}
	return ""
}
