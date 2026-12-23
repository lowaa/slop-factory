package service_test

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lowaa/go-service-kit/servicekittest"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/platform"
	"github.com/lowaa/slop-factory/slop-bot/internal/service"
	"github.com/lowaa/slop-factory/slop-bot/internal/service/servicetest"
	"github.com/lowaa/slop-factory/slop-bot/internal/testexec"
)

const testUID = 1000

// awkwardHome has the characters the unit and plist must escape in a path:
// a space (word splitting), % (systemd specifiers), $ (left literal in the
// executable path) and & < > (XML). systemd refuses quotes and backslashes
// in an executable path outright, so those go in awkwardPATH, through the
// quoted Environment= values.
const awkwardHome = `a b%h$x&<>`

const awkwardPATH = `:/opt/q"x\y/bin:relative:/usr/bin`

// fixture is a Manager over a temp home and a fake runner. Everything it
// writes is under root.
type fixture struct {
	root, home string
	runner     *servicekittest.Runner
	opts       *service.Options
	mgr        *service.Manager
}

type fixtureOpts struct {
	goos     platform.OS
	homeName string
	// vars are extra environment variables; XDG ones are relative to home
	// when they start with "~/".
	vars map[string]string
	// binary replaces the default binary path; "~/" is the home. An
	// absolute binary is created as an executable stand-in.
	binary string
	// extraPATH is appended to the default install-time PATH.
	extraPATH string
	// configFile is passed as Options.ConfigFile.
	configFile string
}

func newFixture(t *testing.T, fo *fixtureOpts) *fixture {
	t.Helper()
	root := t.TempDir()
	name := fo.homeName
	if name == "" {
		name = "ada"
	}
	home := filepath.Join(root, name)
	require.NoError(t, os.MkdirAll(home, 0o700))
	vars := map[string]string{}
	switch fo.goos {
	case "darwin":
		// Fixed and short: a Mac's own temp dir is long enough that a
		// runtime dir under it would break the socket length limit.
		vars["TMPDIR"] = "/tmp/sbt"
	default:
		vars["XDG_RUNTIME_DIR"] = "/run/user/1000"
	}
	for k, v := range fo.vars {
		if rest, ok := strings.CutPrefix(v, "~/"); ok {
			v = filepath.Join(home, rest)
		}
		vars[k] = v
	}
	p, err := paths.Resolve(&paths.Env{
		Lookup: func(k string) (string, bool) { v, ok := vars[k]; return v, ok },
		Home:   home, UID: testUID, OS: fo.goos,
	})
	require.NoError(t, err)
	binary := filepath.Join(home, "go", "bin", "slop-bot")
	if rest, ok := strings.CutPrefix(fo.binary, "~/"); ok {
		binary = filepath.Join(home, rest)
	} else if fo.binary != "" {
		binary = fo.binary
	}
	if filepath.IsAbs(binary) {
		require.NoError(t, os.MkdirAll(filepath.Dir(binary), 0o700))
		testexec.WriteScript(t, binary, "#!/bin/sh\n")
	}
	pathVar := strings.Join([]string{
		filepath.Join(home, ".local", "bin"), filepath.Join(home, "go", "bin"),
		"/usr/local/bin", "/usr/bin", "/bin",
	}, ":") + fo.extraPATH
	f := &fixture{root: root, home: home, runner: servicetest.NewHealthyRunner(fo.goos, testUID)}
	f.opts = &service.Options{
		Paths: p, Home: home, UID: testUID, OS: fo.goos,
		Binary: binary, PATH: pathVar, ConfigFile: fo.configFile,
		Runner: f.runner, Logger: slog.New(slog.DiscardHandler),
	}
	f.mgr, err = service.New(f.opts)
	require.NoError(t, err)
	return f
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path) // #nosec G304 -- a path under the test's temp dir
	require.NoError(t, err)
	return string(b)
}
