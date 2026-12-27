package worktree

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDescribeSaysWhereTheWorkStands(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("1", []string{"a"}, "a")[0]
	f.commit(wt.Path, "one", "first change")
	f.commit(wt.Path, "two", "second change")
	f.write(wt.Path, "README", "edited\n")
	f.write(wt.Path, "new", "untracked\n")

	d, err := f.m.Describe(context.Background(), wt)
	require.NoError(t, err)
	assert.Equal(t, "slop-bot/t1/work", d.Branch)
	assert.Equal(t, "origin/main", d.Base)
	require.Len(t, d.Ahead, 2)
	assert.Contains(t, d.Ahead[0], "second change", "newest first")
	assert.Contains(t, d.Ahead[1], "first change")
	assert.Equal(t, 2, d.AheadCount)
	assert.Equal(t, []string{" M README", "?? new"}, d.Changes)
	assert.Equal(t, 2, d.ChangeCount)
}

func TestDescribeCapsWhatItLists(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("1", []string{"a"}, "a")[0]
	for i := range describeLimit + 3 {
		f.write(wt.Path, fmt.Sprintf("f%02d", i), "x\n")
	}
	d, err := f.m.Describe(context.Background(), wt)
	require.NoError(t, err)
	assert.Len(t, d.Changes, describeLimit)
	assert.Equal(t, describeLimit+3, d.ChangeCount)
	assert.Empty(t, d.Ahead)
}

// A worktree whose repo has left the lookup has no RepoPath: its base is
// still its own repo's, never that of the repo the process runs in, whose
// default branch this one's isn't named after.
func TestDescribeWithoutTheReposPath(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	repo := f.repos["a"]
	f.run(repo, "push", "-q", "origin", "main:describe-trunk")
	f.run(repo, "remote", "set-head", "origin", "describe-trunk")
	wt := f.create("1", []string{"a"}, "a")[0]
	f.commit(wt.Path, "one", "first change")
	wt.RepoPath = ""

	d, err := f.m.Describe(context.Background(), wt)
	require.NoError(t, err)
	assert.Equal(t, "origin/describe-trunk", d.Base)
	assert.Equal(t, 1, d.AheadCount)
}

// A repo with no origin has nothing to count commits ahead of.
func TestDescribeWithoutADefaultBranch(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	repo := filepath.Join(f.root, "repos", "local")
	f.run(f.root, "init", "-q", repo)
	f.commit(repo, "README", "init")
	f.repos["local"] = repo
	wt := f.create("1", []string{"local"}, "local")[0]
	f.commit(wt.Path, "one", "work")

	d, err := f.m.Describe(context.Background(), wt)
	require.NoError(t, err)
	require.NoError(t, d.BaseErr)
	assert.Empty(t, d.Base)
	assert.Empty(t, d.Ahead)
	assert.Equal(t, "slop-bot/t1/work", d.Branch)
}

// A default branch that can't be read isn't one the repo lacks: the commits
// are unknown, and the rest is still told.
func TestDescribeSaysWhyTheDefaultBranchCannotBeRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("1", []string{"a"}, "a")[0]
	f.commit(wt.Path, "one", "work")
	f.run(f.repos["a"], "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/gone")

	d, err := f.m.Describe(context.Background(), wt)
	require.NoError(t, err)
	require.ErrorIs(t, d.BaseErr, ErrNoDefaultBranch)
	assert.Empty(t, d.Base)
	assert.Equal(t, "slop-bot/t1/work", d.Branch)
}

// A detached worktree is on no branch.
func TestCurrentBranchIsEmptyWhenDetached(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("1", []string{"a"}, "a")[0]
	f.run(wt.Path, "switch", "-q", "--detach")
	branch, err := f.m.CurrentBranch(context.Background(), wt)
	require.NoError(t, err)
	assert.Empty(t, branch)
}
