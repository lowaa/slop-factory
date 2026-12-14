package fake

import (
	"context"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

// Only the rpc mode runs in process: a hand-over's TUI needs a terminal.
func TestTheInProcessFakeRefusesTheTUIMode(t *testing.T) {
	t.Parallel()
	_, err := launchInProcess(context.Background(), &harness.LaunchSpec{Args: []string{"--tui"}})
	require.ErrorContains(t, err, "only the rpc mode")
}

// A kill ends an in-process run as it would the process: Done closes, and
// the code is the signal's.
func TestAKilledInProcessFakeExitsAsASignalledProcess(t *testing.T) {
	t.Parallel()
	p, err := launchInProcess(context.Background(), &harness.LaunchSpec{Dir: t.TempDir()})
	require.NoError(t, err)
	p.Kill()
	<-p.Done()
	assert.Equal(t, 128+int(syscall.SIGKILL), p.ExitCode())
	assert.Empty(t, p.Stderr())
	require.NoError(t, p.Signal(syscall.SIGTERM), "a signal after the exit is nothing")
	assert.Equal(t, 128+int(syscall.SIGKILL), p.ExitCode(), "the first signal is the one that ended it")
}
