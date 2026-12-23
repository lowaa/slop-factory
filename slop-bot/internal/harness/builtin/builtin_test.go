package builtin_test

import (
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	_ "github.com/lowaa/slop-factory/slop-bot/internal/harness/builtin"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/codex"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/tuidriver"
)

// The order is what the config template and messages list, and its first is
// the default harness.
func TestTheHarnessesOfThisBuildInOrder(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"claude-code", "codex", "pi", "agy"}, registry.Builtin.Names())
	assert.Equal(t, "claude-code", registry.Builtin.Default().Name)
}

// Every driver builds a harness that calls itself what its descriptor does,
// as conversations and the config name it.
func TestEachDriverBuildsTheHarnessItsDescriptorNames(t *testing.T) {
	t.Parallel()
	deps := &registry.Deps{Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}, ClientVersion: "9.8.7", TUI: &tuidriver.Sessions{}}
	for _, d := range registry.Builtin.All() {
		require.NotNil(t, d.Probe, d.Name)
		for _, dr := range d.Drivers {
			h := dr.Build(deps)
			assert.Equal(t, d.Name, h.Name())
			assert.Equal(t, dr.Name, h.Driver())
			assert.True(t, h.Capabilities().MidTurnSteer, d.Name)
			f := h.Features()
			require.NotNil(t, f.Transcripts, d.Name)
			assert.NotNil(t, f.Transcripts(), d.Name)
			if dr.TUI {
				assert.Equal(t, d.Name, dr.Profile().Harness)
			}
			if c, ok := h.(*codex.Harness); ok {
				assert.Equal(t, "9.8.7", c.Version)
			}
		}
	}
}
