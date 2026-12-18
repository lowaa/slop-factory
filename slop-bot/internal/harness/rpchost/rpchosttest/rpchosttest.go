// Package rpchosttest runs rpchost's wrapper in tests: the test binary,
// re-run, is the wrapper, on a tmux server of the test's own.
package rpchosttest

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpchost"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/sessionhost"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/sessionhost/tmuxtest"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// ReexecEnv makes the test binary the wrapper: re-run with it set to "1",
// with the session's directory as its one argument.
const ReexecEnv = "SLOP_BOT_RPCHOST_REEXEC"

// segmentEnv is the wrapper's segment size, for a test of the rotation.
const segmentEnv = "SLOP_BOT_RPCHOST_SEGMENT"

// ExecIfWrapper runs this test binary as the wrapper, and exits, when it
// was re-run as one. A TestMain calls it first.
func ExecIfWrapper() {
	if os.Getenv(ReexecEnv) != "1" || len(os.Args) != 2 {
		return
	}
	size, _ := strconv.ParseInt(os.Getenv(segmentEnv), 10, 64)
	os.Exit(rpchost.Wrap(os.Args[1], os.Stderr, &rpchost.WrapOptions{SegmentSize: size}))
}

// Options are a test host's; zero values are the defaults.
type Options struct {
	// Sessions is the tmux host; nil is a fresh server of the test's own.
	Sessions *sessionhost.Tmux
	// SegmentSize is the wrapper's; zero is its default.
	SegmentSize int64
	// Dir holds the agents' session directories; "" is a temp dir.
	Dir string
	// Command replaces the wrapper, for a test of one that misbehaves.
	Command []string
	// KillWait is the host's; zero is its default.
	KillWait time.Duration
}

// Host is an rpchost.Host whose wrapper is this test binary.
func Host(t *testing.T, opts *Options) (*rpchost.Host, *sessionhost.Tmux) {
	t.Helper()
	tmux := opts.Sessions
	if tmux == nil {
		tmux = tmuxtest.Host(t, &sessionhost.TmuxOptions{ExitRecheck: 200 * time.Millisecond})
	}
	dir := opts.Dir
	if dir == "" {
		dir = t.TempDir()
	}
	self, err := os.Executable()
	require.NoError(t, err)
	env := []string{ReexecEnv + "=1", "GORACE=atexit_sleep_ms=0"}
	if opts.SegmentSize > 0 {
		env = append(env, segmentEnv+"="+strconv.FormatInt(opts.SegmentSize, 10))
	}
	command := []string{self}
	if opts.Command != nil {
		command = opts.Command
	}
	h, err := rpchost.NewHost(&rpchost.Options{
		Sessions: tmux, Command: command, Env: env, KillWait: opts.KillWait,
		Dir: func(agent ident.AgentID) string { return filepath.Join(dir, string(agent)) },
	})
	require.NoError(t, err)
	return h, tmux
}
