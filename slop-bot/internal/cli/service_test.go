package cli

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/lowaa/slop-factory/slop-bot/internal/paths"

	servicekit "github.com/lowaa/go-service-kit"
	"github.com/lowaa/go-service-kit/servicekittest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/platform"
	"github.com/lowaa/slop-factory/slop-bot/internal/service/servicetest"
	"github.com/lowaa/slop-factory/slop-bot/internal/testexec"
)

// newServiceHarness is the CLI harness with a fake service runner, so no
// test reaches the real systemd.
func newServiceHarness(t *testing.T) (*harness, *servicekittest.Runner) {
	t.Helper()
	h := newHarness(t)
	runner := servicetest.NewHealthyRunner(platform.Linux, h.deps.Env.UID)
	h.deps.ServiceRunner = runner
	binary := standInBinary(t, filepath.Join(h.home, "bin", "slop-bot"))
	h.deps.FindBinary = func() (string, error) { return binary, nil }
	lookup := h.deps.Env.Lookup
	h.deps.Env.Lookup = func(k string) (string, bool) {
		if k == "PATH" {
			return "/usr/local/bin:/usr/bin", true
		}
		return lookup(k)
	}
	return h, runner
}

func standInBinary(t *testing.T, path string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	testexec.WriteScript(t, path, "#!/bin/sh\n")
	return path
}

func TestServiceInstallPrintsTheUnitAndItsEnvironment(t *testing.T) {
	t.Parallel()
	h, runner := newServiceHarness(t)
	runner.Answer("loginctl show-user "+strconv.Itoa(h.deps.Env.UID)+" -p Linger", &servicekit.Result{Stdout: "Linger=no\n"})

	require.Equal(t, 0, h.run(t, "service", "install"), h.err.String())
	out := h.out.String()
	unit := filepath.Join(h.home, ".config", "systemd", "user", "slop-bot.service")
	assert.FileExists(t, unit)
	assert.Contains(t, out, "installed the slop-bot service: "+unit)
	assert.Contains(t, out, "it runs: "+filepath.Join(h.home, "bin", "slop-bot")+" daemon\n")
	assert.Contains(t, out, "slop-bot health")
	assert.Contains(t, out, "XDG_CONFIG_HOME="+filepath.Join(h.home, ".config"))
	assert.Contains(t, out, "default ($XDG_CONFIG_HOME unset)")
	assert.Contains(t, out, "PATH=/usr/local/bin:/usr/bin")
	assert.Contains(t, out, "loginctl enable-linger")
	// The harness's runtime dir isn't /run/user/<uid>, which the service
	// would use.
	assert.Contains(t, out, "warning: your runtime dir is")
}

func TestServiceInstallTakesABinaryOverride(t *testing.T) {
	t.Parallel()
	h, _ := newServiceHarness(t)
	other := standInBinary(t, filepath.Join(h.home, "opt", "slop-bot"))
	require.Equal(t, 0, h.run(t, "service", "install", "--binary", other), h.err.String())
	assert.Contains(t, h.out.String(), "it runs: "+other+" daemon\n")
}

func TestServiceInstallRunsTheDaemonWithTheGivenConfig(t *testing.T) {
	t.Parallel()
	h, _ := newServiceHarness(t)
	cfg := filepath.Join(h.home, "my.yaml")
	require.NoError(t, os.WriteFile(cfg, []byte("{}\n"), 0o600))
	require.Equal(t, 0, h.run(t, "--config", cfg, "service", "install"), h.err.String())
	assert.Contains(t, h.out.String(), "daemon --config "+cfg+"\n")
}

func TestServiceInstallRefusesAMissingConfig(t *testing.T) {
	t.Parallel()
	h, runner := newServiceHarness(t)
	assert.Equal(t, 1, h.run(t, "--config", filepath.Join(h.home, "nope.yaml"), "service", "install"))
	assert.Contains(t, h.err.String(), "nope.yaml")
	assert.Empty(t, runner.Calls())
}

func TestServiceStartBeforeInstallSaysToInstall(t *testing.T) {
	t.Parallel()
	h, runner := newServiceHarness(t)
	assert.Equal(t, 1, h.run(t, "service", "start"))
	assert.Contains(t, h.err.String(), "slop-bot service install")
	assert.Empty(t, runner.Calls())
}

func TestServiceUninstallWhenNotInstalledIsNotAnError(t *testing.T) {
	t.Parallel()
	h, _ := newServiceHarness(t)
	require.Equal(t, 0, h.run(t, "service", "uninstall"))
	assert.Contains(t, h.out.String(), "isn't installed")
}

func TestServiceRoundTrip(t *testing.T) {
	t.Parallel()
	h, runner := newServiceHarness(t)
	require.Equal(t, 0, h.run(t, "service", "install"), h.err.String())
	runner.Answer("systemctl --user is-active slop-bot.service", &servicekit.Result{Stdout: "active\n"})
	runner.Answer("systemctl --user is-enabled slop-bot.service", &servicekit.Result{Stdout: "enabled\n"})

	require.Equal(t, 0, h.run(t, "service", "status"), h.err.String())
	assert.Regexp(t, `installed\s+yes`, h.out.String())
	assert.Regexp(t, `running\s+yes \(active\)`, h.out.String())

	runner.Reset()
	require.Equal(t, 0, h.run(t, "service", "stop"), h.err.String())
	require.Equal(t, 0, h.run(t, "service", "start"), h.err.String())
	require.Equal(t, 0, h.run(t, "service", "restart"), h.err.String())
	require.Equal(t, 0, h.run(t, "service", "uninstall"), h.err.String())
	assert.Equal(t, []string{
		"systemctl --user stop slop-bot.service",
		"systemctl --user start slop-bot.service",
		"systemctl --user restart slop-bot.service",
		"systemctl --user disable --now slop-bot.service",
		"systemctl --user daemon-reload",
	}, runner.Calls())
	assert.Contains(t, h.out.String(), "uninstalled the slop-bot service")
}

// watchedRunner tells onRun each command line as it runs, for a test to look
// at what else is so at that moment.
type watchedRunner struct {
	servicekit.Runner
	onRun func(cmdline string)
}

func (r *watchedRunner) Run(ctx context.Context, name string, args ...string) (*servicekit.Result, error) {
	r.onRun(strings.Join(append([]string{name}, args...), " "))
	return r.Runner.Run(ctx, name, args...)
}

// A stop or an uninstall has the daemon end the agents' sessions as it
// stops (paths.StopEndsAgents); a restart leaves them running for the next
// daemon. The marker lasts only as long as the stop.
func TestServiceStopTellsTheDaemonToEndTheAgents(t *testing.T) {
	t.Parallel()
	h, runner := newServiceHarness(t)
	require.Equal(t, 0, h.run(t, "service", "install"), h.err.String())
	shell, err := paths.Resolve(h.deps.Env)
	require.NoError(t, err)
	// The service's runtime dir is logind's, not this shell's: the marker
	// goes where its daemon looks.
	p := servicePaths(h)
	require.NotEqual(t, shell.StopEndsAgents(), p.StopEndsAgents())
	require.NoError(t, os.MkdirAll(p.Runtime.Path, 0o700), "the service's daemon runs there")
	marked := map[string]bool{}
	h.deps.ServiceRunner = &watchedRunner{Runner: runner, onRun: func(cmdline string) {
		_, err := os.Stat(p.StopEndsAgents())
		marked[cmdline] = err == nil
	}}
	for _, action := range []string{"stop", "restart", "uninstall"} {
		require.Equal(t, 0, h.run(t, "service", action), h.err.String())
		assert.NoFileExists(t, p.StopEndsAgents(), "after %s", action)
	}
	assert.True(t, marked["systemctl --user stop slop-bot.service"])
	assert.False(t, marked["systemctl --user restart slop-bot.service"])
	assert.True(t, marked["systemctl --user disable --now slop-bot.service"])
}

// servicePaths are the installed service's: its runtime dir is logind's.
func servicePaths(h *harness) *paths.Paths {
	return &paths.Paths{Runtime: paths.Dir{Path: filepath.Join(h.deps.Env.RunUser, strconv.Itoa(h.deps.Env.UID), paths.App)}}
}

// A stop that can't tell the daemon to end its agents isn't run: it would
// leave them running unasked.
func TestServiceStopThatCantEndTheAgentsDoesntStop(t *testing.T) {
	t.Parallel()
	h, runner := newServiceHarness(t)
	require.Equal(t, 0, h.run(t, "service", "install"), h.err.String())
	p := servicePaths(h)
	require.NoError(t, os.MkdirAll(p.Runtime.Path, 0o700))
	require.NoError(t, os.Chmod(p.Runtime.Path, 0o500))
	t.Cleanup(func() { _ = os.Chmod(p.Runtime.Path, 0o700) })
	runner.Reset()
	assert.NotEqual(t, 0, h.run(t, "service", "stop"))
	assert.Contains(t, h.err.String(), "telling the daemon to end its agents")
	assert.NotContains(t, runner.Calls(), "systemctl --user stop slop-bot.service")
}
