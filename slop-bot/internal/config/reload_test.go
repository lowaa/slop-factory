package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const reloadBase = `
default_harness: claude-code
harnesses:
  claude-code: {model: opus}
  pi: {}
repos:
  - {name: app, path: /src/app}
  - {name: lib, path: /src/lib}
retention: {events: 240h}
`

func TestAReloadAppliesTheLiveKeysAndListsTheRestAsPending(t *testing.T) {
	t.Parallel()
	c, err := parse(t, reloadBase)
	require.NoError(t, err)
	next, err := parse(t, `
default_harness: codex
harnesses:
  claude-code: {model: sonnet}
  codex: {}
repos:
  - {name: app, path: /src/app}
  - {name: web, path: /src/web}
retention: {events: 48h}
log_level: debug
doctor: {require: [gh]}
`)
	require.NoError(t, err)
	r, err := c.Reload(next)
	require.NoError(t, err)

	assert.Equal(t, []Change{
		{Key: KeyDefaultHarness, What: Changed, Old: "claude-code", New: "codex"},
		{Key: "harnesses.claude-code", What: Changed},
		{Key: "harnesses.codex", What: Added},
		{Key: "harnesses.pi", What: Removed},
		{Key: "repos.lib", What: Removed},
		{Key: "repos.web", What: Added},
		{Key: KeyDoctorRequire, What: Changed},
	}, r.Applied)
	assert.Equal(t, []string{"claude-code", "pi"}, r.Gone(KeyHarnesses), "changed and removed: what can't change under an agent")
	assert.Equal(t, []string{"lib"}, r.Gone(KeyRepos))
	assert.Equal(t, []Pending{
		{Key: "log_level", Running: "info", File: "debug"},
		{Key: "retention.events", Running: "240h", File: "48h"},
	}, r.Pending)

	run := r.Running
	assert.Equal(t, "codex", run.DefaultHarness)
	assert.Equal(t, "sonnet", run.Harnesses["claude-code"].Model)
	assert.Contains(t, run.Harnesses, "codex")
	assert.NotContains(t, run.Harnesses, "pi")
	_, ok := run.Repo("web")
	assert.True(t, ok)
	assert.Equal(t, []string{"gh"}, run.Doctor.Require)
	assert.Equal(t, "info", run.LogLevel, "a pending key keeps its running value")
	assert.Equal(t, "240h", ShortDuration(run.Retention.Events.D()))
	got := settingsByKey(run)
	assert.Equal(t, FromFile, got["retention.events"].Source, "the running file's sources stand for pending keys")
	assert.Equal(t, FromDefault, got["log_level"].Source)
	assert.Equal(t, FromFile, got[KeyDefaultHarness].Source)
	assert.Equal(t, "claude-code", c.DefaultHarness, "the config reloaded from is unchanged")
}

func TestAReloadOfTheSameFileChangesNothing(t *testing.T) {
	t.Parallel()
	c, err := parse(t, reloadBase)
	require.NoError(t, err)
	next, err := parse(t, reloadBase)
	require.NoError(t, err)
	r, err := c.Reload(next)
	require.NoError(t, err)
	assert.Empty(t, r.Applied)
	assert.Empty(t, r.Pending)
}

// Pending keys keep their running values, so the new live keys are checked
// against those: a repo the new file's workspace_dir would allow can still
// hold the running one.
func TestAReloadIsValidatedAgainstTheRunningSettings(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "workspace_dir: /src/app/wt\nrepos: [{name: lib, path: /src/lib}]\n")
	require.NoError(t, err)
	next, err := parse(t, "workspace_dir: /wt\nrepos: [{name: app, path: /src/app}]\n")
	require.NoError(t, err)
	_, err = c.Reload(next)
	require.ErrorIs(t, err, ErrInvalidReload)
	assert.ErrorContains(t, err, "workspace_dir: /src/app/wt is inside repos[0] (app)")
}

// The runtime overrides aren't the file's: a reload compares and keeps the
// file's values under them, and a concurrency override isn't a pending
// change.
func TestAReloadStartsFromTheFileUnderTheOverrides(t *testing.T) {
	t.Parallel()
	c, err := parse(t, reloadBase)
	require.NoError(t, err)
	o, err := c.WithOverrides(map[string]int{KeyMaxActive: 9})
	require.NoError(t, err)
	o, err = o.WithDefaultHarness("pi")
	require.NoError(t, err)
	next, err := parse(t, reloadBase)
	require.NoError(t, err)
	r, err := o.Reload(next)
	require.NoError(t, err)
	assert.Empty(t, r.Applied)
	assert.Empty(t, r.Pending)
	assert.Equal(t, "claude-code", r.Running.DefaultHarness)
	assert.Equal(t, DefaultMaxActive, r.Running.Concurrency.MaxActive)
}

func TestADefaultHarnessOverride(t *testing.T) {
	t.Parallel()
	c, err := parse(t, reloadBase)
	require.NoError(t, err)
	o, err := c.WithDefaultHarness("pi")
	require.NoError(t, err)
	assert.Equal(t, "pi", o.DefaultHarness)
	assert.Equal(t, "claude-code", o.FileDefaultHarness())
	assert.Equal(t, "claude-code", c.DefaultHarness, "the file's is unchanged")
	assert.Equal(t, Setting{Key: KeyDefaultHarness, Value: "pi", Source: Override, Note: "the config file's: claude-code"},
		settingsByKey(o)[KeyDefaultHarness])

	// Concurrency overrides over it keep it, and the file under both.
	o, err = o.WithOverrides(map[string]int{KeyMaxActive: 2})
	require.NoError(t, err)
	assert.Equal(t, "pi", o.DefaultHarness)
	assert.Equal(t, Override, settingsByKey(o)[KeyDefaultHarness].Source)
	assert.Equal(t, "claude-code", o.FileDefaultHarness())

	_, err = c.WithDefaultHarness("codex")
	require.ErrorIs(t, err, ErrUnknownHarness)
	assert.ErrorContains(t, err, `"codex" (configured: claude-code, pi)`)
}

func TestGitHubSourceChangesRequireRestart(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "ticketing: {system: github}\n"+reloadBase)
	require.NoError(t, err)
	next, err := parse(t, "ticketing: {system: github}\n"+reloadBase)
	require.NoError(t, err)
	_, err = c.Reload(next)
	require.NoError(t, err)
	next.Repos[0].WatchGitHub = true
	r, err := c.Reload(next)
	require.NoError(t, err, "watching GitHub isn't a ticket repository's")
	assert.True(t, r.Running.Repos[0].WatchGitHub)
	next.Repos[0].Project = "new/owner"
	_, err = c.Reload(next)
	require.ErrorIs(t, err, ErrInvalidReload)
}

func TestDebtEnabledInheritsAndReloads(t *testing.T) {
	t.Parallel()
	const repos = `repos:
  - {name: app, path: /src/app}
  - {name: lib, path: /src/lib, debt: {enabled: true}}
  - {name: web, path: /src/web, debt: {enabled: false}}
`
	check := func(c *Config, global bool, source Source) {
		t.Helper()
		assert.Equal(t, source, settingsByKey(c)[KeyDebtEnabled].Source)
		assert.Equal(t, global, c.DebtEnabled(&c.Repos[0]))
		assert.True(t, c.DebtEnabled(&c.Repos[1]))
		assert.False(t, c.DebtEnabled(&c.Repos[2]))
	}
	c, err := parse(t, repos)
	require.NoError(t, err)
	check(c, true, FromDefault)
	off, err := parse(t, "debt: {enabled: false}\n"+repos)
	require.NoError(t, err)
	r, err := c.Reload(off)
	require.NoError(t, err)
	assert.Equal(t, []Change{{Key: KeyDebtEnabled, What: Changed, Old: "true", New: "false"}}, r.Applied)
	assert.Empty(t, r.Pending)
	check(r.Running, false, FromFile)
	on, err := parse(t, "debt: {enabled: true}\n"+repos)
	require.NoError(t, err)
	r, err = r.Running.Reload(on)
	require.NoError(t, err)
	check(r.Running, true, FromFile)
	for _, bad := range []string{"debt: {enable: false}", "debt: {enabled: wrong}", "repos: [{name: app, path: src, debt: {enabled: 1}}]"} {
		_, err = parse(t, bad)
		require.Error(t, err)
	}
}

func TestTurningGitHubWatchingOnOrOffIsAppliedUnderAgents(t *testing.T) {
	t.Parallel()
	c, err := parse(t, reloadBase)
	require.NoError(t, err)
	next, err := parse(t, `
default_harness: claude-code
harnesses:
  claude-code: {model: opus}
  pi: {}
repos:
  - {name: app, path: /src/app, watch_github: true}
  - {name: lib, path: /src/lib2, watch_github: true}
retention: {events: 240h}
`)
	require.NoError(t, err)
	r, err := c.Reload(next)
	require.NoError(t, err)

	assert.Equal(t, []Change{
		{Key: "repos.app", What: Changed, Harmless: true},
		{Key: "repos.lib", What: Changed},
	}, r.Applied)
	assert.Equal(t, []string{"lib"}, r.Gone(KeyRepos), "a moved repo is still in use; watching alone isn't")
	app, _ := r.Running.Repo("app")
	assert.True(t, app.WatchGitHub)
}
