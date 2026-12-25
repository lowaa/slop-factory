package control

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// lastV1 is the last commit on main whose control API was built on Connect
// v1. An agent keeps the CLI it was started with through a daemon's upgrade,
// and a rollback puts an old daemon under a new CLI, so the two builds have
// to work together. This test goes when no host can still run that one.
//
// compat-shim: remove after 2027-02-01 (debt 148).
const lastV1 = "1621dba318ba47c55b7ca17d3fc1878a30012f09"

func TestTheLastBuildOnConnectV1(t *testing.T) {
	t.Parallel()
	if exec.CommandContext(t.Context(), "git", "rev-parse", "--git-dir").Run() != nil {
		t.Skip("no history to build it from: tier1.sh's image has only the source")
	}
	old := oldTests(t)
	t.Run("its daemon, this CLI", func(t *testing.T) {
		t.Parallel()
		against(t, serveFrom(t, old))
	})
	t.Run("its CLI, this daemon", func(t *testing.T) {
		t.Parallel()
		self, err := os.Executable()
		require.NoError(t, err)
		cmd := exec.CommandContext(t.Context(), old, "-test.v", "-test.run=^TestAgainst$") // #nosec G204 -- built by the test
		cmd.Env = append(cmd.Environ(), socketEnv+"="+serveFrom(t, self))
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		assert.Contains(t, string(out), "--- PASS: TestAgainst/transfers")
	})
}

// serveFrom starts bin's TestServeAnotherBuild, and returns its socket.
func serveFrom(t *testing.T, bin string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), bin, "-test.run=^TestServeAnotherBuild$") // #nosec G204 -- built by the test
	cmd.Env, cmd.Stderr = append(cmd.Environ(), serveEnv+"=1"), os.Stderr
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	lines := bufio.NewScanner(stdout)
	t.Cleanup(func() {
		_ = stdin.Close()
		for lines.Scan() { // so that it never waits to write
			continue
		}
		_ = cmd.Wait()
	})
	for lines.Scan() {
		if sock, ok := strings.CutPrefix(lines.Text(), socketLine); ok {
			return sock
		}
	}
	require.FailNow(t, "the server didn't start")
	return ""
}

// oldTests builds this package's tests as of lastV1, with against_test.go.
func oldTests(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	suite, err := filepath.Abs("against_test.go")
	require.NoError(t, err)
	out, err := exec.CommandContext(t.Context(), "sh", "-ec", `
		cd "$(git rev-parse --show-toplevel)"
		# CI's checkout is one commit deep.
		git cat-file -e "$1^{commit}" 2> /dev/null || git fetch --quiet --depth=1 origin "$1"
		git archive --output "$2/old.tar" "$1" go.work.sum slop-bot ticketing
		tar -x -C "$2" -f "$2/old.tar"
		cp "$3" "$2/slop-bot/internal/control/"
		cd "$2"
		go work init ./slop-bot ./ticketing
		cd slop-bot
		go test -c -o "$2/old.test" ./internal/control`, "sh", lastV1, dir, suite).CombinedOutput()
	require.NoError(t, err, "%s", out)
	return filepath.Join(dir, "old.test")
}
