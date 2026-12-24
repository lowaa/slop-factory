package execx_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
)

// A generous bound: these commands answer at once, and the timeout only
// stops a broken test hanging.
const testTimeout = time.Minute

func TestExecReportsOutputAndExitCode(t *testing.T) {
	t.Parallel()
	sh, err := execx.Exec{}.LookPath("sh")
	require.NoError(t, err)
	res, err := execx.Exec{Timeout: testTimeout}.Run(context.Background(), &execx.Command{
		Path: sh, Args: []string{"-c", `read l; echo "out $l"; echo err >&2; exit 3`}, Input: "in\n",
	})
	require.NoError(t, err)
	assert.Equal(t, "out in\n", res.Stdout)
	assert.Equal(t, "err\n", res.Stderr)
	assert.Equal(t, 3, res.ExitCode)
}

// A server that would run forever is ended once Done sees its answer,
// with stdin kept open until then: exec replaces the shell with a sleep
// that only a kill ends. The timeout is far past go test's own, so only
// Done's kill can end the command: a regression hangs the test rather
// than passing late.
func TestExecEndsAServerOnceItAnswers(t *testing.T) {
	t.Parallel()
	res, err := execx.Exec{Timeout: 24 * time.Hour}.Run(context.Background(), &execx.Command{
		Path:  "/bin/sh",
		Args:  []string{"-c", `read a; echo "one $a"; read b; echo "two $b"; exec sleep 3600`},
		Input: "a\nb\n",
		Done:  func(out string) bool { return strings.Contains(out, "two") },
	})
	require.NoError(t, err)
	assert.Equal(t, "one a\ntwo b\n", res.Stdout)
	assert.Equal(t, 0, res.ExitCode, "killed after answering counts as answered")
}

// Then's reply is written only once the output it answers has arrived: the
// shell reads its second line only after printing the first.
func TestExecRepliesToTheOutputAsItArrives(t *testing.T) {
	t.Parallel()
	var replied bool
	res, err := execx.Exec{Timeout: testTimeout}.Run(context.Background(), &execx.Command{
		Path:  "/bin/sh",
		Args:  []string{"-c", `read a; echo "one $a"; read b; echo "two $b"; exec sleep 3600`},
		Input: "a\n",
		Done:  func(out string) bool { return strings.Contains(out, "two") },
		Then: func(out string) string {
			if replied || !strings.Contains(out, "one a") {
				return ""
			}
			replied = true
			return "b\n"
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "one a\ntwo b\n", res.Stdout)
}

func TestExecTimesOutAHungCommand(t *testing.T) {
	t.Parallel()
	_, err := execx.Exec{Timeout: 10 * time.Millisecond}.Run(context.Background(), &execx.Command{
		Path: "/bin/sh", Args: []string{"-c", "exec sleep 3600"},
	})
	require.ErrorIs(t, err, context.DeadlineExceeded)

	_, err = execx.Exec{Timeout: 10 * time.Millisecond}.Run(context.Background(), &execx.Command{
		Path: "/bin/sh", Args: []string{"-c", "exec sleep 3600"},
		Done: func(string) bool { return false },
	})
	require.ErrorIs(t, err, context.DeadlineExceeded, "a server that never answers ends at the timeout too")
}

func TestExecReportsAMissingBinary(t *testing.T) {
	t.Parallel()
	_, err := execx.Exec{}.LookPath("slop-bot-no-such-binary")
	require.Error(t, err)
	_, err = execx.Exec{Timeout: testTimeout}.Run(context.Background(), &execx.Command{Path: "/nonexistent/x"})
	require.Error(t, err)
}

// A command that exits 0 but leaves a child holding its output is a success:
// its output is complete, and the child is ended with its group.
func TestExecTakesAnExitThatLeftAChildBehind(t *testing.T) {
	t.Parallel()
	res, err := execx.Exec{Timeout: testTimeout, WaitDelay: time.Millisecond}.Run(context.Background(),
		&execx.Command{Path: "/bin/sh", Args: []string{"-c", "sleep 3600 & echo ok"}})
	require.NoError(t, err)
	assert.Equal(t, "ok\n", res.Stdout)
	assert.Equal(t, 0, res.ExitCode)
}

// A child that left the command's group survives the group's end; Exec
// stops reading what it holds open rather than wait on it, with or without
// Done. The timeout is far past go test's own, so a regression hangs.
func TestExecStopsReadingWhatAnEscapedChildHolds(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("setsid is not installed")
	}
	for name, done := range map[string]func(string) bool{
		"output":   nil,
		"a server": func(string) bool { return false },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			escaped, pidFile := filepath.Join(dir, "escaped"), filepath.Join(dir, "pid")
			require.NoError(t, syscall.Mkfifo(escaped, 0o600))
			// The command exits only once the child has left its group (the
			// child's write to the fifo): otherwise the group's end could
			// catch it first.
			script := `setsid sh -c 'echo $$ > "$0"; exec sleep 3600' "$0" & read pid < "$0"; echo "$pid" > "$1"`
			res, err := execx.Exec{Timeout: 24 * time.Hour, WaitDelay: time.Millisecond, GroupDelay: time.Millisecond}.Run(context.Background(),
				&execx.Command{Path: "/bin/sh", Args: []string{"-c", script, escaped, pidFile}, Done: done})
			require.NoError(t, err)
			assert.Equal(t, 0, res.ExitCode)
			b, err := os.ReadFile(pidFile)
			require.NoError(t, err)
			pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
			require.NoError(t, err)
			assert.NoError(t, syscall.Kill(pid, syscall.SIGKILL), "the escaped child outlived the group")
		})
	}
}

func TestExecRunsWithTheGivenEnvironment(t *testing.T) {
	t.Parallel()
	res, err := execx.Exec{Timeout: testTimeout}.Run(context.Background(), &execx.Command{
		Path: "/bin/sh", Args: []string{"-c", `echo "${ONLY:-unset} ${HOME:-nohome}"`}, Env: []string{"ONLY=this"},
	})
	require.NoError(t, err)
	assert.Equal(t, "this nohome\n", res.Stdout)
}

// A command killed by cancellation mid-run exits -1, which must not come
// back as a Result a caller would read as a state. The fifo tells the test
// the command is running before it cancels. The command keeps it open: on
// macOS, a reader woken only after the writer has closed can wait for ever.
func TestExecReportsCancellationAsAnError(t *testing.T) {
	t.Parallel()
	fifo := filepath.Join(t.TempDir(), "started")
	require.NoError(t, syscall.Mkfifo(fifo, 0o600))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ran := make(chan struct{})
	go func() {
		defer cancel()
		f, err := os.Open(fifo) // #nosec G304 -- the test's own fifo
		if !assert.NoError(t, err) {
			return
		}
		_, _ = f.Read(make([]byte, 1))
		cancel()
		// Open until the command has gone: a reader that closes before the
		// shell has written ends it by SIGPIPE, an exit of its own and no
		// cancellation.
		<-ran
		_ = f.Close()
	}()
	_, err := execx.Exec{Timeout: testTimeout}.Run(ctx, &execx.Command{
		Path: "sh", Args: []string{"-c", `exec 3> "$0"; echo x >&3; exec sleep 1000`, fifo},
	})
	close(ran)
	require.ErrorIs(t, err, context.Canceled)
}

// Without a Timeout the context alone bounds the command.
func TestExecWithoutATimeoutRunsToTheContext(t *testing.T) {
	t.Parallel()
	res, err := execx.Exec{}.Run(context.Background(), &execx.Command{Path: "sh", Args: []string{"-c", "echo ok"}})
	require.NoError(t, err)
	assert.Equal(t, "ok\n", res.Stdout)
}

// A child that ignores the end signal and holds the output pipe is killed
// with its group, so the command finishes instead of waiting on it.
func TestExecKillsAChildThatIgnoresTheEnd(t *testing.T) {
	t.Parallel()
	// WaitDelay is also how long the output has to arrive once sh exits, so it
	// is long enough for a busy machine.
	res, err := execx.Exec{Timeout: testTimeout, WaitDelay: 500 * time.Millisecond, GroupDelay: 20 * time.Millisecond}.Run(
		context.Background(), &execx.Command{
			Path: "/bin/sh", Args: []string{"-c", `trap "" TERM; (sleep 3600) & echo ok`},
		})
	require.NoError(t, err)
	assert.Equal(t, "ok\n", res.Stdout)
}
