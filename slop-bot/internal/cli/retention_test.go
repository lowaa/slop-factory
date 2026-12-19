package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
)

func TestRetentionPreviewIsLocalAndReadOnly(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	p, err := paths.Resolve(h.deps.Env)
	require.NoError(t, err)
	require.NotZero(t, h.run(t, "retention", "preview"))
	assert.NoFileExists(t, p.TicketsDB())
	assert.NoFileExists(t, p.StateDB())

	stop := startDaemon(t, h)
	require.Zero(t, h.run(t, "ticket", "create", "--title", "private"), h.err.String())
	require.Zero(t, h.run(t, "retention", "preview"), h.err.String())
	assert.Contains(t, h.out.String(), "1 preparing  active")
	assert.NotContains(t, h.out.String(), "private")
	stop()
	require.Zero(t, h.run(t, "retention", "preview", "--json"), h.err.String())
	assert.Contains(t, h.out.String(), `"eligible": false`)
	h.deps.Token = "worker"
	assert.Equal(t, exitNoPerm, h.run(t, "retention", "preview"))
}
