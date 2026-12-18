package liveconfig_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/liveconfig"
)

// parse is yml's config, as Load reads a file.
func (f *fixture) parse(yml string) *config.Config {
	f.t.Helper()
	c, err := config.Parse([]byte(yml), f.dir, f.dir)
	require.NoError(f.t, err)
	return c
}

func accept(*config.Reload) error { return nil }

func TestAReloadPutsTheLiveKeysInForceAndKeepsTheOverrides(t *testing.T) {
	t.Parallel()
	f := newFixture(t, harnesses)
	l := f.load()
	ctx := context.Background()
	require.NoError(t, l.SetConcurrency(ctx, user, map[string]int{config.KeyMaxActive: 7}))
	require.NoError(t, l.SetDefault(ctx, user, "codex"))

	var gave *config.Reload
	plan, err := l.Reload(ctx, user, f.parse("default_harness: claude-code\nharnesses: {claude-code: {}, codex: {}, agy: {}}\nlog_level: debug\n"),
		func(r *config.Reload) error { gave = r; return nil })
	require.NoError(t, err)
	assert.Same(t, plan, gave, "the daemon's part saw the plan")
	cur := l.Current()
	assert.Contains(t, cur.Harnesses, "agy")
	assert.NotContains(t, cur.Harnesses, "pi")
	assert.Equal(t, "codex", cur.DefaultHarness, "the override stands")
	assert.Equal(t, 7, cur.Concurrency.MaxActive)
	assert.Equal(t, "info", cur.LogLevel, "waits for a restart")
	assert.Equal(t, []api.ConfigReloadedPayload{{
		By: "user", Applied: []string{"harnesses.agy added", "harnesses.codex changed", "harnesses.pi removed"}, Pending: []string{"log_level"},
	}}, events[api.ConfigReloadedPayload](f, api.EventConfigReloaded))

	// The next change composes over what was reloaded, not the file the
	// daemon started on.
	require.NoError(t, l.SetDefault(ctx, user, "agy"))
	assert.Contains(t, l.Current().Harnesses, "agy")
}

// What the daemon refuses, or what doesn't validate, leaves the config in
// force as it was and records nothing.
func TestARefusedReloadChangesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, harnesses)
	l := f.load()
	ctx := context.Background()
	require.NoError(t, l.SetDefault(ctx, user, "pi"))
	before := l.Current()
	busy := fmt.Errorf("%w: an agent runs on codex", liveconfig.ErrRefused)
	for name, tc := range map[string]struct {
		yml   string
		apply func(*config.Reload) error
		want  error
		msg   string
	}{
		"the daemon refuses": {"default_harness: claude-code\nharnesses: {claude-code: {}, pi: {}}\n",
			func(*config.Reload) error { return busy }, liveconfig.ErrRefused, "an agent runs on codex"},
		"drops the override's harness": {"default_harness: claude-code\nharnesses: {claude-code: {}}\n",
			accept, liveconfig.ErrRefused, "the default harness override is pi, which the file no longer configures"},
		// Valid alone, with its own workspace_dir; that waits for a restart,
		// and the running one is inside the new repo.
		"invalid against what runs": {harnesses + "workspace_dir: /elsewhere\nrepos: [{name: ws, path: " + f.dir + "}]\n",
			accept, config.ErrInvalidReload, "workspace_dir"},
	} {
		_, err := l.Reload(ctx, user, f.parse(tc.yml), tc.apply)
		require.ErrorIs(t, err, tc.want, name)
		assert.ErrorContains(t, err, tc.msg, name)
		assert.Same(t, before, l.Current(), name)
	}
	assert.Empty(t, events[api.ConfigReloadedPayload](f, api.EventConfigReloaded))
}

// The daemon's part runs only once the reload is known to validate: a
// reload it would have to undo never reaches it.
func TestTheDaemonsPartIsntAskedAboutAnInvalidReload(t *testing.T) {
	t.Parallel()
	f := newFixture(t, harnesses)
	l := f.load()
	require.NoError(t, l.SetDefault(context.Background(), user, "pi"))
	_, err := l.Reload(context.Background(), user, f.parse("harnesses: {claude-code: {}}\n"), func(*config.Reload) error {
		return errors.New("asked")
	})
	require.ErrorIs(t, err, liveconfig.ErrRefused)
}

// Every reload is logged, one that changed nothing too.
func TestAnUnchangedReloadIsRecorded(t *testing.T) {
	t.Parallel()
	f := newFixture(t, harnesses)
	l := f.load()
	plan, err := l.Reload(context.Background(), user, f.parse(harnesses), accept)
	require.NoError(t, err)
	assert.Empty(t, plan.Applied)
	assert.Equal(t, []api.ConfigReloadedPayload{{By: "user", Applied: []string{}}},
		events[api.ConfigReloadedPayload](f, api.EventConfigReloaded))
}
