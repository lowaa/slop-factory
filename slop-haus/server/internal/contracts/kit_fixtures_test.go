package contracts

// go-server-kit's fixtures are a contract with clients in other languages
// too: the agent workspace scripts, the supervisor, js-components/router and
// js-components/privacy's legal tables test against the same cases the kit's
// own tests run. Those suites can't
// read the Go module cache, so they read the copies under testdata/go-server-kit
// at the repo root, and TestKitFixtureCopies fails when a kit upgrade changes
// one. `go test ./internal/contracts -run TestKitFixtureCopies -update`
// rewrites them.

import (
	"encoding/json"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

const kitModule = "github.com/lowaa/go-server-kit"

var updateKitCopies = flag.Bool("update", false, "rewrite testdata/go-server-kit from the kit module this server resolves")

// kitCopied are the kit files other suites read, by their path in the module.
// The copy keeps the same path under kitCopiesDir.
var kitCopied = []string{
	"auth/login/testdata/local_redirect_cases.json",
	"llmusage/fixtures/bash_commands.json",
	"llmusage/fixtures/record_labels.json",
	"llmusage/pricing/aliases.go",
	"privacy/inventory/testdata/cookie_table.golden.md",
	"privacy/inventory/testdata/data_flow.golden.md",
	"privacy/inventory/testdata/retention.golden.md",
	"privacy/inventory/testdata/sub_processors.golden.md",
}

// kitCopiesDir is testdata/go-server-kit at the repo root.
func kitCopiesDir() string {
	return filepath.Join(Dir(), "..", "..", "testdata", "go-server-kit")
}

// kitDir is where the go command has the kit's source, at the version go.mod
// (or the workspace) selects. `go mod download` rather than `go list -m`:
// this package imports nothing from the kit, so a run of it alone on a cold
// module cache would find the kit unextracted, and go list only reports a
// directory that is already there.
func kitDir(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("go", "mod", "download", "-json", kitModule).Output()
	require.NoError(t, err, "go mod download %s", kitModule)
	var mod struct{ Dir, Version string }
	require.NoError(t, json.Unmarshal(out, &mod))
	require.NotEmpty(t, mod.Dir, "%s %s has no source directory: is it downloaded?", kitModule, mod.Version)
	return mod.Dir
}

func TestKitFixtureCopies(t *testing.T) {
	dir := kitDir(t)
	for _, rel := range kitCopied {
		want, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		require.NoError(t, err)
		copyPath := filepath.Join(kitCopiesDir(), filepath.FromSlash(rel))
		if *updateKitCopies {
			// Committed source other suites' images read, so world-readable.
			require.NoError(t, os.MkdirAll(filepath.Dir(copyPath), 0o755)) // #nosec G301 -- committed testdata
			require.NoError(t, os.WriteFile(copyPath, want, 0o644))        // #nosec G306 -- committed testdata
			continue
		}
		got, err := os.ReadFile(copyPath) // #nosec G304 -- a fixed list of paths under the repo's testdata
		require.NoError(t, err, "no copy of %s: run go test ./internal/contracts -run TestKitFixtureCopies -update", rel)
		require.Equal(t, string(want), string(got), "testdata/go-server-kit/%s differs from the kit's: run go test ./internal/contracts -run TestKitFixtureCopies -update", rel)
	}
}
