package clirun_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-review/internal/claudecli"
	"github.com/lowaa/slop-factory/slop-review/internal/clirun"
	"github.com/lowaa/slop-factory/slop-review/internal/codexcli"
)

// vendor is one real CLI package and how to fake its executable.
type vendor struct {
	name string
	// new builds its runner the way providers does.
	new func(command string, timeout time.Duration, logs slog.Handler) runner
	// loggedIn, loggedOut, answer and limit are shell: what the executable
	// does when asked for its login, on a review it completes with
	// {"ok":true}, and on its plan's limit.
	loggedIn, loggedOut, answer, limit string
	hint                               string
}

type runner interface {
	CheckLogin(ctx context.Context) error
	Exec(ctx context.Context, req *clirun.Request) (*clirun.Result, error)
}

var vendors = []vendor{
	{
		name: "codex",
		new: func(command string, timeout time.Duration, logs slog.Handler) runner {
			return codexcli.New(&codexcli.Options{Command: command, Timeout: timeout}, logs)
		},
		loggedIn:  `echo "Logged in using ChatGPT" >&2; exit 0`,
		loggedOut: `echo "status says no" >&2; exit 1`,
		answer:    `while [ "$1" != "-o" ]; do shift; done; printf '{"ok":true}' > "$2"; exit 0`,
		limit:     `echo "ERROR: You've hit your usage limit." >&2; exit 1`,
		hint:      "codex login",
	},
	{
		name: "claude",
		new: func(command string, timeout time.Duration, logs slog.Handler) runner {
			return claudecli.New(&claudecli.Options{Command: command, Timeout: timeout}, logs)
		},
		loggedIn:  `printf '{"loggedIn":true}'; exit 0`,
		loggedOut: `printf '{"loggedIn":false,"why":"status says no"}'; exit 0`,
		answer:    `printf '{"subtype":"success","structured_output":{"ok":true}}'; exit 0`,
		limit:     `printf '{"is_error":true,"subtype":"success","result":"You have hit your usage limit"}'; exit 1`,
		hint:      "claude auth login",
	},
}

func forEachVendor(t *testing.T, test func(t *testing.T, v *vendor)) {
	t.Helper()
	for i := range vendors {
		t.Run(vendors[i].name, func(t *testing.T) { test(t, &vendors[i]) })
	}
}

// fakeCLI is an executable that behaves as mode says; tmp is where its
// runs' scratch directories go.
type fakeCLI struct {
	command, dir, tmp string
}

func (v *vendor) fake(t *testing.T, mode string) *fakeCLI {
	t.Helper()
	f := &fakeCLI{command: filepath.Join(t.TempDir(), v.name), dir: t.TempDir(), tmp: t.TempDir()}
	script := `#!/bin/sh
case "$1 $2" in
  "login status"|"auth status")
    [ "$FAKE_CLI_MODE" = blocklogin ] && { : > "$FAKE_CLI_DIR/started"; exec sleep 1000; }
    [ "$FAKE_CLI_MODE" = loggedout ] && { ` + v.loggedOut + `; }
    ` + v.loggedIn + ` ;;
esac
cat > "$FAKE_CLI_DIR/stdin"
case "$FAKE_CLI_MODE" in
  fail) echo "boom: something broke" >&2; exit 3 ;;
  silent) exit 0 ;;
  limit) ` + v.limit + ` ;;
  block) exec sleep 1000 ;;
  child) sleep 1000 & echo $! > "$FAKE_CLI_DIR/child"; wait ;;
esac
` + v.answer + "\n"
	require.NoError(t, os.WriteFile(f.command, []byte(script), 0o755))
	t.Setenv("TMPDIR", f.tmp)
	t.Setenv("FAKE_CLI_DIR", f.dir)
	t.Setenv("FAKE_CLI_MODE", mode)
	return f
}

func (f *fakeCLI) scratchDirs(t *testing.T) []string {
	t.Helper()
	dirs, err := filepath.Glob(filepath.Join(f.tmp, "slop-review-*"))
	require.NoError(t, err)
	return dirs
}

func request(repo string) *clirun.Request {
	return &clirun.Request{RepoRoot: repo, Prompt: "review this", Schema: []byte(`{}`)}
}

// returnsWithin fails when what feeds done outlasts limit. The child test needs it
// well under the runner's wait for a killed run's output.
func returnsWithin(t *testing.T, limit time.Duration, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(limit):
		t.Fatal("the CLI was not stopped")
		return nil
	}
}

func TestExec_ReturnsTheAnswerAndCleansUp(t *testing.T) {
	forEachVendor(t, func(t *testing.T, v *vendor) {
		f := v.fake(t, "ok")

		res, err := v.new(f.command, 0, slog.DiscardHandler).Exec(context.Background(), request(t.TempDir()))
		require.NoError(t, err)

		assert.JSONEq(t, `{"ok":true}`, string(res.JSON))
		prompt, err := os.ReadFile(filepath.Join(f.dir, "stdin"))
		require.NoError(t, err)
		assert.Equal(t, "review this", string(prompt))
		assert.Empty(t, f.scratchDirs(t))
	})
}

func TestExec_AFailedRunSaysWhyAndKeepsItsOutput(t *testing.T) {
	forEachVendor(t, func(t *testing.T, v *vendor) {
		f := v.fake(t, "fail")
		var logs bytes.Buffer

		_, err := v.new(f.command, 0, slog.NewTextHandler(&logs, nil)).Exec(context.Background(), request(t.TempDir()))
		require.ErrorContains(t, err, "boom: something broke")
		assert.ErrorContains(t, err, v.name)
		assert.NotErrorIs(t, err, clirun.ErrUsageLimit)

		dirs := f.scratchDirs(t)
		require.Len(t, dirs, 1)
		assert.Contains(t, logs.String(), dirs[0], "the log says where the files are")
		var kept strings.Builder
		for _, stream := range []string{"stdout", "stderr"} {
			b, err := os.ReadFile(filepath.Join(dirs[0], v.name+"."+stream))
			require.NoError(t, err)
			kept.Write(b)
		}
		assert.Contains(t, kept.String(), "boom: something broke")
	})
}

func TestExec_ARunWithoutAnAnswerIsAnError(t *testing.T) {
	forEachVendor(t, func(t *testing.T, v *vendor) {
		f := v.fake(t, "silent")
		_, err := v.new(f.command, 0, slog.DiscardHandler).Exec(context.Background(), request(t.TempDir()))
		require.Error(t, err)
		assert.Len(t, f.scratchDirs(t), 1)
	})
}

func TestExec_AUsageLimitIsToldApart(t *testing.T) {
	forEachVendor(t, func(t *testing.T, v *vendor) {
		f := v.fake(t, "limit")
		_, err := v.new(f.command, 0, slog.DiscardHandler).Exec(context.Background(), request(t.TempDir()))
		assert.ErrorIs(t, err, clirun.ErrUsageLimit)
	})
}

// A tool command the CLI started must die with it. The fake's own child
// holds stdout open, so killing only the fake would leave that child
// running and Exec waiting for its output to close.
func TestExec_CancellationKillsTheCLIsChildren(t *testing.T) {
	forEachVendor(t, func(t *testing.T, v *vendor) {
		f := v.fake(t, "child")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		r, repo := v.new(f.command, 0, slog.DiscardHandler), t.TempDir()
		done := make(chan error, 1)
		go func() {
			_, err := r.Exec(ctx, request(repo))
			done <- err
		}()
		var child int
		require.Eventually(t, func() bool {
			b, err := os.ReadFile(filepath.Join(f.dir, "child"))
			if err != nil {
				return false
			}
			child, err = strconv.Atoi(strings.TrimSpace(string(b)))
			return err == nil
		}, 5*time.Second, 10*time.Millisecond, "the fake never started its child")
		t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })

		cancel()
		require.Error(t, returnsWithin(t, 2*time.Second, done))
		assert.Eventually(t, func() bool {
			return errors.Is(syscall.Kill(child, 0), syscall.ESRCH)
		}, 2*time.Second, 10*time.Millisecond, "the child outlived the cancelled run")
	})
}

func TestExec_TimeoutBoundsTheRun(t *testing.T) {
	forEachVendor(t, func(t *testing.T, v *vendor) {
		f := v.fake(t, "block")
		r, repo := v.new(f.command, 200*time.Millisecond, slog.DiscardHandler), t.TempDir()
		done := make(chan error, 1)
		go func() {
			_, err := r.Exec(context.Background(), request(repo))
			done <- err
		}()
		require.Error(t, returnsWithin(t, 10*time.Second, done))
	})
}

func TestCheckLogin(t *testing.T) {
	forEachVendor(t, func(t *testing.T, v *vendor) {
		f := v.fake(t, "ok")
		r := v.new(f.command, 0, slog.DiscardHandler)
		require.NoError(t, r.CheckLogin(context.Background()))

		t.Setenv("FAKE_CLI_MODE", "loggedout")
		err := r.CheckLogin(context.Background())
		require.ErrorIs(t, err, clirun.ErrNotLoggedIn)
		assert.ErrorContains(t, err, v.name+" is not logged in")
		assert.ErrorContains(t, err, "status says no", "what the CLI itself said is kept")
		assert.ErrorContains(t, err, v.hint)
	})
}

// A CLI that never answered says nothing about its login, so the message
// must not send anyone off to log in.
func TestCheckLogin_ACLIThatCannotAnswerIsUnavailable(t *testing.T) {
	forEachVendor(t, func(t *testing.T, v *vendor) {
		f := v.fake(t, "ok")
		missing := v.new(filepath.Join(t.TempDir(), "missing"), 0, slog.DiscardHandler)
		err := missing.CheckLogin(context.Background())
		assert.ErrorIs(t, err, clirun.ErrUnavailable)
		assert.NotErrorIs(t, err, clirun.ErrNotLoggedIn)
		_, err = missing.Exec(context.Background(), request(t.TempDir()))
		assert.ErrorIs(t, err, clirun.ErrUnavailable)
		assert.Empty(t, f.scratchDirs(t))
	})
}

func TestCheckLogin_AnInterruptedCheckIsNotALogout(t *testing.T) {
	forEachVendor(t, func(t *testing.T, v *vendor) {
		f := v.fake(t, "blocklogin")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		r := v.new(f.command, 0, slog.DiscardHandler)
		done := make(chan error, 1)
		go func() { done <- r.CheckLogin(ctx) }()
		require.Eventually(t, func() bool {
			_, err := os.Stat(filepath.Join(f.dir, "started"))
			return err == nil
		}, 5*time.Second, 10*time.Millisecond, "the fake was never asked for its login")

		cancel()
		err := returnsWithin(t, 2*time.Second, done)
		assert.ErrorIs(t, err, context.Canceled)
		assert.NotErrorIs(t, err, clirun.ErrNotLoggedIn)
		assert.NotErrorIs(t, err, clirun.ErrUnavailable)
	})
}
