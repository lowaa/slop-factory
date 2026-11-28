package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func parse(t *testing.T, yml string) (*Config, error) {
	t.Helper()
	return Parse([]byte(yml), "/etc/sb", "/home/u")
}

func TestEmptyConfigGetsEveryDefault(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "")
	require.NoError(t, err)
	assert.Equal(t, "/home/u/slop-bot/workspace", c.WorkspaceDir)
	assert.Empty(t, c.BriefingPath, "an absent briefing_path means no custom briefing")
	assert.Equal(t, "claude-code", c.DefaultHarness)
	assert.True(t, *c.AgentsMaySetUrgent)
	assert.Equal(t, "local", c.Ticketing.System)
	assert.Equal(t, 4, c.Concurrency.MaxActive)
	assert.Equal(t, 12, c.Concurrency.MaxLive)
	assert.Equal(t, 1, c.Concurrency.Urgent.MaxActive)
	assert.False(t, c.Autonomy.Enabled)
	assert.Equal(t, 50, c.AutonomyBudget())
	assert.Equal(t, 3, c.Agents.Nudges)
	assert.Equal(t, 15*time.Minute, c.Agents.StallAfter.D())
	assert.Equal(t, 24*time.Hour, c.Agents.AskReminderAfter.D())
	assert.Equal(t, 30*time.Second, c.Agents.AttachLease.D())
	assert.Equal(t, 30*24*time.Hour, c.Retention.StateChanges.D())
	assert.Equal(t, 30*24*time.Hour, c.Retention.Messages.D())
	assert.Equal(t, 90*24*time.Hour, c.Retention.Agents.D(), "outlasts a retained transcript")
	require.Contains(t, c.Harnesses, "claude-code")
	assert.Equal(t, "stream-json", c.Harnesses["claude-code"].Driver)
	assert.True(t, *c.Harnesses["claude-code"].Permissive)
	assert.False(t, c.Harnesses["claude-code"].APIKeyOptIn)
	assert.InDelta(t, 95.0, c.Harnesses["claude-code"].LimitThreshold, 0)
}

func TestFullConfig(t *testing.T) {
	t.Parallel()
	c, err := parse(t, `
workspace_dir: ~/ws
briefing_path: briefing.md
default_harness: codex
agents_may_set_urgent: false
ticketing: {system: local}
repos:
  - {name: slop-factory, path: /src/slop-factory}
  - {name: rel, path: ../rel}
concurrency: {max_active: 2, max_live: 10, urgent: {max_active: 2}}
autonomy: {enabled: true, tickets_per_agent: 3}
harnesses:
  codex: {limit_threshold: 80}
  agy: {driver: tui, permissive: false, model: gemini-x}
  pi:
agents: {nudges: 5, stall_after: 30m, ask_reminder_after: 2h, attach_lease: 1m}
retention: {transcripts: 72h, events: 48h, state_changes: 12h, messages: 6h, agents: 96h}
doctor: {require: [gh, shellcheck]}
`)
	require.NoError(t, err)
	assert.Equal(t, "/home/u/ws", c.WorkspaceDir)
	assert.Equal(t, "/etc/sb/briefing.md", c.BriefingPath, "relative to the config file's directory")
	assert.False(t, *c.AgentsMaySetUrgent)
	r, ok := c.Repo("rel")
	require.True(t, ok)
	assert.Equal(t, "/etc/rel", r.Path)
	assert.Equal(t, 12, c.AutonomyBudget(), "3 × (2 + 2) slots")
	assert.Equal(t, "app-server", c.Harnesses["codex"].Driver)
	assert.InDelta(t, 80.0, c.Harnesses["codex"].LimitThreshold, 0)
	assert.Equal(t, "rpc", c.Harnesses["pi"].Driver, "a bare harness key gets its default driver")
	assert.False(t, *c.Harnesses["agy"].Permissive)
	assert.Equal(t, "gemini-x", c.Harnesses["agy"].Model)
	assert.Empty(t, c.Harnesses["pi"].Model)
	assert.Equal(t, []string{"gh", "shellcheck"}, c.Doctor.Require)
	assert.Equal(t, 30*time.Minute, c.Agents.StallAfter.D())
	assert.Equal(t, time.Minute, c.Agents.AttachLease.D())
	assert.Equal(t, 48*time.Hour, c.Retention.Events.D())
	assert.Equal(t, 12*time.Hour, c.Retention.StateChanges.D())
	assert.Equal(t, 6*time.Hour, c.Retention.Messages.D())
	assert.Equal(t, 96*time.Hour, c.Retention.Agents.D())
}

func TestInvalidConfigsNameTheField(t *testing.T) {
	t.Parallel()
	cases := map[string]struct{ yml, want string }{
		"typo key":                {"workspace_dri: /x\n", "field workspace_dri not found"},
		"unknown harness":         {"harnesses: {cursor: {}}\ndefault_harness: cursor\n", "harnesses.cursor: unknown harness"},
		"bad driver":              {"harnesses: {claude-code: {driver: tui}}\n", `harnesses.claude-code.driver: "tui" isn't a driver`},
		"default not present":     {"default_harness: pi\nharnesses: {codex: {}}\n", `default_harness: "pi" isn't configured`},
		"unknown ticketing":       {"ticketing: {system: jira}\n", `ticketing.system: "jira"`},
		"slop-tickets no section": {"ticketing: {system: slop-tickets}\n", "ticketing.slop-tickets: is needed"},
		"slop-tickets plain http": {"ticketing: {slop-tickets: {url: 'http://tickets.example', tenant: a, credentials: c}}\n",
			"ticketing.slop-tickets.url: \"http://tickets.example\": want https"},
		"slop-tickets url creds": {"ticketing: {slop-tickets: {url: 'https://u:p@x', tenant: a, credentials: c}}\n",
			"no credentials, query or fragment"},
		"slop-tickets no url": {"ticketing: {slop-tickets: {tenant: a, credentials: c}}\n", "ticketing.slop-tickets.url"},
		"slop-tickets bad url": {"ticketing: {slop-tickets: {url: '://x', tenant: a, credentials: c}}\n",
			"ticketing.slop-tickets.url: parse"},
		"slop-tickets tenant": {"ticketing: {slop-tickets: {url: 'https://x', tenant: Acme, credentials: c}}\n",
			`ticketing.slop-tickets.tenant: "Acme"`},
		"slop-tickets no tenant": {"ticketing: {slop-tickets: {url: 'https://x', credentials: c}}\n",
			`ticketing.slop-tickets.tenant: ""`},
		"slop-tickets no credentials": {"ticketing: {slop-tickets: {url: 'https://x', tenant: a}}\n",
			"ticketing.slop-tickets.credentials: is empty"},
		"duplicate repo":        {"repos: [{name: a, path: /a}, {name: a, path: /b}]\n", `repos[1].name: "a" is listed twice`},
		"unnamed repo":          {"repos: [{path: /a}]\n", "repos[0].name: is empty"},
		"repo name with slash":  {"repos: [{name: owner/repo, path: /a}]\n", `repos[0].name: "owner/repo": want a letter or digit first`},
		"repo name dot first":   {"repos: [{name: .github, path: /a}]\n", `repos[0].name: ".github": want a letter or digit first`},
		"repo without path":     {"repos: [{name: a}]\n", "repos[0].path: is empty"},
		"max_live too small":    {"concurrency: {max_active: 4, max_live: 2}\n", "concurrency.max_live: 2 is below"},
		"bad duration":          {"agents: {stall_after: soon}\n", `"soon" isn't a duration`},
		"zero budget":           {"autonomy: {tickets_per_agent: -1}\n", "tickets_per_agent: must be at least 1"},
		"negative concurrency":  {"concurrency: {max_active: -1}\n", "max_active and urgent.max_active must be at least 1"},
		"blank required binary": {"doctor: {require: [gh, \"\"]}\n", "doctor.require[1]: is empty"},
		"limit over 100":        {"harnesses: {claude-code: {limit_threshold: 101}}\n", "harnesses.claude-code.limit_threshold: 101 isn't a percentage"},
		"negative limit":        {"harnesses: {claude-code: {limit_threshold: -5}}\n", "limit_threshold: -5"},
		"pi restricted":         {"default_harness: pi\nharnesses: {pi: {permissive: false}}\n", "harnesses.pi.permissive: pi has no permission prompts"},
		"negative retention":    {"retention: {transcripts: -1h}\n", "retention.transcripts: -1h0m0s isn't a positive duration"},
		"negative messages":     {"retention: {messages: -1h}\n", "retention.messages: -1h0m0s"},
		"negative agents":       {"retention: {agents: -2h}\n", "retention.agents: -2h0m0s"},
		"negative changes":      {"retention: {state_changes: -1m}\n", "retention.state_changes: -1m0s"},
		"tiny attach lease":     {"agents: {attach_lease: 10ms}\n", "agents.attach_lease: 10ms is below 1s"},
		"negative stall":        {"agents: {stall_after: -1m}\n", "stall_after and ask_reminder_after must not be negative"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := parse(t, tc.yml)
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

func TestSlopTicketsSection(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "ticketing:\n  system: slop-tickets\n  slop-tickets: {url: 'https://tickets.example/api', tenant: acme-co, credentials: ~/st.token}\n")
	require.NoError(t, err)
	assert.Equal(t, TicketingSlopTickets, c.Ticketing.System)
	assert.Equal(t, &SlopTickets{URL: "https://tickets.example/api", Tenant: "acme-co", Credentials: "/home/u/st.token"},
		c.Ticketing.SlopTickets, "the credentials file is resolved like any path")
	for _, local := range []string{"http://localhost:8080", "http://127.0.0.1:9", "http://[::1]:9"} {
		_, err := parse(t, "ticketing: {slop-tickets: {url: '"+local+"', tenant: a, credentials: c}}\n")
		assert.NoError(t, err, "plain http to this machine: %s", local)
	}
}

// An agent's record outlives its retained transcript by default, so the
// transcript is still found by its ticket's id.
func TestAgentRetentionDefaultsToAtLeastTheTranscripts(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "retention: {transcripts: 4320h}\n")
	require.NoError(t, err)
	assert.Equal(t, 4320*time.Hour, c.Retention.Agents.D())
}

func TestLoadReadsTheFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "slop-bot-config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("briefing_path: b.md\n"), 0o600))
	c, err := Load(path, "/home/u")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "b.md"), c.BriefingPath)

	_, err = Load(filepath.Join(dir, "missing.yaml"), "/home/u")
	assert.ErrorContains(t, err, "missing.yaml")
}

func TestDefaultMaxLiveCoversBothPools(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "concurrency: {max_active: 1, urgent: {max_active: 5}}\n")
	require.NoError(t, err)
	assert.GreaterOrEqual(t, c.Concurrency.MaxLive, c.Slots())
}

// `--config ./cfg.yaml` must still give absolute paths: worktree paths are
// compared with git's, which are absolute.
func TestARelativeConfigPathGivesAbsolutePaths(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "slop-bot-config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("workspace_dir: ws\nrepos: [{name: a, path: repos/a}]\n"), 0o600))
	cwd, err := os.Getwd()
	require.NoError(t, err)
	rel, err := filepath.Rel(cwd, path)
	require.NoError(t, err)
	require.False(t, filepath.IsAbs(rel))

	c, err := Load(rel, "/home/u")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "ws"), c.WorkspaceDir)
	assert.Equal(t, filepath.Join(dir, "repos", "a"), c.Repos[0].Path)
}
