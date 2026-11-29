package upgrade

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
)

// repoRoot is this repo's root, from this package's directory.
const repoRoot = "../../.."

// The modules upgrade-build derives for slop-bot from the repo itself are
// the ones its Dockerfiles build it with (`go work init`), and SlopBot's
// layout names a real main package and version variable.
func TestSlopBotsModulesAreTheOnesItsDockerfileBuildsWith(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b := &Builder{runner: execx.Exec{}, env: os.Environ(), layout: SlopBot(), logger: slog.New(slog.DiscardHandler)}
	var err error
	b.goBin, err = b.runner.LookPath("go")
	require.NoError(t, err)
	root, err := filepath.Abs(repoRoot)
	require.NoError(t, err)

	work, err := b.readWork(ctx, root)
	require.NoError(t, err)
	uses := map[string]bool{}
	for _, u := range work.Use {
		uses[strings.TrimPrefix(u.DiskPath, "./")] = true
	}
	have := []string{"slop-bot"}
	for {
		needed, err := b.requiredModules(ctx, root, have, uses)
		require.NoError(t, err)
		if strings.Join(needed, " ") == strings.Join(have, " ") {
			break
		}
		have = needed
	}

	dockerfile, err := os.ReadFile(filepath.Join(root, "slop-bot", "tier1", "Dockerfile"))
	require.NoError(t, err)
	m := regexp.MustCompile(`go work init((?: \./[\w/-]+)+)`).FindSubmatch(dockerfile)
	require.NotNil(t, m, "tier1's Dockerfile has a go work init")
	assert.Equal(t, strings.Fields(strings.ReplaceAll(string(m[1]), "./", "")), have)

	mod, err := b.readMod(ctx, filepath.Join(root, "slop-bot", "go.mod"))
	require.NoError(t, err)
	assert.Equal(t, mod.Module.Path+"/internal/version.value", SlopBot().VersionVar)
	assert.FileExists(t, filepath.Join(root, "slop-bot", "internal", "version", "version.go"))
	assert.DirExists(t, filepath.Join(root, "slop-bot", filepath.FromSlash(SlopBot().Main)))
}
