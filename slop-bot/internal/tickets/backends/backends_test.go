package backends

import (
	"log/slog"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/local"
)

var t0 = time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)

func testOptions(t *testing.T, yml string) *Options {
	t.Helper()
	dir := t.TempDir()
	cfg, err := config.Parse([]byte(yml), dir, dir)
	require.NoError(t, err)
	return &Options{
		Config: cfg, Paths: &paths.Paths{Data: paths.Dir{Path: dir}},
		Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0),
	}
}

func TestOpenLocal(t *testing.T) {
	t.Parallel()
	b, err := Open(t.Context(), testOptions(t, ""))
	require.NoError(t, err)
	t.Cleanup(func() { _ = b.Close() })
	assert.Equal(t, "local", b.CursorKey)
	assert.NotNil(t, b.Pruner, "its feed's log is on this machine")
	_, isLocal := b.System.(*local.System)
	assert.True(t, isLocal)
}
