package service_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/platform"
	"github.com/lowaa/slop-factory/slop-bot/internal/service"
)

func TestSystemdRestart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &fixtureOpts{goos: "linux"})
	ctx := context.Background()
	require.ErrorIs(t, f.mgr.Restart(ctx), service.ErrNotInstalled)
	assert.Empty(t, f.runner.Calls(), "nothing to restart, so nothing asked")

	_, err := f.mgr.Install(ctx)
	require.NoError(t, err)
	f.runner.Reset()
	require.NoError(t, f.mgr.Restart(ctx))
	assert.Equal(t, []string{"systemctl --user restart slop-bot.service"}, f.runner.Calls())
}

func TestSystemdRestartReportsAFailingSystemctl(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &fixtureOpts{goos: "linux"})
	ctx := context.Background()
	_, err := f.mgr.Install(ctx)
	require.NoError(t, err)
	f.runner.Answer("systemctl --user restart slop-bot.service", &execx.Result{ExitCode: 1, Stderr: "Job failed"})
	assert.ErrorContains(t, f.mgr.Restart(ctx), "Job failed")
}

// A loaded job is killed and started again; kickstart without -k would
// leave a running one as it is.
func TestLaunchdRestart(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		printed *execx.Result
		want    []string
	}{
		{"loaded", loadedRunning, []string{printCmd, "launchctl kickstart -k gui/1000/dev.slop-bot.daemon"}},
		{"not loaded", notLoaded, []string{printCmd, "launchctl bootstrap gui/1000 PLIST"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, &fixtureOpts{goos: "darwin"})
			ctx := context.Background()
			require.ErrorIs(t, f.mgr.Restart(ctx), service.ErrNotInstalled)
			_, err := f.mgr.Install(ctx)
			require.NoError(t, err)
			f.runner.Answer(printCmd, tc.printed)
			f.runner.Reset()
			require.NoError(t, f.mgr.Restart(ctx))
			assert.Equal(t, withPlist(tc.want, f.mgr.UnitPath()), f.runner.Calls())
		})
	}
}

// The binary is read back as it was written, through systemd's quoting and
// %-escapes and the plist's XML escapes.
func TestServiceBinaryReadsBackWhatInstallWrote(t *testing.T) {
	t.Parallel()
	for _, goos := range []platform.OS{platform.Linux, platform.Darwin} {
		t.Run(string(goos), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, &fixtureOpts{goos: goos, homeName: awkwardHome, binary: "~/b in/100%$x&<>/slop-bot"})
			_, err := service.ServicePaths(f.mgr)
			require.ErrorIs(t, err, service.ErrNotInstalled)
			_, err = f.mgr.ServiceBinary()
			require.ErrorIs(t, err, service.ErrNotInstalled)

			_, err = f.mgr.Install(context.Background())
			require.NoError(t, err)
			got, err := f.mgr.ServiceBinary()
			require.NoError(t, err)
			assert.Equal(t, filepath.Join(f.home, "b in", "100%$x&<>", "slop-bot"), got)
			assert.FileExists(t, got)
		})
	}
}

func TestServiceBinaryRefusesAUnitWithoutOne(t *testing.T) {
	t.Parallel()
	for goos, unit := range map[platform.OS]string{
		platform.Linux:  "[Service]\nExecStart=/bin/slop-bot daemon\n",
		platform.Darwin: "<plist><dict><key>Label</key><string>x</string></dict></plist>",
	} {
		f := newFixture(t, &fixtureOpts{goos: goos})
		require.NoError(t, os.MkdirAll(filepath.Dir(f.mgr.UnitPath()), 0o700))
		require.NoError(t, os.WriteFile(f.mgr.UnitPath(), []byte(unit), 0o600))
		_, err := f.mgr.ServiceBinary()
		assert.Error(t, err, goos)
	}
}
