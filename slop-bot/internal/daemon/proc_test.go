package daemon

import (
	"bufio"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// startChild starts a `cat` of this test's own, which runs until its stdin
// closes.
func startChild(t *testing.T) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("cat")
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	})
	return cmd
}

// The TUI a CLI reports is its own child: the pid of anything else (a
// mistake, or a pid that has since been taken by another process) is
// refused, and never signalled.
func TestOnlyTheReportingCLIsChildIsPinned(t *testing.T) {
	t.Parallel()
	child := startChild(t)
	p, err := pinTUI(child.Process.Pid, os.Getpid())
	require.NoError(t, err)
	assert.True(t, p.alive())
	require.NoError(t, p.close())

	_, err = pinTUI(child.Process.Pid, os.Getppid())
	assert.ErrorIs(t, err, errNotTheTUI, "not the reporter's child")
	_, err = pinTUI(1, os.Getpid())
	assert.ErrorIs(t, err, errNotTheTUI)
	_, err = pinTUI(os.Getpid(), os.Getpid())
	assert.ErrorIs(t, err, errNotTheTUI, "the daemon itself")
}

// A grandchild isn't the TUI either: the CLI runs the TUI directly.
func TestAGrandchildIsNotTheTUI(t *testing.T) {
	t.Parallel()
	sh := exec.Command("sh", "-c", "cat & echo $!; wait")
	stdin, err := sh.StdinPipe()
	require.NoError(t, err)
	out, err := sh.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, sh.Start())
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = sh.Process.Signal(syscall.SIGTERM)
		_ = sh.Wait()
	})
	line, err := bufio.NewReader(out).ReadString('\n')
	require.NoError(t, err)
	grandchild, err := strconv.Atoi(strings.TrimSpace(line))
	require.NoError(t, err)
	t.Cleanup(func() { _ = syscall.Kill(grandchild, syscall.SIGTERM) })

	_, err = pinTUI(grandchild, os.Getpid())
	assert.ErrorIs(t, err, errNotTheTUI)
}

// Once its process has gone, a pinned TUI is no longer alive, and a signal
// reaches nothing, whoever has the pid now.
func TestAPinnedTUIThatExitedIsGone(t *testing.T) {
	t.Parallel()
	child := startChild(t)
	p, err := pinTUI(child.Process.Pid, os.Getpid())
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.close() })
	require.NoError(t, child.Process.Kill())
	_, _ = child.Process.Wait()
	assert.False(t, p.alive())
	assert.Error(t, p.signal(syscall.SIGHUP))
}
