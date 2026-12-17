package agentproc

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

func sh(t *testing.T, script string) *harness.LaunchSpec {
	t.Helper()
	path, err := exec.LookPath("sh")
	require.NoError(t, err)
	return &harness.LaunchSpec{Path: path, Args: []string{"-c", script}, Env: []string{"PATH=" + os.Getenv("PATH")}, Dir: t.TempDir()}
}

func TestPipesAndExitCode(t *testing.T) {
	t.Parallel()
	p, err := Start(context.Background(), sh(t, `read line; echo "got $line"; echo oops >&2; exit 3`))
	require.NoError(t, err)
	_, err = p.Stdin.Write([]byte("hello\n"))
	require.NoError(t, err)
	line, err := bufio.NewReader(p.Stdout).ReadString('\n')
	require.NoError(t, err)
	assert.Equal(t, "got hello\n", line)
	assert.Equal(t, 3, p.ExitCode())
	assert.NoError(t, p.Err())
	assert.Equal(t, "oops\n", p.Stderr())
}

func TestOutputWrittenBeforeExitIsStillReadableAfterIt(t *testing.T) {
	t.Parallel()
	// Done is awaited before any read, so the output sits unread while Wait
	// runs; a Wait that closed the read end would lose it.
	p, err := Start(context.Background(), sh(t, `echo first; echo last`))
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Stdout.Close() })
	<-p.Done()
	out, err := io.ReadAll(p.Stdout)
	require.NoError(t, err)
	assert.Equal(t, "first\nlast\n", string(out))
}

func TestKillReachesTheWholeGroup(t *testing.T) {
	t.Parallel()
	// The child shell starts a grandchild and reports its pid, then both
	// block. Killing the group must take the grandchild too.
	p, err := Start(context.Background(), sh(t, `sleep 1000 & echo $!; wait`))
	require.NoError(t, err)
	line, err := bufio.NewReader(p.Stdout).ReadString('\n')
	require.NoError(t, err)
	var grandchild int
	_, err = fmtSscan(strings.TrimSpace(line), &grandchild)
	require.NoError(t, err)

	p.Kill()
	assert.Equal(t, 128+int(syscall.SIGKILL), p.ExitCode())
	// The grandchild is gone (or a zombie awaiting init): signal 0 fails, or
	// it reports as not ours. Wait for it via its pid's absence.
	assert.Eventually(t, func() bool { return syscall.Kill(grandchild, 0) != nil }, testWait, testTick)
}

// Once the harness itself has exited, a Kill still reaches what it left in
// its group: the forced stop is for those too. The drain bound is out of
// the way, so only the Kill can end the child holding stdout.
func TestKillAfterTheLeaderExitedReachesTheRestOfTheGroup(t *testing.T) {
	t.Parallel()
	p, err := start(context.Background(), sh(t, `sleep 1000 2>/dev/null & echo $!; exit 0`), &StartOptions{drain: time.Hour})
	require.NoError(t, err)
	r := bufio.NewReader(p.Stdout)
	line, err := r.ReadString('\n')
	require.NoError(t, err)
	var orphan int
	_, err = fmtSscan(strings.TrimSpace(line), &orphan)
	require.NoError(t, err)
	t.Cleanup(func() { _ = syscall.Kill(orphan, syscall.SIGKILL) })
	<-p.Done()

	p.Kill()

	ended := make(chan error, 1)
	go func() {
		_, err := io.ReadAll(r)
		ended <- err
	}()
	ctx, cancel := context.WithTimeout(context.Background(), testWait)
	defer cancel()
	select {
	case err := <-ended:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("the child holding stdout outlived the Kill")
	}
}

// A signal the kernel refuses is reported, unlike a group that has gone.
func TestASignalThatFailsIsAnError(t *testing.T) {
	t.Parallel()
	p, err := Start(context.Background(), sh(t, `read x`))
	require.NoError(t, err)
	t.Cleanup(p.Kill)
	assert.ErrorIs(t, p.Signal(syscall.Signal(9999)), syscall.EINVAL)
}

func TestSignalAfterExitIsANoOp(t *testing.T) {
	t.Parallel()
	p, err := Start(context.Background(), sh(t, `exit 0`))
	require.NoError(t, err)
	<-p.Done()
	assert.NoError(t, p.Signal(syscall.SIGTERM))
}

func TestStartRejectsAMissingCommand(t *testing.T) {
	t.Parallel()
	_, err := Start(context.Background(), &harness.LaunchSpec{})
	assert.Error(t, err)
	_, err = Start(context.Background(), &harness.LaunchSpec{Path: "/nonexistent/harness"})
	assert.ErrorContains(t, err, "/nonexistent/harness")
}

func TestTailKeepsTheLastBytes(t *testing.T) {
	t.Parallel()
	tl := &tail{max: 4}
	_, _ = tl.Write([]byte("abc"))
	_, _ = tl.Write([]byte("defg"))
	assert.Equal(t, "defg", tl.String())
}

func TestAgentEnv(t *testing.T) {
	t.Parallel()
	base := []string{
		"PATH=/bin", "HOME=/h", "GOPATH=/go", "SSH_AUTH_SOCK=/s",
		"ANTHROPIC_API_KEY=placeholder", "OPENAI_API_KEY=placeholder", "GEMINI_API_KEY=placeholder",
		"CLAUDE_CODE_SESSION_ID=parent", "CLAUDECODE=1",
		"CLAUDE_CODE_OAUTH_TOKEN=tok", "CLAUDE_CODE_USE_BEDROCK=1",
		"SLOP_BOT_AGENT_TOKEN=someone-elses", "malformed",
	}
	got := AgentEnv(&EnvOptions{
		Base: base,
		Drop: []string{"SLOP_BOT_AGENT_TOKEN"},
		Set:  map[string]string{"SLOP_BOT_AGENT_TOKEN": "mine", "HOME": "/override"},
	})
	assert.Equal(t, []string{
		"PATH=/bin", "GOPATH=/go", "SSH_AUTH_SOCK=/s",
		"CLAUDE_CODE_OAUTH_TOKEN=tok", "CLAUDE_CODE_USE_BEDROCK=1",
		"HOME=/override", "SLOP_BOT_AGENT_TOKEN=mine",
	}, got, "the user's toolchain variables pass; API keys, a parent harness's variables and another token don't")

	withKeys := AgentEnv(&EnvOptions{Base: base, Keys: &APIKeys{
		Known: []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY"}, Allowed: []string{"ANTHROPIC_API_KEY"},
	}})
	assert.Contains(t, withKeys, "ANTHROPIC_API_KEY=placeholder")
	assert.NotContains(t, withKeys, "OPENAI_API_KEY=placeholder", "opting in lets only the harness's own keys through")
	assert.NotContains(t, withKeys, "GEMINI_API_KEY=placeholder")
	assert.NotContains(t, withKeys, "CLAUDECODE=1", "opting into API keys doesn't let the parent harness's variables through")

	known := AgentEnv(&EnvOptions{Base: []string{"FIFTH_KEY=k", "PATH=/bin"}, Keys: &APIKeys{Known: []string{"FIFTH_KEY"}}})
	assert.Equal(t, []string{"PATH=/bin"}, known, "a registered harness's key is dropped like the well-known ones")
}

func TestOutputWrittenJustBeforeExitIsStillReadable(t *testing.T) {
	t.Parallel()
	p, err := Start(context.Background(), sh(t, `echo last words; exit 0`))
	require.NoError(t, err)
	// The reader only starts once the process has been waited on: the
	// harness's final line must still be there.
	<-p.Done()
	b, err := io.ReadAll(p.Stdout)
	require.NoError(t, err)
	assert.Equal(t, "last words\n", string(b))
}

func TestAChildHoldingStderrDoesntHideTheExit(t *testing.T) {
	t.Parallel()
	// The harness exits, leaving a child that keeps stderr open.
	p, err := start(context.Background(), sh(t, `sleep 1000 >/dev/null & echo $!; read _; echo bye >&2; exit 4`), &StartOptions{drain: time.Millisecond})
	require.NoError(t, err)
	readOrphan(t, p, bufio.NewReader(p.Stdout))

	ctx, cancel := context.WithTimeout(context.Background(), testWait)
	defer cancel()
	select {
	case <-p.Done():
	case <-ctx.Done():
		t.Fatal("the exit was never reported")
	}
	assert.Equal(t, 4, p.ExitCode())
	// No assertion on the stderr tail: once the drain bound passes, how much
	// of it was copied is a race, and TestPipesAndExitCode covers it.
	assert.NoError(t, p.Err())
}

func TestAChildHoldingStdoutDoesntHideTheEnd(t *testing.T) {
	t.Parallel()
	// The harness exits, leaving a child that keeps stdout open: the reader
	// must still reach the end, and the child must be gone.
	p, err := start(context.Background(), sh(t, `sleep 1000 & echo $!; read _; exit 0`), &StartOptions{drain: time.Millisecond})
	require.NoError(t, err)
	r := bufio.NewReader(p.Stdout)
	orphan := readOrphan(t, p, r)

	ended := make(chan error, 1)
	go func() {
		_, err := io.ReadAll(r)
		ended <- err
	}()
	ctx, cancel := context.WithTimeout(context.Background(), testWait)
	defer cancel()
	select {
	case err := <-ended:
		// Closing the read end past the drain bound is how the reader is
		// released, so that's an expected way to end.
		assert.True(t, err == nil || errors.Is(err, os.ErrClosed), "reading stdout: %v", err)
	case <-ctx.Done():
		t.Fatal("the reader never reached the end of stdout")
	}
	assert.Eventually(t, func() bool { return syscall.Kill(orphan, 0) != nil }, testWait, testTick, "the child holding stdout is gone")
}

// readOrphan reads the pid the script echoes of the child it leaves behind,
// arranges for that child to be killed, and only then lets the script exit
// (it waits on a line of stdin): past the 1ms drain bound after the exit the
// read end is closed, which would otherwise race this read.
func readOrphan(t *testing.T, p *Process, r *bufio.Reader) int {
	t.Helper()
	line, err := r.ReadString('\n')
	require.NoError(t, err)
	var orphan int
	_, err = fmtSscan(strings.TrimSpace(line), &orphan)
	require.NoError(t, err)
	t.Cleanup(func() { _ = syscall.Kill(orphan, syscall.SIGKILL) })
	_, err = p.Stdin.Write([]byte("go\n"))
	require.NoError(t, err)
	return orphan
}

// A stdin the caller gives (the wrapper's FIFO) is the process's own, and
// there is no pipe of Process.Stdin.
func TestAGivenStdin(t *testing.T) {
	t.Parallel()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	p, err := StartWith(context.Background(), sh(t, `read line; echo "got $line"`), &StartOptions{Stdin: r})
	require.NoError(t, err)
	require.NoError(t, r.Close())
	assert.Nil(t, p.Stdin)
	_, err = w.WriteString("hello\n")
	require.NoError(t, err)
	require.NoError(t, w.Close())
	line, err := bufio.NewReader(p.Stdout).ReadString('\n')
	require.NoError(t, err)
	assert.Equal(t, "got hello\n", line)
	assert.Equal(t, 0, p.ExitCode())

	_, err = StartWith(context.Background(), &harness.LaunchSpec{Path: "/nonexistent"}, &StartOptions{Stdin: w})
	assert.Error(t, err)
}
