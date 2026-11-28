package service

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
)

// CommandTimeout bounds each systemctl, loginctl or launchctl call, for a
// service manager that hangs (a stuck user bus, a launchd waiting on a
// prompt), which would otherwise hang `install`, `health` and every command
// that asks it. Most calls answer in well under a second, but a stop or
// restart waits for the daemon to stop, which may rightly take
// StopTimeout, so the bound is past that.
const CommandTimeout = StopTimeout + 30*time.Second

// commander logs each command and turns a failed exit into an error, for
// the calls where failure is failure. A non-zero exit is a Result, not an
// error: `systemctl is-active` reports state through its exit code.
type commander struct {
	runner execx.Runner
	logger *slog.Logger
}

func (c *commander) run(ctx context.Context, name string, args ...string) (*execx.Result, error) {
	c.logger.Debug("service command", "command", name, "args", args)
	return c.runner.Run(ctx, &execx.Command{Path: name, Args: args})
}

func (c *commander) must(ctx context.Context, name string, args ...string) (*execx.Result, error) {
	res, err := c.run(ctx, name, args...)
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("service: %s %s exited %d: %s", name, strings.Join(args, " "),
			res.ExitCode, strings.TrimSpace(res.Stderr))
	}
	return res, nil
}
