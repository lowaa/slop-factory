package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	assert.Equal(t, ArtifactLimits{MaxBytes: 128 << 20, TotalBytes: 10 << 30}, c.Artifacts)
	assert.Equal(t, 12, c.Concurrency.MaxLive)
	assert.Equal(t, 1, c.Concurrency.Urgent.MaxActive)
	assert.False(t, c.Autonomy.Enabled)
	assert.False(t, c.AutoMergeDefault)
	assert.Equal(t, 50, c.AutonomyBudget())
	assert.Equal(t, 3, c.Agents.Nudges)
	assert.Equal(t, 15*time.Minute, c.Agents.StallAfter.D())
	assert.Equal(t, 24*time.Hour, c.Agents.AskReminderAfter.D())
	assert.Equal(t, 30*time.Second, c.Agents.AttachLease.D())
	assert.Equal(t, 90*24*time.Hour, c.Retention.StateChanges.D())
	assert.Equal(t, 90*24*time.Hour, c.Retention.Messages.D())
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
auto_merge_default: true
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
agents: {nudges: 5, stall_after: 30m, ask_reminder_after: 2h, attach_lease: 1m, move_grace: 2m, auto_move: {after: 45m, to: [codex, pi]}}
workflow: {roles: {lead: {harness: codex, model: lead-model, effort: high}, dev: {model: dev-model}, review: {model: review-model}}}
retention: {transcripts: 72h, events: 48h, state_changes: 12h, messages: 6h, agents: 96h}
doctor: {require: [gh, shellcheck]}
`)
	require.NoError(t, err)
	assert.Equal(t, "/home/u/ws", c.WorkspaceDir)
	assert.Equal(t, "/etc/sb/briefing.md", c.BriefingPath, "relative to the config file's directory")
	assert.False(t, *c.AgentsMaySetUrgent)
	assert.True(t, c.AutoMergeDefault)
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
	assert.Equal(t, "codex", c.Workflow.Roles.Lead.Harness)
	assert.Equal(t, "lead-model", c.Workflow.Roles.Lead.Model)
	assert.Equal(t, "high", c.Workflow.Roles.Lead.Effort)
	assert.Equal(t, "dev-model", c.Workflow.Roles.Dev.Model)
	assert.Equal(t, "review-model", c.Workflow.Roles.Review.Model)
	assert.Equal(t, []string{"gh", "shellcheck"}, c.Doctor.Require)
	assert.Equal(t, 30*time.Minute, c.Agents.StallAfter.D())
	assert.Equal(t, time.Minute, c.Agents.AttachLease.D())
	assert.Equal(t, 2*time.Minute, c.Agents.MoveGrace.D())
	assert.Equal(t, AutoMove{After: Duration(45 * time.Minute), To: []string{"codex", "pi"}}, c.Agents.AutoMove)
	assert.True(t, c.Agents.AutoMove.On())
	assert.Equal(t, 48*time.Hour, c.Retention.Events.D())
	assert.Equal(t, 12*time.Hour, c.Retention.StateChanges.D())
	assert.Equal(t, 6*time.Hour, c.Retention.Messages.D())
	assert.Equal(t, 96*time.Hour, c.Retention.Agents.D())
}

func TestInvalidConfigsNameTheField(t *testing.T) {
	t.Parallel()
	cases := map[string]struct{ yml, want string }{
		"typo key":              {"workspace_dri: /x\n", "field workspace_dri not found"},
		"unknown harness":       {"harnesses: {cursor: {}}\ndefault_harness: cursor\n", "harnesses.cursor: unknown harness"},
		"bad driver":            {"harnesses: {claude-code: {driver: tui}}\n", `harnesses.claude-code.driver: "tui" isn't a driver`},
		"default not present":   {"default_harness: pi\nharnesses: {codex: {}}\n", `default_harness: "pi" isn't configured`},
		"unknown ticketing":     {"ticketing: {system: jira}\n", `ticketing.system: "jira"`},
		"slop-tickets no url":   {"ticketing: {system: slop-tickets}\n", "ticketing.url: want the slop-tickets server's address"},
		"slop-tickets bad url":  {"ticketing: {system: slop-tickets, url: 'tickets:7420'}\n", "ticketing.url: want the slop-tickets server's address"},
		"url with a password":   {"ticketing: {system: slop-tickets, url: 'https://me:secret@x'}\n", "ticketing.url: want the slop-tickets server's address"},
		"url of another system": {"ticketing: {url: 'https://x'}\n", "ticketing.url and ticketing.token_file are for"},
		"token of another":      {"ticketing: {system: github, token_file: t}\n", "ticketing.url and ticketing.token_file are for"},
		"slop-tickets section":  {"ticketing: {slop-tickets: {url: 'https://x'}}\n", "field slop-tickets not found"},
		"duplicate repo":        {"repos: [{name: a, path: /a}, {name: a, path: /b}]\n", `repos[1].name: "a" is listed twice`},
		"unnamed repo":          {"repos: [{path: /a}]\n", "repos[0].name: is empty"},
		"repo name with slash":  {"repos: [{name: owner/repo, path: /a}]\n", `repos[0].name: "owner/repo": want a letter or digit first`},
		"repo name dot first":   {"repos: [{name: .github, path: /a}]\n", `repos[0].name: ".github": want a letter or digit first`},
		"repo without path":     {"repos: [{name: a}]\n", "repos[0].path: is empty"},
		"max_live too small":    {"concurrency: {max_active: 4, max_live: 2}\n", "concurrency.max_live: 2 is below"},
		"bad duration":          {"agents: {stall_after: soon}\n", `"soon" isn't a duration`},
		"zero budget":           {"autonomy: {tickets_per_agent: -1}\n", "tickets_per_agent: must be at least 1"},
		"negative concurrency":  {"concurrency: {max_active: -1}\n", "concurrency.max_active: must be at least 1"},
		"blank required binary": {"doctor: {require: [gh, \"\"]}\n", "doctor.require[1]: is empty"},
		"limit over 100":        {"harnesses: {claude-code: {limit_threshold: 101}}\n", "harnesses.claude-code.limit_threshold: 101 isn't a percentage"},
		"negative limit":        {"harnesses: {claude-code: {limit_threshold: -5}}\n", "limit_threshold: -5"},
		"zero background cap":   {"concurrency: {background: {max_weekly_usage: 0}}\n", "concurrency.background.max_weekly_usage: 0 isn't a percentage"},
		"background cap over":   {"concurrency: {background: {max_weekly_usage: 120}}\n", "max_weekly_usage: 120"},
		"pi restricted":         {"default_harness: pi\nharnesses: {pi: {permissive: false}}\n", "harnesses.pi.permissive: pi has no permission prompts"},
		"negative retention":    {"retention: {transcripts: -1h}\n", "retention.transcripts: -1h is negative"},
		"negative messages":     {"retention: {messages: -1h}\n", "retention.messages: -1h is negative"},
		"negative agents":       {"retention: {agents: -2h}\n", "retention.agents: -2h is negative"},
		"negative changes":      {"retention: {state_changes: -1m}\n", "retention.state_changes: -1m is negative"},
		"tiny attach lease":     {"agents: {attach_lease: 10ms}\n", "agents.attach_lease: 10ms is below 1s"},
		"negative stall":        {"agents: {stall_after: -1m}\n", "stall_after and ask_reminder_after must not be negative"},
		"zero move grace":       {"agents: {move_grace: 0s}\n", "agents.move_grace: must be positive"},
		"auto move no target":   {"agents: {auto_move: {after: 30m}}\n", "agents.auto_move: after is set but to names no harness"},
		"auto move no after":    {"agents: {auto_move: {to: [codex]}}\n", "agents.auto_move: to is set but after isn't"},
		"auto move negative":    {"agents: {auto_move: {after: -1m, to: [codex]}}\n", "agents.auto_move.after: -1m is negative"},
		"auto move unknown":     {"harnesses: {codex: {}}\nagents: {auto_move: {after: 30m, to: [pi]}}\n", `agents.auto_move.to: "pi" isn't a configured harness`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := parse(t, tc.yml)
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

func TestTheSlopTicketsServerIsNamedByItsURLAndATokenFile(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "ticketing: {system: slop-tickets, url: 'http://127.0.0.1:7420'}\n")
	require.NoError(t, err)
	assert.True(t, c.Ticketing.Shared())
	assert.Equal(t, "/etc/sb/slop-tickets.token", c.Ticketing.TokenFile, "beside the config, by default")
	c, err = parse(t, "ticketing: {system: slop-tickets, url: 'https://tickets', token_file: ~/t}\n")
	require.NoError(t, err)
	assert.Equal(t, "/home/u/t", c.Ticketing.TokenFile)
	_, err = parse(t, "ticketing: {system: slop-tickets, url: 'https://me:secret@x'}\n")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "secret")
	c, err = parse(t, "")
	require.NoError(t, err)
	assert.False(t, c.Ticketing.Shared())
	assert.Empty(t, c.Ticketing.TokenFile)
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

func TestWebExposureWarning(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ web, want, info string }{
		{"{listen: '127.0.0.1:1'}", "", ""},
		{"{listen: '[::1]:1', token: x}", "", ""},
		{"{listen: '0.0.0.0:1'}", "NO LOGIN", ""},
		{"{listen: '0.0.0.0:1', token: x}", "web.token unencrypted", ""},
		{"{listen: '127.0.0.1:1', external_origin: 'https://desk.test', allow_direct_access: true}", "", ""},
		{"{listen: '0.0.0.0:1', external_origin: 'https://desk.test', allow_direct_access: true}", "", "NO LOGIN"},
		{"{listen: '0.0.0.0:1', external_origin: 'https://desk.test', allow_direct_access: true, token: x}", "", "unencrypted"},
		{"{listen: '0.0.0.0:1', allow_direct_access: true}", "NO LOGIN", ""},
	} {
		cfg, err := parse(t, "web: "+c.web)
		require.NoError(t, err)
		if c.want == "" {
			assert.Empty(t, cfg.Web.ExposureWarning(), c.web)
		} else {
			assert.Contains(t, cfg.Web.ExposureWarning(), c.want, c.web)
			assert.Equal(t, cfg.Web.ExternalOrigin != "", strings.Contains(cfg.Web.ExposureWarning(), "gateway"), c.web)
		}
		if c.info == "" {
			assert.Empty(t, cfg.Web.ExposureInfo(), c.web)
		} else {
			assert.Contains(t, cfg.Web.ExposureInfo(), c.info, c.web)
			assert.NotContains(t, cfg.Web.ExposureInfo(), "WARNING", c.web)
		}
	}
}

func TestWebConfig(t *testing.T) {
	t.Parallel()
	for _, yml := range []string{"", "web: {enabled: true}"} {
		cfg, err := parse(t, yml)
		require.NoError(t, err)
		assert.Equal(t, yml != "", cfg.Web.Enabled)
		assert.Equal(t, "127.0.0.1:7842", cfg.Web.Listen)
	}
	for _, listen := range []string{"unix:/tmp/test.sock", ":7842", "example.org:7842", "[::1]:65536", "[::ffff:127.0.0.1]:80", "[::1%eth0]:80"} {
		_, err := parse(t, "web: {enabled: true, listen: '"+listen+"'}")
		assert.ErrorContains(t, err, "web.listen")
	}
}

func TestExternalOrigin(t *testing.T) {
	t.Parallel()
	for _, origin := range []string{"https://desk.example.test", "https://dev-1.test:8443"} {
		cfg, err := parse(t, "web: {external_origin: '"+origin+"'}")
		require.NoError(t, err)
		assert.Equal(t, origin, cfg.Web.ExternalOrigin)
	}
	for _, origin := range []string{
		"http://desk.test", "https://Desk.test", "https://*.test", "https://desk.test/",
		"https://a@desk.test", "https://desk.test?x", "https://desk.test#x", "https://desk.test.",
		"https://desk.test:443", "https://desk.test:080", "https://desk.test:65536", "https://desk.test:0",
		"https://127.0.0.1", "https://127.1", "https://0x7f000001", "https://localhost", "https://a.test,https://b.test",
	} {
		_, err := parse(t, "web: {external_origin: '"+origin+"'}")
		assert.ErrorContains(t, err, "web.external_origin", origin)
	}
}

func TestAnExternalOriginBesideANetworkListener(t *testing.T) {
	t.Parallel()
	for _, listen := range []string{"0.0.0.0:7842", "[::]:7842", "192.0.2.1:7842"} {
		both := "listen: '" + listen + "', external_origin: 'https://desk.test'"
		for _, web := range []string{both, both + ", allow_direct_access: false"} {
			_, err := parse(t, "web: {"+web+"}")
			require.ErrorContains(t, err, "web.external_origin", web)
			assert.ErrorContains(t, err, "web.allow_direct_access: true", web)
		}
		cfg, err := parse(t, "web: {enabled: true, "+both+", allow_direct_access: true}")
		require.NoError(t, err)
		notes := map[string]string{}
		for _, s := range cfg.Effective() {
			notes[s.Key] = s.Note
		}
		assert.Contains(t, notes["web.listen"], "round the HTTPS gateway")
		assert.Contains(t, notes["web.external_origin"], "through the HTTPS gateway")
	}
	_, err := parse(t, "web: {listen: '0.0.0.0:7842', external_origin: 'http://desk.test', allow_direct_access: true}")
	assert.ErrorContains(t, err, "expected https://name")
}

func TestVoiceAddresses(t *testing.T) {
	t.Parallel()
	const both = "enabled: true, listen: '0.0.0.0:7842', external_origin: 'https://desk.test', allow_direct_access: true, "
	cfg, err := parse(t, "web: {"+both+"voice: {'https://desk.test': 'https://desk.test:7440', 'http://192.0.2.1:7842': 'http://192.0.2.1:7440', "+
		"'http://localhost:7842': 'http://localhost:7440', 'http://[2001:db8::1]': 'http://192.0.2.1'}}")
	require.NoError(t, err)
	assert.Equal(t, "https://desk.test:7440", cfg.Web.VoiceAddress("https://desk.test"))
	assert.Equal(t, "http://192.0.2.1:7440", cfg.Web.VoiceAddress("http://192.0.2.1:7842"))
	assert.Empty(t, cfg.Web.VoiceAddress("http://192.0.2.2:7842"))
	effective := map[string]string{}
	for _, s := range cfg.Effective() {
		effective[s.Key] = s.Value
	}
	assert.Contains(t, effective["web.voice"], "http://192.0.2.1:7842 -> http://192.0.2.1:7440, http://[2001:db8::1] -> http://192.0.2.1, http://localhost:7842 -> ")

	const ip = "http://192.0.2.1:7842"
	for pair, want := range map[[2]string]string{
		{"https://other.test", "https://desk.test:7440"}: "isn't web.external_origin",
		{"https://desk.test", ip}:                        "give Slop Voice an https address",
		{ip, "http://192.0.2.1:7440/"}:                   "no path or slash",
		{ip, "http://desk.test:7440"}:                    "no path or slash",
		{ip, "http://192.0.2.1:80"}:                      "no path or slash",
		{ip, "http://192.0.2.1:0"}:                       "no path or slash",
		{ip, "http://192.0.2.1; script-src *"}:           "no path or slash",
		{ip, "https://desk.test script-src"}:             "no path or slash",
		{ip, "ws://192.0.2.1:7440"}:                      "no path or slash",
		{ip, ""}:                                         "no path or slash",
		{"192.0.2.1:7842", ip}:                           "no path or slash",
	} {
		_, err := parse(t, fmt.Sprintf("web: {%svoice: {%q: %q}}", both, pair[0], pair[1]))
		require.ErrorContains(t, err, "web.voice", pair)
		assert.ErrorContains(t, err, want, pair)
	}
}

func TestArtifactQuotasMustBePositive(t *testing.T) {
	t.Parallel()
	for _, yaml := range []string{"artifacts: {max_bytes: 0}", "artifacts: {total_bytes: -1}"} {
		_, err := parse(t, yaml)
		assert.ErrorContains(t, err, "artifacts.max_bytes")
	}
}

func TestRepoRootsDiscoversImmediateGitCheckouts(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := filepath.Join(dir, "src")
	require.NoError(t, os.MkdirAll(filepath.Join(root, "alpha", ".git"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "beta", ".git"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "not-a-repo"), 0o755))
	raw := fmt.Sprintf("workspace_dir: %s\nrepo_roots: [%s]\n", filepath.Join(dir, "ws"), root)
	c, err := Parse([]byte(raw), dir, "/home/ada")
	require.NoError(t, err)
	r, ok := c.Repo("alpha")
	require.True(t, ok)
	assert.Equal(t, filepath.Join(root, "alpha"), r.Path)
	r, ok = c.Repo("beta")
	require.True(t, ok)
	assert.Equal(t, filepath.Join(root, "beta"), r.Path)
	_, ok = c.Repo("not-a-repo")
	assert.False(t, ok)
}

// A checkout cloned after the config loaded is not in the discovered list,
// but Repo resolves it greedily under repo_roots so filing and worktrees find
// it without a reload. A name with no real git checkout there stays unknown,
// and the greedy lookup adds nothing to the list.
func TestRepoGreedyResolvesCheckoutsClonedAfterLoad(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := filepath.Join(dir, "src")
	require.NoError(t, os.MkdirAll(filepath.Join(root, "alpha", ".git"), 0o755))
	raw := fmt.Sprintf("workspace_dir: %s\nrepo_roots: [%s]\n", filepath.Join(dir, "ws"), root)
	c, err := Parse([]byte(raw), dir, "/home/ada")
	require.NoError(t, err)
	require.Len(t, c.Repos, 1) // only alpha, discovered at load

	// beta appears after load; not-a-repo has no git checkout.
	require.NoError(t, os.MkdirAll(filepath.Join(root, "beta", ".git"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "not-a-repo"), 0o755))

	r, ok := c.Repo("beta")
	require.True(t, ok, "a checkout cloned after load resolves greedily")
	assert.Equal(t, filepath.Join(root, "beta"), r.Path)
	_, ok = c.Repo("not-a-repo")
	assert.False(t, ok, "a directory with no git checkout is still unknown")
	_, ok = c.Repo("gamma")
	assert.False(t, ok, "a name with nothing on disk is still unknown")
	assert.Len(t, c.Repos, 1, "the greedy lookup mutates nothing")
}
