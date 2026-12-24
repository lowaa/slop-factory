package cli

import (
	"testing"

	servicekit "github.com/lowaa/go-service-kit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
)

// A service manager or harness that hangs must not hang the CLI. servicekit
// bounds each of its commands itself; the others need a runner with a bound.
func TestFromOSBoundsEveryCommandItRuns(t *testing.T) {
	t.Parallel()
	deps, err := FromOS()
	require.NoError(t, err)
	assert.Equal(t, servicekit.Exec{}, deps.ServiceRunner)
	assert.Equal(t, execx.Exec{Timeout: probeTimeout}, deps.Commands)
}
