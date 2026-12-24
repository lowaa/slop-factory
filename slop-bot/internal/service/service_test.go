package service_test

import (
	"context"
	"log/slog"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	servicekit "github.com/lowaa/go-service-kit"
	"github.com/lowaa/go-service-kit/servicekittest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/daemon"
	"github.com/lowaa/slop-factory/slop-bot/internal/platform"
	"github.com/lowaa/slop-factory/slop-bot/internal/service"
	"github.com/lowaa/slop-factory/slop-bot/internal/shutdown"
)

func TestNewRefusesAnUnsupportedOS(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &fixtureOpts{goos: "linux"})
	opts := *f.opts
	opts.OS = "windows"
	m, err := service.New(&opts)
	require.ErrorIs(t, err, servicekit.ErrUnsupported)
	assert.Nil(t, m)
}

func TestNewNeedsItsDependencies(t *testing.T) {
	t.Parallel()
	_, err := service.New(&service.Options{OS: "linux", Runner: servicekittest.NewRunner(), Logger: slog.New(slog.DiscardHandler)})
	require.Error(t, err)
}

// The service manager's kill comes only after the daemon's worst-case stop
// (its drain, the drain's grace and the exit wait), as the installed unit
// and plist say it, so a daemon still closing its stores isn't killed.
func TestTheServiceOutwaitsTheDaemonsWholeStop(t *testing.T) {
	t.Parallel()
	assert.Greater(t, service.StopTimeout, shutdown.Worst)
	assert.Equal(t, daemon.StopTimeout, shutdown.Drain, "the daemon's drain is the budget's")
	for goos, setting := range map[platform.OS]*regexp.Regexp{
		platform.Linux:  regexp.MustCompile(`(?m)^TimeoutStopSec=(\d+)s$`),
		platform.Darwin: regexp.MustCompile(`<key>ExitTimeOut</key>\s*<integer>(\d+)</integer>`),
	} {
		f := newFixture(t, &fixtureOpts{goos: goos})
		_, err := f.mgr.Install(context.Background())
		require.NoError(t, err)
		m := setting.FindStringSubmatch(readFile(t, f.mgr.UnitPath()))
		require.Len(t, m, 2, "%s: the stop timeout is set", goos)
		secs, err := strconv.Atoi(m[1])
		require.NoError(t, err)
		assert.Greater(t, time.Duration(secs)*time.Second, shutdown.Worst, "%s", goos)
	}
}

func TestInstallReportsWhatItWrote(t *testing.T) {
	t.Parallel()
	xdg := []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"}
	for goos, want := range map[platform.OS]struct {
		env    []string
		linger servicekit.Linger
	}{
		// systemd sets XDG_RUNTIME_DIR itself.
		platform.Linux:  {append(xdg[:4:4], "PATH"), servicekit.LingerOff},
		platform.Darwin: {append(xdg[:4:4], "XDG_RUNTIME_DIR", "PATH"), servicekit.LingerNotApplicable},
	} {
		t.Run(string(goos), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, &fixtureOpts{goos: goos, configFile: "/etc/sb/my.yaml"})
			f.runner.Answer("loginctl show-user 1000 -p Linger", &servicekit.Result{Stdout: "Linger=no\n"})
			res, err := f.mgr.Install(context.Background())
			require.NoError(t, err)
			names := make([]string, 0, len(res.Env))
			for _, e := range res.Env {
				names = append(names, e.Name)
			}
			assert.Equal(t, want.env, names)
			assert.Equal(t, want.linger, res.Linger)
			assert.Equal(t, f.mgr.UnitPath(), res.UnitPath)
			assert.FileExists(t, res.UnitPath)
			assert.Equal(t, f.opts.Binary, res.Binary)
			assert.Equal(t, []string{"daemon", "--config", "/etc/sb/my.yaml"}, res.Args)
			assert.Empty(t, res.Warnings)
		})
	}
}

func TestInstallCleansPATH(t *testing.T) {
	t.Parallel()
	const extra = "::.:bin:/usr/bin/:/opt/x"
	f := newFixture(t, &fixtureOpts{goos: "linux", extraPATH: extra})
	res, err := f.mgr.Install(context.Background())
	require.NoError(t, err)
	want := strings.TrimSuffix(f.opts.PATH, extra) + ":/opt/x"
	assert.Equal(t, servicekit.EnvVar{Name: "PATH", Value: want}, res.Env[len(res.Env)-1])
	assert.Equal(t, want, service.ServicePATH(f.opts.PATH), "doctor compares with what install writes")
	require.Len(t, res.Warnings, 1)
	assert.Contains(t, res.Warnings[0], `["." "bin"]`)
}

func TestInstallWarnsOfAnEmptyPATH(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &fixtureOpts{goos: "linux"})
	opts := *f.opts
	opts.PATH = ""
	m, err := service.New(&opts)
	require.NoError(t, err)
	res, err := m.Install(context.Background())
	require.NoError(t, err)
	require.Len(t, res.Warnings, 1)
	assert.Contains(t, res.Warnings[0], "PATH is empty")
	assert.NotContains(t, readFile(t, m.UnitPath()), "PATH=")
}

func TestSystemdInstallWarnsWhenTheCLIsRuntimeDirIsNotTheServices(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &fixtureOpts{goos: "linux", vars: map[string]string{"XDG_RUNTIME_DIR": "/tmp/elsewhere"}})
	assert.Equal(t, "/run/user/1000/slop-bot", f.mgr.ExpectedRuntimeDir())
	res, err := f.mgr.Install(context.Background())
	require.NoError(t, err)
	require.Len(t, res.Warnings, 1)
	assert.Contains(t, res.Warnings[0], "/run/user/1000/slop-bot")
}

func TestLaunchdExpectsTheRuntimeDirTheInstallResolved(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &fixtureOpts{goos: platform.Darwin})
	assert.Equal(t, "/tmp/sbt/slop-bot", f.mgr.ExpectedRuntimeDir())
}

func TestInstallRefusesWhatTheServiceCouldntRun(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		opts fixtureOpts
		want string
	}{
		"relative binary":             {fixtureOpts{binary: "slop-bot"}, "absolute"},
		"relative config":             {fixtureOpts{configFile: "my.yaml"}, "config path must be absolute"},
		"control character":           {fixtureOpts{extraPATH: ":/opt/a\nExecStartPre=/bin/evil"}, "control character"},
		"binary path systemd rejects": {fixtureOpts{binary: `~/it's/slop-bot`}, "quote or backslash"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tc.opts.goos = platform.Linux
			f := newFixture(t, &tc.opts)
			_, err := f.mgr.Install(context.Background())
			require.ErrorContains(t, err, tc.want)
			assert.Empty(t, f.runner.Calls())
			assert.NoFileExists(t, f.mgr.UnitPath())
		})
	}
}

// Only an install needs the binary and the shell's environment: the other
// commands are given no binary, and one that a unit couldn't carry mustn't
// keep the user from stopping the service.
func TestAnInstalledServiceIsControlledWithoutABinaryOrAUsablePATH(t *testing.T) {
	t.Parallel()
	for _, goos := range []platform.OS{platform.Linux, platform.Darwin} {
		t.Run(string(goos), func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := newFixture(t, &fixtureOpts{goos: goos})
			_, err := f.mgr.Install(ctx)
			require.NoError(t, err)
			opts := *f.opts
			opts.Binary, opts.PATH = "", "/opt/a\nb"
			m, err := service.New(&opts)
			require.NoError(t, err)

			bin, err := m.InstalledBinary()
			require.NoError(t, err)
			assert.Equal(t, f.opts.Binary, bin)
			require.NoError(t, m.Restart(ctx))
			require.NoError(t, m.Stop(ctx))
			require.NoError(t, m.Uninstall(ctx))
			_, err = os.Stat(m.UnitPath())
			assert.ErrorIs(t, err, os.ErrNotExist)
		})
	}
}
