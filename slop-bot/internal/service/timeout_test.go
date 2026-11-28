package service_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/platform"
	"github.com/lowaa/slop-factory/slop-bot/internal/service"
	"github.com/lowaa/slop-factory/slop-bot/internal/testexec"
)

// shimRunner runs the real Exec with every command redirected to a script,
// so a hung systemctl can be had without touching the real one.
type shimRunner struct {
	execx.Runner
	script string
}

func (r *shimRunner) Run(ctx context.Context, c *execx.Command) (*execx.Result, error) {
	shimmed := *c
	shimmed.Path = r.script
	return r.Runner.Run(ctx, &shimmed)
}

// A service manager that hangs must not hang the CLI: through the real
// runner, a systemctl that outlives the timeout is ended and the call fails
// with the deadline.
func TestServiceCommandsAreBoundedByTheRunnersTimeout(t *testing.T) {
	t.Parallel()
	script := filepath.Join(t.TempDir(), "systemctl")
	testexec.WriteScript(t, script, "#!/bin/sh\nexec sleep 3600\n")
	f := newFixture(t, &fixtureOpts{goos: platform.Linux})
	opts := *f.opts
	opts.Runner = &shimRunner{Runner: execx.Exec{Timeout: 10 * time.Millisecond}, script: script}
	m, err := service.New(&opts)
	require.NoError(t, err)

	err = m.Preflight(context.Background())

	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorIs(t, err, service.ErrNoServiceManager)
}
