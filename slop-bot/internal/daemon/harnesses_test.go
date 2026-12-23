package daemon

import (
	"context"
	"log/slog"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/claudecode"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/codex"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/pi"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
	"github.com/lowaa/slop-factory/slop-bot/internal/version"
)

// guardedDaemon is a daemon, unstarted, configured with harnesses from
// reg (nil: registry.Builtin).
func guardedDaemon(reg *registry.Registry, harnesses map[string]*config.HarnessConfig) *Daemon {
	return &Daemon{opts: &Options{
		Config: &config.Config{Harnesses: harnesses}, Registry: reg,
		Logger: slog.New(slog.DiscardHandler), CLIPath: "/bin/slop-bot",
	}, guard: &toolGuard{}}
}

// TestEveryHarnessIsGuarded: Claude Code and pi run the hook, naming
// themselves so it reads their tool names; Codex asks the guard in-process
// (docs/merge_guard.md).
func TestEveryHarnessIsGuarded(t *testing.T) {
	t.Parallel()
	d := guardedDaemon(nil, map[string]*config.HarnessConfig{
		claudecode.Name: {Driver: claudecode.Driver}, pi.Name: {Driver: pi.Driver}, codex.Name: {Driver: codex.Driver},
	})
	hs, err := d.buildHarnesses()
	require.NoError(t, err)

	h, _ := hs.Harness(claudecode.Name)
	cc, ok := h.(*claudecode.Harness)
	require.True(t, ok)
	assert.Equal(t, []string{"/bin/slop-bot", "hook", "pre-tool", "--harness", claudecode.Name}, cc.PreToolHook)
	h, _ = hs.Harness(pi.Name)
	p, ok := h.(*pi.Harness)
	require.True(t, ok)
	assert.Equal(t, []string{"/bin/slop-bot", "hook", "pre-tool", "--harness", pi.Name}, p.PreToolHook)

	h, _ = hs.Harness(codex.Name)
	cx, ok := h.(*codex.Harness)
	require.True(t, ok)
	assert.Same(t, d.guard, cx.Gate, "Codex is given the daemon's guard, so it isn't left on approvalPolicy never")
}

// fifth is a harness only this test registers.
type fifth struct{ deps *registry.Deps }

func (*fifth) Name() string                       { return "fifth-daemon" }
func (*fifth) Driver() string                     { return "rpc" }
func (*fifth) Capabilities() harness.Capabilities { return harness.Capabilities{} }
func (*fifth) Features() *harness.Features        { return &harness.Features{} }
func (*fifth) Start(context.Context, *harness.Workspace, *harness.ConversationRef) (harness.Conversation, error) {
	return nil, nil
}

// TestTheDaemonBuildsAHarnessFromItsDescriptor: a harness registered
// nowhere but the registry is built from the config like any other, with
// the guard and its own hook (harnesstest/fifth covers the other
// consumers). It registers into a registry of its own: in Builtin, a
// second run of the test (-count) would register it twice.
func TestTheDaemonBuildsAHarnessFromItsDescriptor(t *testing.T) {
	t.Parallel()
	reg := registry.New()
	reg.Register(&registry.Descriptor{Name: "fifth-daemon", Drivers: []*registry.Driver{{
		Name: "rpc", Build: func(d *registry.Deps) harness.AIHarness { return &fifth{deps: d} },
	}}})
	d := guardedDaemon(reg, map[string]*config.HarnessConfig{"fifth-daemon": {Driver: "rpc"}})
	hs, err := d.buildHarnesses()
	require.NoError(t, err)
	h, ok := hs.Harness("fifth-daemon")
	require.True(t, ok)
	f, ok := h.(*fifth)
	require.True(t, ok)
	assert.Same(t, d.guard, f.deps.Gate)
	assert.Equal(t, []string{"/bin/slop-bot", "hook", "pre-tool", "--harness", "fifth-daemon"}, f.deps.PreToolHook)
	assert.Equal(t, version.String(), f.deps.ClientVersion)

	chat, ok := d.chatDriver("fifth-daemon", &config.HarnessConfig{Driver: "rpc"}).(*fifth)
	require.True(t, ok)
	assert.Equal(t, version.String(), chat.deps.ClientVersion)
}

func TestReloadSharesTheHostAndPreservesTheTUIHookHub(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is not installed")
	}
	d := newDaemon(t, testPaths(t))
	build := func(deps *registry.Deps) harness.AIHarness { return &fifth{deps: deps} }
	d.opts.Harnesses = map[string]*registry.Driver{
		"rpc": {Build: build}, "tui": {Build: build, TUI: true},
	}
	buildOne := func(name string) *registry.Deps {
		t.Helper()
		built, skipped, err := d.buildEach(map[string]*config.HarnessConfig{name: {}}, []string{name})
		require.NoError(t, err)
		require.Empty(t, skipped)
		return built[name].(*fifth).deps
	}
	require.NotNil(t, buildOne("rpc").RPC)
	host, hub := d.tuiHost()
	require.NotNil(t, host)
	require.Nil(t, hub)
	kit := buildOne("tui").TUI
	require.NotNil(t, kit)
	assert.Same(t, host, kit.Host)
	assert.Same(t, kit, buildOne("tui").TUI)
}
