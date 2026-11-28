package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/service"
)

// The real runners are the one execx.Exec, each with its own bound: a
// service manager or harness that hangs must not hang the CLI.
func TestFromOSBoundsEveryCommandItRuns(t *testing.T) {
	t.Parallel()
	deps, err := FromOS()
	require.NoError(t, err)
	assert.Equal(t, execx.Exec{Timeout: service.CommandTimeout}, deps.ServiceRunner)
	assert.Equal(t, execx.Exec{Timeout: probeTimeout}, deps.Commands)
}
