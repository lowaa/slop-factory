// Package pathstest resolves a test's paths: its home, and a runtime dir of
// its own, so tests in parallel never share a socket.
package pathstest

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
)

// Linux is the paths of a Linux user whose home is home and whose runtime
// dir (XDG_RUNTIME_DIR) is runtime. Keep runtime short: a socket's path has
// a length limit that a test's own temp dir can exceed.
func Linux(t testing.TB, home, runtime string) *paths.Paths {
	t.Helper()
	p, err := paths.Resolve(&paths.Env{
		Lookup: func(k string) (string, bool) {
			if k == "XDG_RUNTIME_DIR" {
				return runtime, true
			}
			return "", false
		},
		Home: home, UID: os.Getuid(), GOOS: "linux",
	})
	require.NoError(t, err)
	return p
}
