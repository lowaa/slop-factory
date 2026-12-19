//go:build cli_only

package cli

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNoAppInCLIOnlyBuild(t *testing.T) {
	t.Parallel()
	install := newInstallHarness(t)
	install.deps.healthWait = time.Nanosecond
	assert.NotZero(t, install.run(t, "install", "--web"))
	assert.Contains(t, install.err.String(), "CLI-only")
	h := newHarness(t)
	h.deps.Commands = install.cmds
	require.NoError(t, os.WriteFile(h.config, []byte("user: ada\nweb: {enabled: true, listen: '127.0.0.1:0'}\n"), 0o600))
	startDaemon(t, h)
	require.NotZero(t, h.run(t, "web", "open"))
	assert.Contains(t, h.err.String(), "unavailable")
}
