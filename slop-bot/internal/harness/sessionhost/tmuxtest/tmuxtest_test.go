package tmuxtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness/sessionhost"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
)

// childSocket, set, makes TestAServerOutlivesNoTestProcess's child: a test
// process that starts a server and ends without its cleanups.
const childSocket = "TMUXTEST_CHILD_SOCKET"

// sessionSocket, set, makes TestAServerOutlivesNoKilledSession's child: a
// test process that starts a server, says so on stdout, and waits to be
// killed.
const sessionSocket = "TMUXTEST_SESSION_SOCKET"

// A test process that ends without its cleanups (killed, or past its
// -timeout) takes its tmux server with it: the server would otherwise run
// on, holding what it inherited.
func TestAServerOutlivesNoTestProcess(t *testing.T) {
	if socket := os.Getenv(childSocket); socket != "" {
		host := Host(t, &sessionhost.TmuxOptions{Socket: socket})
		require.NoError(t, host.Start(context.Background(), &sessionhost.StartSpec{
			Name: "s", Argv: []string{"sleep", "600"}, Env: os.Environ(), Dir: t.TempDir(),
		}))
		os.Exit(0) // no cleanups run
	}
	t.Parallel()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is not installed")
	}
	socket := testSocket(t)
	// The test's own view of the child's server, and its kill should the
	// guard fail.
	host, err := sessionhost.NewTmux(&sessionhost.TmuxOptions{Socket: socket})
	require.NoError(t, err)
	t.Cleanup(func() { _ = host.KillServer(context.Background()) })

	child := exec.Command(os.Args[0], "-test.run=^TestAServerOutlivesNoTestProcess$") // #nosec G204 -- this test binary
	child.Env = append(os.Environ(), childSocket+"="+socket, "GORACE=atexit_sleep_ms=0")
	out, err := child.CombinedOutput()
	require.NoError(t, err, "%s", out)

	ctx := testwait.Step(t, "the server to end with its test process")
	testwait.Until(t, "the server to end with its test process", func() bool {
		sessions, err := host.List(ctx)
		return err == nil && len(sessions) == 0
	})
}

// A runner that kills the test's whole session, so that nothing a killed
// run started goes on running, takes the server with it too: the guard is
// in a session of its own, so it outlives the kill and does its job.
func TestAServerOutlivesNoKilledSession(t *testing.T) {
	if socket := os.Getenv(sessionSocket); socket != "" {
		host := Host(t, &sessionhost.TmuxOptions{Socket: socket})
		require.NoError(t, host.Start(context.Background(), &sessionhost.StartSpec{
			Name: "s", Argv: []string{"sleep", "600"}, Env: os.Environ(), Dir: t.TempDir(),
		}))
		_, _ = os.Stdout.WriteString("started\n")
		select {} // until the session is killed
	}
	t.Parallel()
	// The kill is procps' pkill -s; BSD pkill reads -s otherwise. Runners
	// that kill a whole session (setsid, ps -s, pkill -s) are Linux ones.
	if runtime.GOOS != "linux" {
		t.Skip("killing a whole session this way needs procps (Linux)")
	}
	for _, tool := range []string{"tmux", "pkill"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
	socket := testSocket(t)
	host, err := sessionhost.NewTmux(&sessionhost.TmuxOptions{Socket: socket})
	require.NoError(t, err)
	t.Cleanup(func() { _ = host.KillServer(context.Background()) })

	child := exec.Command(os.Args[0], "-test.run=^TestAServerOutlivesNoKilledSession$") // #nosec G204 -- this test binary
	child.Env = append(os.Environ(), sessionSocket+"="+socket, "GORACE=atexit_sleep_ms=0")
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, err := child.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, child.Start())
	buf := make([]byte, len("started\n"))
	_, err = io.ReadFull(out, buf)
	require.NoError(t, err)
	require.Equal(t, "started\n", string(buf))

	// Everything in the child's session, as such a runner kills it.
	// #nosec G204 -- the child's own session id
	require.NoError(t, exec.Command("pkill", "-KILL", "-s", strconv.Itoa(child.Process.Pid)).Run())
	_ = child.Wait()

	ctx := testwait.Step(t, "the server to end with its killed session")
	testwait.Until(t, "the server to end with its killed session", func() bool {
		sessions, err := host.List(ctx)
		return err == nil && len(sessions) == 0
	})
}

// testSocket is a fresh socket name, of the shape the suite's servers use.
func testSocket(t *testing.T) string {
	t.Helper()
	b := make([]byte, 6)
	_, err := rand.Read(b)
	require.NoError(t, err)
	return "sbt-" + hex.EncodeToString(b)
}
