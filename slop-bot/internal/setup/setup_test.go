package setup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
)

func TestDefaultConfigLoadsAsWritten(t *testing.T) {
	t.Parallel()
	raw, err := DefaultConfig(&ConfigOptions{
		BriefingPath: "/home/ada/.config/slop-bot/briefing.md", Home: "/home/ada",
		Repos: []config.Repo{
			{Name: "app", Path: "/home/ada/src/app"},
			{Name: "odd-1", Path: "/srv/odd: dir #1/x"},
		},
	})
	require.NoError(t, err)
	assert.Contains(t, string(raw), "briefing_path: ~/.config/slop-bot/briefing.md\n")
	assert.Contains(t, string(raw), "    path: ~/src/app\n")

	c, err := config.Parse(raw, "/home/ada/.config/slop-bot", "/home/ada")
	require.NoError(t, err)
	assert.Equal(t, "/home/ada/.config/slop-bot/briefing.md", c.BriefingPath)
	assert.Equal(t, "claude-code", c.DefaultHarness)
	assert.Equal(t, []string{"claude-code"}, keys(c.Harnesses))
	assert.Equal(t, "/home/ada/slop-bot/workspace", c.WorkspaceDir)
	require.Len(t, c.Repos, 2)
	assert.Equal(t, config.Repo{Name: "app", Path: "/home/ada/src/app"}, c.Repos[0])
	assert.Equal(t, config.Repo{Name: "odd-1", Path: "/srv/odd: dir #1/x"}, c.Repos[1], "YAML specials are quoted")
	assert.Empty(t, c.Doctor.Require)
}

func TestDefaultConfigWithoutReposLeavesAnExample(t *testing.T) {
	t.Parallel()
	raw, err := DefaultConfig(&ConfigOptions{BriefingPath: "/b/briefing.md", Harnesses: []string{"pi", "agy"}})
	require.NoError(t, err)
	assert.Contains(t, string(raw), "repos: []\n#  - name: my-project\n")
	c, err := config.Parse(raw, "/b", "/h")
	require.NoError(t, err)
	assert.Equal(t, "pi", c.DefaultHarness)
	assert.ElementsMatch(t, []string{"pi", "agy"}, keys(c.Harnesses))
	assert.Contains(t, string(raw), "  # claude-code: {}\n  # codex: {}\n")
}

// The commented-out settings show the defaults: uncommented, they change
// nothing.
func TestTheCommentedSettingsAreTheDefaults(t *testing.T) {
	t.Parallel()
	raw, err := DefaultConfig(&ConfigOptions{BriefingPath: "/b/briefing.md"})
	require.NoError(t, err)
	var lines []string
	for _, l := range strings.Split(string(raw), "\n") {
		for _, key := range []string{"debt", "concurrency", "autonomy", "agents", "log_level"} {
			if strings.HasPrefix(l, "# "+key+":") {
				l = strings.TrimPrefix(l, "# ")
			}
		}
		lines = append(lines, l)
	}
	uncommented := strings.Join(lines, "\n")
	for _, key := range []string{"debt", "concurrency", "autonomy", "agents", "log_level"} {
		require.Contains(t, uncommented, "\n"+key+":", "the template shows %s", key)
	}
	c, err := config.Parse([]byte(uncommented), "/b", "/h")
	require.NoError(t, err)
	assert.True(t, *c.Debt.Enabled)
	assert.Equal(t, config.DefaultMaxActive, c.Concurrency.MaxActive)
	assert.Equal(t, config.DefaultUrgentMaxActive, c.Concurrency.Urgent.MaxActive)
	assert.Equal(t, config.DefaultTicketsPerAgent, c.Autonomy.TicketsPerAgent)
	assert.Equal(t, config.DefaultNudges, c.Agents.Nudges)
	assert.Equal(t, config.DefaultStallAfter, c.Agents.StallAfter.D())
	assert.Equal(t, config.DefaultAskReminderAfter, c.Agents.AskReminderAfter.D())
	assert.Equal(t, config.DefaultLogLevel, c.LogLevel)
	assert.Equal(t, "/h/slop-bot/workspace", c.WorkspaceDir)
}

func TestDefaultConfigRefusesWhatWouldNotLoad(t *testing.T) {
	t.Parallel()
	_, err := DefaultConfig(&ConfigOptions{BriefingPath: "/b/briefing.md", Harnesses: []string{"cursor"}})
	assert.ErrorContains(t, err, "unknown harness")
	_, err = DefaultConfig(&ConfigOptions{BriefingPath: "/b/briefing.md",
		Repos: []config.Repo{{Name: "a", Path: "/a"}, {Name: "a", Path: "/b"}}})
	assert.ErrorContains(t, err, "listed twice")
}

func TestWriteNewNeverOverwrites(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "sub", "f")
	wrote, err := WriteNew(path, []byte("first"))
	require.NoError(t, err)
	assert.True(t, wrote)
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	wrote, err = WriteNew(path, []byte("second"))
	require.NoError(t, err)
	assert.False(t, wrote)
	got, err := os.ReadFile(path) // #nosec G304 -- the test's temp file
	require.NoError(t, err)
	assert.Equal(t, "first", string(got))
}

func TestTilde(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "~/a/b", tilde("/home/u/a/b", "/home/u"))
	assert.Equal(t, "/home/user2/a", tilde("/home/user2/a", "/home/u"), "a sibling isn't under home")
	assert.Equal(t, "/home/u", tilde("/home/u", "/home/u"), "home itself stays absolute")
	assert.Equal(t, "/x", tilde("/x", ""))
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestEnableWeb(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	_, err := EnableWeb(path, dir)
	require.Error(t, err)
	for _, text := range []string{"{}", "workspace_dir: ~/sample\n...\n", "bad: [", "web: {enabled: false, listen: '[::]:7842'}"} {
		require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
		cfg, err := EnableWeb(path, dir)
		if strings.HasPrefix(text, "web:") {
			require.NoError(t, err)
		} else {
			require.Error(t, err)
		}
		require.Nil(t, cfg)
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, text, string(raw))
	}
	require.NoError(t, os.WriteFile(path, []byte("# my comment\nuser: ada"), 0o600))
	cfg, err := EnableWeb(path, dir)
	require.NoError(t, err)
	assert.True(t, cfg.Web.Enabled)
	assert.Equal(t, config.DefaultWebListen, cfg.Web.Listen)
	assert.Equal(t, "ada", cfg.User)
	_, err = EnableWeb(path, dir)
	require.NoError(t, err)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "# my comment\nuser: ada"+WebSection, string(got))
}
