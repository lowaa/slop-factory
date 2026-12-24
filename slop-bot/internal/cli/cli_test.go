package cli

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	sbharness "github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/harness/registry"
	"github.com/lowaa/slop-factory/slop-bot/internal/daemon"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubapi/githubtest"
	"github.com/lowaa/slop-factory/slop-bot/internal/logx"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/state/statetest"
)

type harness struct {
	// github stands in for GitHub where tickets are shared.
	github        *githubtest.GitHub
	deps          *Deps
	out, err      *bytes.Buffer
	home, runtime string
	// config is a slop-bot-config.yaml under home naming a fixed user.
	config string
	// built is the daemon startDaemon last ran.
	built atomic.Pointer[daemon.Daemon]
	// builders, clock, tuiGrace and tmuxSocket are the daemon's test
	// options, which startDaemon sets over what `slop-bot daemon` sets: the
	// fakes it runs, a fake clock, a short wait for a hung-up TUI, and a
	// tmux server of the test's own.
	builders   map[string]*registry.Driver
	clock      clock.Clock
	tuiGrace   time.Duration
	tmuxSocket string
	// stopTimeout shortens the daemon's shutdown bound; wantExit is the
	// exit code startDaemon's stop expects: 0, a clean shutdown, unless a
	// test makes it otherwise.
	stopTimeout time.Duration
	wantExit    int
	// startTimeout is the daemon's bound on one agent's start; 0 is the
	// default.
	startTimeout time.Duration
	// fakes are the harness names newE2EFrom runs its fake as; nil is
	// claude-code alone.
	fakes []string
}

// fixed is a builder of one harness made beforehand.
func fixed(a sbharness.AIHarness) *registry.Driver {
	return &registry.Driver{Build: func(*registry.Deps) sbharness.AIHarness { return a }}
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	home := t.TempDir()
	rt, err := os.MkdirTemp("", "sbcli")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(rt) })
	h := &harness{out: &bytes.Buffer{}, err: &bytes.Buffer{}, home: home, runtime: rt,
		config: filepath.Join(home, "slop-bot-config.yaml")}
	require.NoError(t, os.WriteFile(h.config, []byte("user: ada\nharnesses: {claude-code: {}, pi: {}}\n"), 0o600))
	vars := map[string]string{"XDG_RUNTIME_DIR": rt}
	h.deps = &Deps{
		Stdout: h.out, Stderr: h.err,
		Env: &paths.Env{
			Lookup: func(k string) (string, bool) { v, ok := vars[k]; return v, ok },
			Home:   home, UID: os.Getuid(), OS: "linux",
			// Never the real logind dir, where the user's own service's
			// daemon keeps its runtime files.
			RunUser: filepath.Join(rt, "u"),
		},
	}
	// Never a real harness in tests: tickets these tests assign get a fake
	// that answers on its own (no controller), unless a test sets its own.
	self, err := os.Executable()
	require.NoError(t, err)
	h.builders = map[string]*registry.Driver{"claude-code": fixed(&e2eHarness{
		Harness: &fake.Harness{Binary: self, Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}},
		h:       h,
	})}
	return h
}

func (h *harness) run(t *testing.T, args ...string) int {
	t.Helper()
	h.out.Reset()
	h.err.Reset()
	return Execute(context.Background(), h.deps, args)
}

func TestVersion(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	require.Equal(t, 0, h.run(t, "version"))
	assert.Equal(t, "dev\n", h.out.String())
}

func TestPathsShowsEveryLocationAndWhereItCameFrom(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	require.Equal(t, 0, h.run(t, "paths"))
	out := h.out.String()
	assert.Contains(t, out, filepath.Join(h.runtime, "slop-bot", "slop-bot.sock"))
	assert.Contains(t, out, filepath.Join(h.home, ".local", "state", "slop-bot", "state.db"))
	assert.Contains(t, out, "default ($XDG_CONFIG_HOME unset)")
	assert.Contains(t, out, "$XDG_RUNTIME_DIR")
	assert.Contains(t, out, "user briefing")
	assert.Contains(t, out, "(none)")
}

func TestABrokenConfigIsReportedNotDefaulted(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	cfg := filepath.Join(h.home, "bad.yaml")
	require.NoError(t, os.WriteFile(cfg, []byte("workspace_dri: x\n"), 0o600))
	assert.Equal(t, exitConfig, h.run(t, "--config", cfg, "daemon"))
	assert.Contains(t, h.err.String(), "workspace_dri")
}

// SLOP_BOT_LOG overrides log_level, so a bad one stops the daemon as a bad
// log_level would, rather than leaving it on a level nobody chose.
func TestTheDaemonReadsItsLogLevelFromTheEnvironment(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	lookup := h.deps.Env.Lookup
	h.deps.Env.Lookup = func(k string) (string, bool) {
		if k == logx.LevelEnv {
			return "loud", true
		}
		return lookup(k)
	}
	// Cancelled, so a daemon that wrongly starts ends at once rather than
	// running for the rest of the test.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.NotEqual(t, 0, Execute(ctx, h.deps, []string{"--config", h.config, "daemon"}))
	assert.Contains(t, h.err.String(), `SLOP_BOT_LOG: "loud" isn't debug, info, warn or error`)
}

func TestAnExplicitMissingConfigIsAnError(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	assert.Equal(t, exitConfig, h.run(t, "--config", filepath.Join(h.home, "nope.yaml"), "daemon"))
	assert.Contains(t, h.err.String(), "nope.yaml")
}

func TestHealthWithoutADaemonNamesTheSocket(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	assert.Equal(t, exitUnavailable, h.run(t, "health"))
	assert.Contains(t, h.err.String(), "can't reach the slop-bot daemon at "+filepath.Join(h.runtime, "slop-bot", "slop-bot.sock"))
}

// startDaemon runs `slop-bot daemon` in-process with h's environment, and
// returns once it serves. The returned stop waits for it to exit cleanly.
func startDaemon(t *testing.T, h *harness) (stop func()) {
	t.Helper()
	p, err := paths.Resolve(h.deps.Env)
	require.NoError(t, err)
	statetest.Seed(t, p)
	ready := make(chan *daemon.Daemon, 1)
	daemonDeps := *h.deps
	daemonDeps.newDaemon = func(o *daemon.Options) (*daemon.Daemon, error) {
		o.Harnesses, o.TUIGrace, o.TmuxSocket, o.StopTimeout = h.builders, h.tuiGrace, h.tmuxSocket, h.stopTimeout
		o.StartTimeout = h.startTimeout
		if h.deps.Commands == nil {
			o.Doctor = nil // nothing to check a machine with
		}
		if h.clock != nil {
			o.Clock = h.clock
		}
		if h.github != nil {
			o.GitHub = h.github
		}
		d, err := daemon.New(o)
		if err == nil {
			h.built.Store(d)
			ready <- d
		}
		return d, err
	}
	daemonDeps.Stdout, daemonDeps.Stderr = &bytes.Buffer{}, &bytes.Buffer{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- Execute(ctx, &daemonDeps, []string{"--config", h.config, "daemon"}) }()
	// A daemon that fails before it is built (a config it refuses) never
	// reports one.
	var d *daemon.Daemon
	select {
	case d = <-ready:
	case code := <-done:
		require.FailNowf(t, "daemon exited", "code %d: %s", code, daemonDeps.Stderr)
	}
	select {
	case <-d.Ready():
	case code := <-done:
		require.FailNowf(t, "daemon exited", "code %d: %s", code, daemonDeps.Stderr)
	}
	var once sync.Once
	want := h.wantExit
	stop = func() {
		once.Do(func() {
			cancel()
			assert.Equal(t, want, <-done, "daemon: %s", daemonDeps.Stderr)
		})
	}
	t.Cleanup(stop)
	return stop
}

func TestHealthAgainstARunningDaemon(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	startDaemon(t, h)
	require.Equal(t, 0, h.run(t, "health"), h.err.String())
	assert.True(t, strings.HasPrefix(h.out.String(), "daemon dev running"), h.out.String())
}

func TestUnknownCommandFails(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	assert.Equal(t, exitUsage, h.run(t, "frobnicate"))
	assert.Contains(t, h.err.String(), "unknown command")
}
