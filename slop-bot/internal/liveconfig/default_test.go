package liveconfig_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/liveconfig"
)

const harnesses = "default_harness: claude-code\nharnesses: {claude-code: {}, codex: {model: gpt-5.5}, pi: {}}\n"

func TestASwitchedDefaultIsInForceAtOnceAndAfterARestart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, harnesses)
	l := f.load()
	ctx := context.Background()
	require.NoError(t, l.SetDefault(ctx, user, "codex"))
	assert.Equal(t, "codex", l.Current().DefaultHarness)
	assert.Equal(t, &liveconfig.Default{Name: "codex", Source: config.Override, File: "claude-code"}, l.Default())
	assert.Equal(t, "codex", f.load().Current().DefaultHarness, "kept in state.db")

	require.NoError(t, l.ResetDefault(ctx, user))
	assert.Equal(t, &liveconfig.Default{Name: "claude-code", Source: config.FromFile, File: "claude-code"}, l.Default())
	assert.Equal(t, "claude-code", f.load().Current().DefaultHarness)

	// A reset with no override changes nothing, and records nothing.
	require.NoError(t, l.ResetDefault(ctx, user))
	assert.Equal(t, []api.DefaultHarnessChangedPayload{
		{By: "user", Old: "claude-code", New: "codex", Source: "override"},
		{By: "user", Old: "codex", New: "claude-code", Source: "file"},
	}, events[api.DefaultHarnessChangedPayload](f, api.EventDefaultHarnessChanged))
}

// The override and the concurrency overrides are one config: changing one
// keeps the other.
func TestTheDefaultAndConcurrencyOverridesCompose(t *testing.T) {
	t.Parallel()
	f := newFixture(t, harnesses)
	l := f.load()
	ctx := context.Background()
	require.NoError(t, l.SetDefault(ctx, user, "pi"))
	require.NoError(t, l.SetConcurrency(ctx, user, map[string]int{config.KeyMaxActive: 7}))
	assert.Equal(t, "pi", l.Current().DefaultHarness)
	require.NoError(t, l.SetDefault(ctx, user, "codex"))
	assert.Equal(t, 7, l.ConcurrencyLimits().MaxActive)
	restarted := f.load()
	assert.Equal(t, "codex", restarted.Current().DefaultHarness)
	assert.Equal(t, 7, restarted.ConcurrencyLimits().MaxActive)
}

func TestADefaultMustBeConfiguredAndLoaded(t *testing.T) {
	t.Parallel()
	f := newFixture(t, harnesses)
	f.loaded = func(name string) bool { return name != "pi" }
	l := f.load()
	ctx := context.Background()
	require.ErrorIs(t, l.SetDefault(ctx, user, "agy"), config.ErrUnknownHarness)
	err := l.SetDefault(ctx, user, "pi")
	require.ErrorIs(t, err, liveconfig.ErrNotLoaded)
	assert.ErrorContains(t, err, "pi is configured, but this daemon can't run it")
	assert.Equal(t, "claude-code", l.Current().DefaultHarness)
	assert.Equal(t, "claude-code", f.load().Current().DefaultHarness, "nothing kept")
	assert.Empty(t, events[api.DefaultHarnessChangedPayload](f, api.EventDefaultHarnessChanged))
}

// An override the file was edited out from under is ignored at start, not
// fatal: the file's default runs, Default names it, and a reset drops it.
func TestADefaultTheFileNoLongerConfiguresIsIgnoredAtStart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, harnesses)
	require.NoError(t, f.load().SetDefault(context.Background(), user, "codex"))
	dir := t.TempDir()
	var err error
	f.cfg, err = config.Parse([]byte("default_harness: claude-code\nharnesses: {claude-code: {}}\n"), dir, dir)
	require.NoError(t, err)

	l := f.load()
	assert.Equal(t, &liveconfig.Default{Name: "claude-code", Source: config.FromFile, File: "claude-code", Ignored: "codex"}, l.Default())
	require.NoError(t, l.ResetDefault(context.Background(), user))
	assert.Empty(t, l.Default().Ignored)
	got, err := f.state.Settings.DefaultHarness(context.Background())
	require.NoError(t, err)
	assert.Empty(t, got)
}

// An override on a harness the daemon turns out not to run (no tmux for a
// tui one, say) is ignored once the harnesses are built, as one the file
// no longer configures is: blank tickets go to the file's default, not a
// harness that can't start them.
func TestADefaultOnAHarnessThatDoesntLoadIsIgnored(t *testing.T) {
	t.Parallel()
	f := newFixture(t, harnesses)
	require.NoError(t, f.load().SetDefault(context.Background(), user, "pi"))
	loaded := true
	f.loaded = func(name string) bool { return loaded || name != "pi" }
	l := f.load()
	assert.Equal(t, "pi", l.Current().DefaultHarness, "Load comes before the harnesses are built")

	loaded = false
	l.SettleDefault()
	assert.Equal(t, &liveconfig.Default{Name: "claude-code", Source: config.FromFile, File: "claude-code", Ignored: "pi"}, l.Default())
	got, err := f.state.Settings.DefaultHarness(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "pi", got, "kept in state.db, for a daemon that can run it")
}
