package main

import (
	"bytes"
	"errors"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-review/internal/providers"
)

// interruptibleCLI is a codex or claude that is logged in and, once asked
// for a review, starts a child of its own and waits on it. With
// answersFirst its first review completes, and only the next one waits.
type interruptibleCLI struct {
	path string
	dir  string
}

func newInterruptibleCLI(t *testing.T, answersFirst bool) *interruptibleCLI {
	t.Helper()
	c := &interruptibleCLI{path: filepath.Join(t.TempDir(), "cli"), dir: t.TempDir()}
	script := `#!/bin/sh
case "$1 $2" in
  "login status") exit 0 ;;
  "auth status") printf '{"loggedIn":true}'; exit 0 ;;
esac
cat > /dev/null
if [ -e "$FAKE_CLI_DIR/answer" ]; then
  rm "$FAKE_CLI_DIR/answer"
  printf '%s' '` + claudeReviewResult + `'
  exit 0
fi
sleep 1000 &
echo $! > "$FAKE_CLI_DIR/child"
wait
`
	require.NoError(t, os.WriteFile(c.path, []byte(script), 0o755))
	if answersFirst {
		require.NoError(t, os.WriteFile(filepath.Join(c.dir, "answer"), nil, 0o600))
	}
	t.Setenv("FAKE_CLI_DIR", c.dir)
	return c
}

func (c *interruptibleCLI) factory() *providers.Factory {
	return &providers.Factory{CodexCommand: c.path, ClaudeCommand: c.path, ClaudeSandboxTools: []string{}}
}

// interruptOnceWaiting sends sig to this process when the CLI's child is
// up, and returns the child's pid.
func (c *interruptibleCLI) interruptOnceWaiting(t *testing.T, sig syscall.Signal) int {
	t.Helper()
	var child int
	require.Eventually(t, func() bool {
		b, err := os.ReadFile(filepath.Join(c.dir, "child"))
		if err != nil {
			return false
		}
		child, err = strconv.Atoi(strings.TrimSpace(string(b)))
		return err == nil
	}, 10*time.Second, 10*time.Millisecond, "the CLI never started its child")
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	require.NoError(t, syscall.Kill(os.Getpid(), sig))
	return child
}

// surviveSignals keeps a signal run doesn't handle from killing the test
// binary, so that it shows up as a failed assertion.
func surviveSignals(t *testing.T) {
	t.Helper()
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM)
	t.Cleanup(func() { signal.Stop(ch) })
}

type runResult struct {
	err            error
	stdout, stderr bytes.Buffer
}

func startRun(args []string, factory *providers.Factory) <-chan *runResult {
	done := make(chan *runResult, 1)
	go func() {
		res := &runResult{}
		res.err = runWith(args, &res.stdout, &res.stderr, factory)
		done <- res
	}()
	return done
}

func awaitRun(t *testing.T, done <-chan *runResult) *runResult {
	t.Helper()
	select {
	case res := <-done:
		return res
	case <-time.After(10 * time.Second):
		t.Fatal("the run did not stop on the signal")
		return nil
	}
}

// The CLIs run in process groups of their own, so a signal to slop-review
// reaches them, and whatever they started, only if slop-review passes it on.
func TestRun_ASignalStopsTheCLIAndItsChildren(t *testing.T) {
	for _, provider := range []string{"codex", "claude"} {
		for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
			t.Run(provider+" "+sig.String(), func(t *testing.T) {
				rs, _ := setUpCentral(t)
				t.Setenv("SLOP_REVIEW_BASE_URL", "")
				t.Setenv("SLOP_REVIEW_MODEL", "")
				tmp := t.TempDir()
				t.Setenv("TMPDIR", tmp)
				surviveSignals(t)
				cli := newInterruptibleCLI(t, false)

				done := startRun([]string{"--provider=" + provider}, cli.factory())
				child := cli.interruptOnceWaiting(t, sig)
				res := awaitRun(t, done)

				require.ErrorContains(t, res.err, "interrupted")
				assert.Empty(t, res.stdout.String())
				assert.Eventually(t, func() bool {
					return errors.Is(syscall.Kill(child, 0), syscall.ESRCH)
				}, 2*time.Second, 10*time.Millisecond, "the CLI's child outlived the signal")
				homes, err := filepath.Glob(filepath.Join(tmp, "slop-review-codex-home-*"))
				require.NoError(t, err)
				assert.Empty(t, homes, "the factory's directories were left behind")
				assert.Empty(t, rs.all(), "stopping a run is not a failure to report")
			})
		}
	}
}

// What the finished sessions found is not the review that was asked for, so
// it must not be printed as one.
func TestRun_ASignalAfterSomeSessionsFinishedStillFailsTheRun(t *testing.T) {
	rs, _ := setUpCentral(t)
	t.Setenv("SLOP_REVIEW_BASE_URL", "")
	t.Setenv("SLOP_REVIEW_MODEL", "")
	t.Setenv("TMPDIR", t.TempDir())
	writeFile(t, os.Getenv("SLOP_REVIEW_PERSONA_DIR"), "security.md", "You review security.")
	surviveSignals(t)
	cli := newInterruptibleCLI(t, true)

	done := startRun([]string{"--provider=claude", "--persona=standard,security", "--parallelism=1"}, cli.factory())
	cli.interruptOnceWaiting(t, syscall.SIGTERM)
	res := awaitRun(t, done)

	require.ErrorContains(t, res.err, "interrupted")
	assert.Empty(t, res.stdout.String())
	assert.Empty(t, rs.all())
}
