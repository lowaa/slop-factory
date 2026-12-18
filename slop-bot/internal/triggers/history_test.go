package triggers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx/gitxtest"
)

func TestDefaultBranchHistoryCountsFirstParentDiffs(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := GitHistory{Git: gitxtest.New(t)}
	repo := &config.Repo{Path: t.TempDir()}
	remote := t.TempDir()
	run := func(dir string, args ...string) string {
		t.Helper()
		out, err := h.Git.Run(ctx, dir, args...)
		require.NoError(t, err)
		return strings.TrimSpace(out)
	}
	run(remote, "init", "-b", "trunk")
	run(remote, "commit", "--allow-empty", "-m", "baseline")
	run(repo.Path, "clone", remote, ".")
	base, err := h.Head(ctx, repo)
	require.NoError(t, err)
	run(remote, "checkout", "-b", "topic")
	write := func(body, subject string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(remote, "file"), []byte(body), 0o600))
		run(remote, "add", "file")
		run(remote, "commit", "-m", subject)
	}
	write("old\n", "start")
	write("a\nb\n", "finish")
	run(remote, "checkout", "trunk")
	run(remote, "merge", "--no-ff", "topic", "-m", "Merge pull request #12 from owner/slop-bot/t9/work")
	write("a\nc\nd\n", "squash (#14)")
	write("a\nc\n", "direct")
	head, err := h.Head(ctx, repo)
	require.NoError(t, err)
	assert.NotEqual(t, base, head)
	assert.Equal(t, base, run(repo.Path, "rev-parse", "HEAD"))
	changes, err := h.Changes(ctx, repo, base, head)
	require.NoError(t, err)
	assert.Equal(t, []Change{{Lines: 1}, {Lines: 3, PR: 14}, {Lines: 2, PR: 12, Branch: "slop-bot/t9/work", Merge: true}}, changes)
	empty, err := h.Changes(ctx, repo, head, head)
	require.NoError(t, err)
	assert.Empty(t, empty)
	_, err = h.Changes(ctx, repo, head, base)
	require.ErrorContains(t, err, "first-parent")
	_, err = h.Changes(ctx, repo, "--bad", head)
	require.ErrorContains(t, err, "revision")
	_, err = h.Head(ctx, &config.Repo{Path: t.TempDir()})
	require.Error(t, err)
}
