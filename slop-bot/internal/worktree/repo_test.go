package worktree

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// answers is a Runner that answers each git query with what it is given,
// whatever the directory.
type answers map[string]string

func (a answers) Run(_ context.Context, _ string, args ...string) (string, error) {
	return a[args[len(args)-1]], nil
}

// A repo named through a symlink is its own top level, however the answer
// spells it: git, or a probe standing in for it, can name the link or the
// directory (on macOS, the temp dir's /var or /private/var).
func TestCheckRepoComparesResolvedPaths(t *testing.T) {
	t.Parallel()
	// Resolved, so the expected path is what CheckRepo reports on a host
	// whose temp dir is itself behind a symlink (macOS: /var is /private/var).
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	repo, link := filepath.Join(root, "repo"), filepath.Join(root, "link")
	require.NoError(t, os.Mkdir(repo, 0o750))
	require.NoError(t, os.Symlink(repo, link))

	for _, top := range []string{link, repo} {
		for _, p := range []string{link, repo} {
			err := CheckRepo(context.Background(), answers{"--is-bare-repository": "false\n", "--show-toplevel": top + "\n"}, p)
			assert.NoError(t, err, "%s, git answering %s", p, top)
		}
	}
	sub := filepath.Join(repo, "sub")
	require.NoError(t, os.Mkdir(sub, 0o750))
	err = CheckRepo(context.Background(), answers{"--is-bare-repository": "false\n", "--show-toplevel": link + "\n"}, sub)
	require.ErrorIs(t, err, ErrNotTopLevel)
	assert.Contains(t, err.Error(), "is inside the repo at "+repo)
}
