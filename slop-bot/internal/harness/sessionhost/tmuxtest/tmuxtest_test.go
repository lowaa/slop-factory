package tmuxtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness/sessionhost"
)

// childSocket, set, makes TestAServerOutlivesNoTestProcess's child: a test
// process that starts a server and ends without its cleanups.
const childSocket = "TMUXTEST_CHILD_SOCKET"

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
	b := make([]byte, 6)
	_, err := rand.Read(b)
	require.NoError(t, err)
	socket := "sbt-" + hex.EncodeToString(b)
	// The test's own view of the child's server, and its kill should the
	// guard fail.
	host, err := sessionhost.NewTmux(&sessionhost.TmuxOptions{Socket: socket})
	require.NoError(t, err)
	t.Cleanup(func() { _ = host.KillServer(context.Background()) })

	child := exec.Command(os.Args[0], "-test.run=^TestAServerOutlivesNoTestProcess$") // #nosec G204 -- this test binary
	child.Env = append(os.Environ(), childSocket+"="+socket, "GORACE=atexit_sleep_ms=0")
	out, err := child.CombinedOutput()
	require.NoError(t, err, "%s", out)

	assert.Eventually(t, func() bool {
		sessions, err := host.List(context.Background())
		return err == nil && len(sessions) == 0
	}, time.Minute, 10*time.Millisecond, "the server outlived its test process")
}
