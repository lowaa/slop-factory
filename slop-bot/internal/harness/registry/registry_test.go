package registry_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/tuidriver"
)

func build(*registry.Deps) harness.AIHarness { return nil }

func descriptor(name string, mod ...func(*registry.Descriptor)) *registry.Descriptor {
	d := &registry.Descriptor{Name: name, Drivers: []*registry.Driver{{Name: "rpc", Build: build}}}
	for _, m := range mod {
		m(d)
	}
	return d
}

func TestRegistryKeepsTheOrderAndTheFirstIsTheDefault(t *testing.T) {
	t.Parallel()
	r := registry.New()
	assert.Nil(t, r.Default(), "an empty registry has no default")
	r.Register(descriptor("b"))
	r.Register(descriptor("a"))
	assert.Equal(t, []string{"b", "a"}, r.Names())
	assert.Equal(t, "b", r.Default().Name)
	d, ok := r.Lookup("a")
	require.True(t, ok)
	assert.Equal(t, "rpc", d.DefaultDriver())
	assert.True(t, r.Implemented("a", "rpc"))
	assert.False(t, r.Implemented("a", "tui"))
	assert.False(t, r.Implemented("c", "rpc"))
}

func TestRegisterRefusesWhatCantRun(t *testing.T) {
	t.Parallel()
	r := registry.New()
	r.Register(descriptor("a"))
	assert.Panics(t, func() { r.Register(descriptor("a")) }, "a name twice")
	assert.Panics(t, func() { r.Register(&registry.Descriptor{Name: "x"}) }, "no driver")
	assert.Panics(t, func() {
		r.Register(descriptor("y", func(d *registry.Descriptor) { d.Drivers[0].Build = nil }))
	}, "a driver that can't be built")
	assert.Panics(t, func() {
		r.Register(descriptor("z", func(d *registry.Descriptor) { d.Drivers[0].TUI = true }))
	}, "a TUI driver with no profile for the offline hook")
}

func TestForSessionFindsTheHarnessByItsPrefix(t *testing.T) {
	t.Parallel()
	r := registry.New()
	r.Register(descriptor("rpc-only"))
	r.Register(descriptor("tui", func(d *registry.Descriptor) {
		d.SessionPrefix = "tui-"
		d.Drivers[0].TUI, d.Drivers[0].Profile = true, func() *tuidriver.Profile { return nil }
	}))
	d, ok := r.ForSession("tui-a1")
	require.True(t, ok)
	assert.Equal(t, "tui", d.Name)
	_, ok = r.ForSession("other-a1")
	assert.False(t, ok)
}

func TestAHarnessGetsOnlyItsOwnAPIKeys(t *testing.T) {
	t.Parallel()
	r := registry.New()
	a := descriptor("a", func(d *registry.Descriptor) { d.APIKeyVars = []string{"A_KEY"} })
	r.Register(a)
	r.Register(descriptor("b", func(d *registry.Descriptor) { d.APIKeyVars = []string{"B_KEY", "A_KEY"} }))

	keys := r.APIKeys(a, true)
	assert.ElementsMatch(t, []string{"A_KEY", "B_KEY"}, uniq(keys.Known), "every harness's keys are known")
	assert.Equal(t, []string{"A_KEY"}, keys.Allowed, "opted in, a harness gets its own")
	assert.Empty(t, r.APIKeys(a, false).Allowed, "and none without the opt-in")

	stray := descriptor("stray", func(d *registry.Descriptor) { d.APIKeyVars = []string{"S_KEY"} })
	assert.Contains(t, r.APIKeys(stray, false).Known, "S_KEY", "an unregistered harness's own keys are known too")
}

func uniq(s []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range s {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func TestADescriptorReadsItsOwnToolNames(t *testing.T) {
	t.Parallel()
	claude := descriptor("claude", func(d *registry.Descriptor) {
		d.ShellTools, d.MCP = []string{"Bash"}, harness.MCPUnderscored
	})
	codex := descriptor("codex", func(d *registry.Descriptor) {
		d.ShellTools, d.MCP = []string{"exec_command"}, harness.MCPSlashed
	})
	for name, tc := range map[string]struct {
		d          *registry.Descriptor
		tool, cmd  string
		want       *harness.Call
		comparable bool
	}{
		"a shell, its case aside": {claude, "bash", "ls", &harness.Call{Kind: harness.CallShell, Tool: "bash", Command: "ls", Cwd: "/wt"}, true},
		"another's shell is no shell": {claude, "exec_command", "ls",
			&harness.Call{Kind: harness.CallOther, Tool: "exec_command", Cwd: "/wt"}, true},
		"an MCP tool": {claude, "mcp__github__merge_pull_request", "",
			&harness.Call{Kind: harness.CallMCP, Server: "github", Tool: "merge_pull_request", Cwd: "/wt"}, true},
		"Codex's MCP naming": {codex, "github/merge_pull_request", "",
			&harness.Call{Kind: harness.CallMCP, Server: "github", Tool: "merge_pull_request", Cwd: "/wt"}, true},
		"Claude's naming is no MCP name to Codex": {codex, "mcp__github__merge_pull_request", "",
			&harness.Call{Kind: harness.CallOther, Tool: "mcp__github__merge_pull_request", Cwd: "/wt"}, true},
	} {
		assert.Equal(t, tc.want, tc.d.Call(tc.tool, tc.cmd, "/wt"), name)
	}
}

func TestAnyCallReadsAnUnnamedHooksCallByEveryHarnesssNames(t *testing.T) {
	t.Parallel()
	r := registry.New()
	r.Register(descriptor("claude", func(d *registry.Descriptor) { d.ShellTools, d.MCP = []string{"Bash"}, harness.MCPUnderscored }))
	r.Register(descriptor("codex", func(d *registry.Descriptor) { d.ShellTools, d.MCP = []string{"shell"}, harness.MCPSlashed }))
	assert.Equal(t, harness.CallShell, r.AnyCall("shell", "ls", "").Kind, "codex's shell")
	assert.Equal(t, harness.CallShell, r.AnyCall("Bash", "ls", "").Kind, "claude's shell")
	c := r.AnyCall("gh/merge_pr", "", "")
	assert.Equal(t, &harness.Call{Kind: harness.CallMCP, Server: "gh", Tool: "merge_pr"}, c)
	assert.Equal(t, harness.CallOther, r.AnyCall("Read", "", "").Kind)
}

func TestDriverNames(t *testing.T) {
	t.Parallel()
	d := descriptor("a", func(d *registry.Descriptor) {
		d.Drivers = append(d.Drivers, &registry.Driver{Name: "tui", Build: build})
	})
	assert.Equal(t, []string{"rpc", "tui"}, d.DriverNames())
}

func TestErrTextIsOneLine(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "no such file", registry.ErrText(errors.New("no such file"), nil))
	assert.Equal(t, "exited 2: bad flag", registry.ErrText(nil, &registry.ProbeResult{ExitCode: 2, Stderr: "\n bad flag\nusage: ...\n"}))
	assert.Equal(t, "exited 3", registry.ErrText(nil, &registry.ProbeResult{ExitCode: 3}))
}
