package service_test

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/platform"
	"github.com/lowaa/slop-factory/slop-bot/internal/service"
)

// oldInstalls are the units and plists slop-bot wrote before it used
// go-service-kit. Machines have them until the next install.
var oldInstalls = []struct {
	name                string
	goos                platform.OS
	homeName, extraPATH string
}{
	{"systemd", platform.Linux, "", ""},
	{"systemd_awkward", platform.Linux, awkwardHome, awkwardPATH},
	{"launchd", platform.Darwin, "", ""},
	{"launchd_awkward", platform.Darwin, awkwardHome, awkwardPATH},
}

// eachOldInstall runs test on a manager over each old installed file, whose
// content is old.
func eachOldInstall(t *testing.T, test func(t *testing.T, f *fixture, old string)) {
	t.Helper()
	for _, tc := range oldInstalls {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, &fixtureOpts{goos: tc.goos, homeName: tc.homeName, extraPATH: tc.extraPATH})
			homes := "/home/"
			if tc.goos == platform.Darwin {
				homes = "/Users/"
			}
			old := strings.ReplaceAll(readFile(t, filepath.Join("testdata", "before_servicekit", tc.name+".golden")),
				homes, f.root+"/")
			require.NoError(t, os.MkdirAll(filepath.Dir(f.mgr.UnitPath()), 0o700))
			require.NoError(t, os.WriteFile(f.mgr.UnitPath(), []byte(old), 0o600))
			test(t, f, old)
		})
	}
}

func TestAnOldInstallIsReadAndControlled(t *testing.T) {
	t.Parallel()
	eachOldInstall(t, func(t *testing.T, f *fixture, _ string) {
		ctx := context.Background()
		st, err := f.mgr.Status(ctx)
		require.NoError(t, err)
		assert.True(t, st.Installed)
		bin, err := f.mgr.InstalledBinary()
		require.NoError(t, err)
		assert.Equal(t, f.opts.Binary, bin)
		svc, err := service.ServicePaths(f.mgr)
		require.NoError(t, err)
		assert.Empty(t, service.Mismatches(f.opts.Paths, svc))
		env, err := f.mgr.ServiceEnv()
		require.NoError(t, err)
		path, _ := env.Lookup("PATH")
		assert.Equal(t, service.ServicePATH(f.opts.PATH), path)

		require.NoError(t, f.mgr.Restart(ctx))
		require.NoError(t, f.mgr.Stop(ctx))
		require.NoError(t, f.mgr.Uninstall(ctx))
		assert.NoFileExists(t, f.mgr.UnitPath())
	})
}

// A reinstall replaces the file in place, and the service runs as it did:
// only the comments, and how a time is spelt, change.
func TestAReinstallKeepsEverySettingOfAnOldInstall(t *testing.T) {
	t.Parallel()
	comments := regexp.MustCompile(`(?m)^#.*\n|(?s)<!--.*?-->\n`)
	settings := func(file string) string {
		return strings.ReplaceAll(comments.ReplaceAllString(file, ""), "RestartSec=5000ms", "RestartSec=5s")
	}
	eachOldInstall(t, func(t *testing.T, f *fixture, old string) {
		_, err := f.mgr.Install(context.Background())
		require.NoError(t, err)
		now := readFile(t, f.mgr.UnitPath())
		assert.NotEqual(t, old, now)
		assert.Equal(t, settings(old), settings(now))
	})
}
