package service_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/platform"
	"github.com/lowaa/slop-factory/slop-bot/internal/service"
)

const lingerCmd = "loginctl show-user 1000 -p Linger"

func TestSystemdInstallWritesTheUnitAndRestartsIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &fixtureOpts{goos: "linux"})
	f.runner.Answer(lingerCmd, &execx.Result{Stdout: "Linger=no\n"})

	res, err := f.mgr.Install(context.Background())
	require.NoError(t, err)

	want := filepath.Join(f.home, ".config", "systemd", "user", "slop-bot.service")
	assert.Equal(t, want, f.mgr.UnitPath())
	assert.Equal(t, want, res.UnitPath)
	info, err := os.Stat(want)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	assert.Equal(t, []string{
		"systemctl --user show-environment",
		"systemctl --user daemon-reload",
		"systemctl --user enable slop-bot.service",
		"systemctl --user restart slop-bot.service",
		lingerCmd,
	}, f.runner.Calls())
	assert.Equal(t, service.LingerOff, res.Linger)
	assert.Equal(t, f.opts.Binary, res.Binary)
	assert.Equal(t, []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "PATH"},
		envNames(res.Env), "systemd sets XDG_RUNTIME_DIR itself")
	assert.Empty(t, res.Warnings)
}

func TestSystemdInstallUsesTheResolvedConfigHome(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &fixtureOpts{goos: "linux", vars: map[string]string{"XDG_CONFIG_HOME": "~/cfg"}})
	f.runner.Answer("systemctl --user show-environment",
		&execx.Result{Stdout: "HOME=" + f.home + "\nXDG_CONFIG_HOME=" + filepath.Join(f.home, "cfg") + "\n"})
	res, err := f.mgr.Install(context.Background())
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(f.home, "cfg", "systemd", "user", "slop-bot.service"), res.UnitPath)
	assert.Contains(t, res.Env, service.EnvVar{Name: "XDG_CONFIG_HOME", Value: filepath.Join(f.home, "cfg")})
}

func TestSystemdInstallWarnsWhenTheCLIsRuntimeDirIsNotTheServices(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &fixtureOpts{goos: "linux", vars: map[string]string{"XDG_RUNTIME_DIR": "/tmp/elsewhere"}})
	res, err := f.mgr.Install(context.Background())
	require.NoError(t, err)
	require.Len(t, res.Warnings, 1)
	assert.Contains(t, res.Warnings[0], "/run/user/1000/slop-bot")
}

func TestInstallCleansPATH(t *testing.T) {
	t.Parallel()
	const extra = "::.:bin:/usr/bin/:/opt/x"
	f := newFixture(t, &fixtureOpts{goos: "linux", extraPATH: extra})
	res, err := f.mgr.Install(context.Background())
	require.NoError(t, err)
	base := strings.TrimSuffix(f.opts.PATH, extra)
	assert.Equal(t, service.EnvVar{Name: "PATH", Value: base + ":/opt/x"},
		res.Env[len(res.Env)-1], "relative and repeated entries go, order stays")
	require.Len(t, res.Warnings, 1)
	assert.Contains(t, res.Warnings[0], `["." "bin"]`)
}

func TestSystemdInstallRefusesABinaryPathSystemdRejects(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &fixtureOpts{goos: "linux", binary: `~/it's/slop-bot`})
	_, err := f.mgr.Install(context.Background())
	require.ErrorContains(t, err, "quote or backslash")
	assert.Empty(t, f.runner.Calls())
	assert.NoFileExists(t, f.mgr.UnitPath())
}

func TestInstallRefusesARelativeBinary(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &fixtureOpts{goos: "linux", binary: "slop-bot"})
	_, err := f.mgr.Install(context.Background())
	require.ErrorContains(t, err, "absolute")
}

func TestInstallRefusesAControlCharacter(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &fixtureOpts{goos: "linux", extraPATH: ":/opt/a\nExecStartPre=/bin/evil"})
	_, err := f.mgr.Install(context.Background())
	require.ErrorContains(t, err, "control character")
	assert.NoFileExists(t, f.mgr.UnitPath())
}

func TestSystemdInstallReportsAFailingSystemctl(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &fixtureOpts{goos: "linux"})
	f.runner.Answer("systemctl --user daemon-reload",
		&execx.Result{ExitCode: 1, Stderr: "Failed to connect to bus: No medium found\n"})
	_, err := f.mgr.Install(context.Background())
	require.ErrorContains(t, err, "Failed to connect to bus")
	assert.Equal(t, []string{"systemctl --user show-environment", "systemctl --user daemon-reload"}, f.runner.Calls(),
		"nothing after the failure")
}

func TestSystemdCommandsNeedAnInstalledUnit(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &fixtureOpts{goos: "linux"})
	ctx := context.Background()
	for name, op := range map[string]func(context.Context) error{
		"uninstall": f.mgr.Uninstall, "start": f.mgr.Start, "stop": f.mgr.Stop,
	} {
		assert.ErrorIs(t, op(ctx), service.ErrNotInstalled, name)
	}
	assert.Empty(t, f.runner.Calls())
}

func TestSystemdStartStopAndUninstall(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &fixtureOpts{goos: "linux"})
	ctx := context.Background()
	_, err := f.mgr.Install(ctx)
	require.NoError(t, err)

	f.runner.Reset()
	require.NoError(t, f.mgr.Stop(ctx))
	require.NoError(t, f.mgr.Start(ctx))
	require.NoError(t, f.mgr.Uninstall(ctx))
	assert.Equal(t, []string{
		"systemctl --user stop slop-bot.service",
		"systemctl --user start slop-bot.service",
		"systemctl --user disable --now slop-bot.service",
		"systemctl --user daemon-reload",
	}, f.runner.Calls())
	assert.NoFileExists(t, f.mgr.UnitPath())
}

func TestSystemdStatus(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name            string
		install         bool
		active, enabled *execx.Result
		linger          *execx.Result
		want            service.Status
	}{
		{
			name: "running", install: true,
			active:  &execx.Result{Stdout: "active\n"},
			enabled: &execx.Result{Stdout: "enabled\n"},
			linger:  &execx.Result{Stdout: "Linger=yes\n"},
			want:    service.Status{Installed: true, Enabled: true, Running: true, State: "active", Linger: service.LingerOn},
		},
		{
			name: "failed", install: true,
			active:  &execx.Result{Stdout: "failed\n", ExitCode: 3},
			enabled: &execx.Result{Stdout: "enabled\n"},
			linger:  &execx.Result{Stdout: "Linger=no\n"},
			want:    service.Status{Installed: true, Enabled: true, State: "failed", Linger: service.LingerOff},
		},
		{
			name:    "not installed",
			active:  &execx.Result{Stdout: "inactive\n", ExitCode: 3},
			enabled: &execx.Result{Stdout: "not-found\n", ExitCode: 4},
			linger:  &execx.Result{ExitCode: 1, Stderr: "Failed to get user: no such user"},
			want:    service.Status{State: "not installed", Linger: service.LingerUnknown},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, &fixtureOpts{goos: "linux"})
			if tc.install {
				_, err := f.mgr.Install(context.Background())
				require.NoError(t, err)
			}
			f.runner.Answer("systemctl --user is-active slop-bot.service", tc.active)
			f.runner.Answer("systemctl --user is-enabled slop-bot.service", tc.enabled)
			f.runner.Answer(lingerCmd, tc.linger)
			got, err := f.mgr.Status(context.Background())
			require.NoError(t, err)
			tc.want.UnitPath = f.mgr.UnitPath()
			assert.Equal(t, &tc.want, got)
		})
	}
}

func TestSystemdStatusReportsSystemctlItselfFailing(t *testing.T) {
	t.Parallel()
	f := newInstalledFixture(t)
	f.runner.Answer("systemctl --user is-active slop-bot.service",
		&execx.Result{ExitCode: 1, Stderr: "Failed to connect to bus"})
	_, err := f.mgr.Status(context.Background())
	require.ErrorContains(t, err, "Failed to connect to bus")
}

func TestARunnerThatCannotRunIsAnError(t *testing.T) {
	t.Parallel()
	f := newInstalledFixture(t)
	f.runner.Fail("systemctl --user is-active slop-bot.service", errors.New("systemctl: not found"))
	_, err := f.mgr.Status(context.Background())
	require.ErrorContains(t, err, "not found")
}

func TestSystemdStatusOfAnUninstalledUnitAsksSystemctlNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &fixtureOpts{goos: "linux"})
	st, err := f.mgr.Status(context.Background())
	require.NoError(t, err)
	assert.False(t, st.Installed)
	assert.Equal(t, []string{lingerCmd}, f.runner.Calls())
}

func TestSystemdInstallRefusesAConfigHomeTheManagerDoesNotRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &fixtureOpts{goos: "linux", vars: map[string]string{"XDG_CONFIG_HOME": "~/cfg"}})
	// The user manager has no XDG_CONFIG_HOME, so it reads ~/.config.
	f.runner.Answer("systemctl --user show-environment", &execx.Result{Stdout: "HOME=" + f.home + "\n"})
	_, err := f.mgr.Install(context.Background())
	require.ErrorContains(t, err, "import-environment")
	assert.NoFileExists(t, f.mgr.UnitPath())
	assert.Equal(t, []string{"systemctl --user show-environment"}, f.runner.Calls())
}

func TestSystemdInstallRunsTheDaemonWithTheGivenConfig(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &fixtureOpts{goos: "linux", configFile: "/etc/sb/$x %h.yaml"})
	res, err := f.mgr.Install(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []string{"daemon", "--config", "/etc/sb/$x %h.yaml"}, res.Args)
	assert.Contains(t, readFile(t, f.mgr.UnitPath()), `" "daemon" "--config" "/etc/sb/$$x %%h.yaml"`+"\n")
}

func TestInstallRefusesAMissingBinary(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &fixtureOpts{goos: "linux"})
	require.NoError(t, os.Remove(f.opts.Binary))
	_, err := f.mgr.Install(context.Background())
	require.ErrorContains(t, err, "no such file")
	assert.NoFileExists(t, f.mgr.UnitPath())
	assert.Empty(t, f.runner.Calls())
}

func TestInstallRefusesANonExecutableBinary(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &fixtureOpts{goos: "linux"})
	require.NoError(t, os.Chmod(f.opts.Binary, 0o600))
	_, err := f.mgr.Install(context.Background())
	require.ErrorContains(t, err, "isn't an executable file")
}

func newInstalledFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t, &fixtureOpts{goos: "linux"})
	_, err := f.mgr.Install(context.Background())
	require.NoError(t, err)
	f.runner.Reset()
	return f
}

func envNames(env []service.EnvVar) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		out = append(out, e.Name)
	}
	return out
}

// The expected runtime dir is where the daemon will put its socket, so it
// is what the CLI has to resolve too.
func TestSystemdExpectsLogindsRuntimeDirWhateverTheShellSays(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &fixtureOpts{goos: platform.Linux, vars: map[string]string{"XDG_RUNTIME_DIR": "/tmp/elsewhere"}})
	assert.Equal(t, "/run/user/1000/slop-bot", f.mgr.ExpectedRuntimeDir())
}
