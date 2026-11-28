// Package fifth proves a harness is one descriptor: a fifth harness,
// registered here and nowhere else, is taken up by every package that
// reads the registry. This test binary is its own, so no other test sees
// it. (The daemon's build of it is internal/daemon's
// TestTheDaemonBuildsAHarnessFromItsDescriptor.)
package fifth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agentspec"
	"github.com/lowaa/slop-factory/slop-bot/internal/cli"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/doctor"
	"github.com/lowaa/slop-factory/slop-bot/internal/doctor/doctortest"
	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/adapter"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/claudecode"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/tuidriver"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/versions"
	"github.com/lowaa/slop-factory/slop-bot/internal/mergeguard"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/platform"
	"github.com/lowaa/slop-factory/slop-bot/internal/setup"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets"

	_ "github.com/lowaa/slop-factory/slop-bot/internal/harness/builtin"
)

// probed is what the fifth's doctor probe saw: the model it was given.
var probed = make(chan string, 1)

var fifth = &registry.Descriptor{
	Name: "fifth",
	Drivers: []*registry.Driver{{Name: "tui", TUI: true,
		Build:   func(*registry.Deps) harness.AIHarness { return nil },
		Profile: func() *tuidriver.Profile { return &tuidriver.Profile{Harness: "fifth"} },
	}},
	Efforts:             []string{"lo", "hi"},
	Binary:              "fifth-cli",
	Install:             registry.Install{Linux: "apt install fifth-cli", Darwin: "brew install fifth-cli"},
	Tested:              versions.Range{Min: "5.0", Below: "5.1"},
	APIKeyVars:          []string{"FIFTH_API_KEY"},
	ShellTools:          []string{"sh5"},
	MCP:                 harness.MCPSlashed,
	SessionPrefix:       "fifth-",
	NoPermissionPrompts: true,
	Probe: func(_ context.Context, p registry.Prober) {
		probed <- p.Model()
		p.Pass("signed in", "fifth is signed in")
	},
}

func TestMain(m *testing.M) {
	registry.Builtin.Register(fifth)
	os.Exit(m.Run())
}

func parse(t *testing.T, yml string) (*config.Config, error) {
	t.Helper()
	return config.Parse([]byte(yml), "/etc/sb", "/home/u")
}

func TestConfig(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "default_harness: fifth\nharnesses: {fifth: {}}\n")
	require.NoError(t, err)
	assert.Equal(t, "tui", c.Harnesses["fifth"].Driver, "its default driver")

	_, err = parse(t, "default_harness: fifth\nharnesses: {fifth: {driver: rpc}}\n")
	require.ErrorContains(t, err, `harnesses.fifth.driver: "rpc" isn't a driver for fifth (have: tui)`)
	_, err = parse(t, "default_harness: fifth\nharnesses: {fifth: {permissive: false}}\n")
	require.ErrorContains(t, err, "harnesses.fifth.permissive: fifth has no permission prompts")
	_, err = parse(t, "harnesses: {sixth: {}}\ndefault_harness: sixth\n")
	require.ErrorContains(t, err, "known: claude-code, codex, pi, agy, fifth")
}

func TestAgentSpec(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "default_harness: fifth\nharnesses: {fifth: {}}\n")
	require.NoError(t, err)
	require.NoError(t, agentspec.Validate(tickets.AgentSpec{Harness: "fifth", Effort: "hi"}, c))
	err = agentspec.Validate(tickets.AgentSpec{Harness: "fifth", Effort: "max"}, c)
	require.ErrorIs(t, err, agentspec.ErrInvalid)
	assert.ErrorContains(t, err, "(lo, hi)")
}

func TestSetup(t *testing.T) {
	t.Parallel()
	raw, err := setup.DefaultConfig(&setup.ConfigOptions{BriefingPath: "/b/briefing.md", Harnesses: []string{"fifth"}})
	require.NoError(t, err)
	assert.Contains(t, string(raw), "default_harness: fifth")
	raw, err = setup.DefaultConfig(&setup.ConfigOptions{BriefingPath: "/b/briefing.md"})
	require.NoError(t, err)
	assert.Contains(t, string(raw), "fifth", "the template offers it among the others")
}

func TestDoctor(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "default_harness: fifth\nharnesses: {fifth: {model: m5}}\n")
	require.NoError(t, err)
	cmds := doctortest.NewCommands()
	cmds.OnPath("fifth-cli", "/opt/fifth-cli")
	cmds.Answer("fifth-cli --version", &execx.Result{Stdout: "fifth 5.2.0\n"})
	opts := &doctor.Options{
		OS: platform.Linux, Config: c, Commands: cmds, PathsErr: errors.New("no paths: only the harness rows matter here"),
		Lookup: func(string) (string, bool) { return "", false }, Environ: func() []string { return nil },
	}
	rep := doctor.New(opts).Run(t.Context())
	rows := map[string]doctor.Result{}
	for _, r := range rep.Results {
		if r.Group == "harness fifth" {
			rows[r.Name] = r
		}
	}
	assert.Equal(t, "/opt/fifth-cli", rows["binary"].Detail, "its binary, looked up by its descriptor's name")
	assert.Contains(t, rows["version"].Detail, "fifth-cli 5.2.0 is outside the tested range (5.0 up to 5.1)")
	assert.Equal(t, "fifth is signed in", rows["signed in"].Detail, "its own probe ran")
	assert.Equal(t, "m5", <-probed)

	cmds.Remove("fifth-cli")
	rep = doctor.New(opts).Run(t.Context())
	i := slices.IndexFunc(rep.Results, func(r doctor.Result) bool { return r.Group == "harness fifth" && r.Name == "binary" })
	require.GreaterOrEqual(t, i, 0)
	assert.Equal(t, "apt install fifth-cli", rep.Results[i].Fix, "its install hint")
}

func TestTheMergeGuardReadsItsToolNames(t *testing.T) {
	t.Parallel()
	cl := mergeguard.NewClassifier(nil)
	assert.NotNil(t, cl.Classify(t.Context(), fifth.Call("sh5", "gh pr merge 1", "/")), "its shell")
	assert.NotNil(t, cl.Classify(t.Context(), fifth.Call("github/merge_pull_request", "", "/")), "its MCP naming")
	assert.Nil(t, cl.Classify(t.Context(), fifth.Call("Bash", "gh pr merge 1", "/")), "not another harness's shell")
	assert.Equal(t, harness.CallShell, registry.Builtin.AnyCall("sh5", "ls", "/").Kind, "an unnamed hook knows it too")
}

// TestTheHookReadsItsToolNames runs `slop-bot hook pre-tool --harness
// fifth` with no daemon: it decides alone, by the fifth's names.
func TestTheHookReadsItsToolNames(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	vars := map[string]string{"XDG_RUNTIME_DIR": t.TempDir()}
	run := func(tool, command string, args ...string) string {
		payload, err := json.Marshal(map[string]any{"tool_name": tool, "cwd": "/", "tool_input": map[string]any{"command": command}})
		require.NoError(t, err)
		var out, errOut bytes.Buffer
		deps := &cli.Deps{
			Stdout: &out, Stderr: &errOut, Stdin: bytes.NewReader(payload), Token: "a-token-no-daemon-knows",
			Env: &paths.Env{Lookup: func(k string) (string, bool) { v, ok := vars[k]; return v, ok }, Home: home,
				UID: os.Getuid(), OS: platform.Current(), Stat: os.Stat, OwnedByUser: func(os.FileInfo) bool { return true }},
		}
		require.Equal(t, 0, cli.Execute(t.Context(), deps, append([]string{"hook", "pre-tool"}, args...)), errOut.String())
		return out.String()
	}
	assert.Contains(t, run("sh5", "gh pr merge 1", "--harness", "fifth"), `"permissionDecision":"deny"`)
	assert.Empty(t, run("Bash", "gh pr merge 1", "--harness", "fifth"), "Bash is no shell of the fifth's")
	assert.Contains(t, run("sh5", "gh pr merge 1"), `"permissionDecision":"deny"`, "an unnamed hook reads every harness's names")
}

func TestOnlyItsOwnAPIKeys(t *testing.T) {
	t.Parallel()
	environ := func() []string { return []string{"FIFTH_API_KEY=k5", "ANTHROPIC_API_KEY=ka", "PATH=/bin"} }
	b := &adapter.Base{Environ: environ}
	opted := &harness.Workspace{APIKeyOptIn: true}
	own := b.Env(fifth, opted, nil)
	assert.Contains(t, own, "FIFTH_API_KEY=k5")
	assert.NotContains(t, own, "ANTHROPIC_API_KEY=ka")
	other := b.Env(claudecode.Descriptor, opted, nil)
	assert.NotContains(t, other, "FIFTH_API_KEY=k5", "another harness's agent never gets its key")
	assert.Contains(t, other, "ANTHROPIC_API_KEY=ka")
	assert.NotContains(t, b.Env(fifth, &harness.Workspace{}, nil), "FIFTH_API_KEY=k5", "nor its own, not opted in")
}

func TestItsSessionsAreKnownByTheirPrefix(t *testing.T) {
	t.Parallel()
	d, ok := registry.Builtin.ForSession(tuidriver.SessionName(fifth.SessionPrefix, "a1"))
	require.True(t, ok)
	assert.Same(t, fifth, d)
	assert.Equal(t, "fifth", d.Drivers[0].Profile().Harness)
}
