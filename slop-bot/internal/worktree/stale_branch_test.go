package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
)

// The t3 case: ticket 3's current work is on slop-bot/t2/part3b (PR #297),
// while an old merged slop-bot/t3/work branch still exists locally from PR
// #97. A present worktree is reused as it stands, and a deleted one is
// recovered on the branch it was actually on, not the stale default name.
func TestCreateKeepsTheRecordedBranchWithAStaleDefaultNameTaken(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("3", []string{"a"}, "a")[0]
	oldHead := f.commit(wt.Path, "old", "old PR work")
	f.review("slop-bot/t3/work", forge.StateMerged, oldHead)

	f.run(wt.Path, "switch", "-q", "-c", "slop-bot/t2/part3b", "origin/main")
	currentHead := f.commit(wt.Path, "current", "current PR work")
	f.review("slop-bot/t2/part3b", forge.StateOpen, currentHead)
	f.write(wt.Path, "scratch", "uncommitted work\n")

	again := f.create("3", []string{"a"}, "a")[0]
	assert.Equal(t, wt.Path, again.Path)
	assert.Equal(t, "slop-bot/t2/part3b", again.Branch)
	assert.FileExists(t, filepath.Join(wt.Path, "scratch"), "reuse must not discard uncommitted work")

	f.forge.asked = nil
	require.NoError(t, os.RemoveAll(wt.Path))
	recovered := f.create("3", []string{"a"}, "a")[0]
	assert.Empty(t, f.forge.asked, "recovering a recorded branch must not ask the forge")
	assert.Equal(t, "slop-bot/t2/part3b", recovered.Branch)
	assert.Equal(t, "slop-bot/t2/part3b", f.run(recovered.Path, "branch", "--show-current"))
	assert.Equal(t, currentHead, f.run(recovered.Path, "rev-parse", "HEAD"))
	assert.Equal(t, oldHead, f.run(recovered.Path, "rev-parse", "slop-bot/t3/work"), "the stale branch is untouched")
}

// With no worktree registration or resume left, Create must not attach to
// the old slop-bot/t3/work branch just because that default name exists.
func TestCreateRefusesAStaleDefaultBranchWhenNoWorktreeRemains(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("3", []string{"a"}, "a")[0]
	oldHead := f.commit(wt.Path, "old", "old PR work")
	f.review("slop-bot/t3/work", forge.StateMerged, oldHead)

	f.run(wt.Path, "switch", "-q", "-c", "slop-bot/t2/part3b", "origin/main")
	currentHead := f.commit(wt.Path, "current", "current PR work")
	f.review("slop-bot/t2/part3b", forge.StateOpen, currentHead)
	require.NoError(t, os.RemoveAll(wt.Path))
	f.run(wt.RepoPath, "worktree", "prune")
	f.names.forget()

	_, err := f.m.Create(context.Background(), "3", []string{"a"}, "a")
	require.ErrorIs(t, err, ErrBranchRefused)
	assert.Contains(t, err.Error(), "slop-bot/t3/work")
	assert.Contains(t, err.Error(), "not on any remote")
	assert.NoDirExists(t, wt.Path)
	assert.Equal(t, oldHead, f.run(wt.RepoPath, "rev-parse", "refs/heads/slop-bot/t3/work"))
	assert.Equal(t, currentHead, f.run(wt.RepoPath, "rev-parse", "refs/heads/slop-bot/t2/part3b"),
		"the ticket's real branch and its commits survive")
}

func TestCreateRefusesAStaleBranchMergedIntoTheDefaultBranch(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("3", []string{"a"}, "a")[0]
	oldHead := f.commit(wt.Path, "old", "old PR work")
	f.review("slop-bot/t3/work", forge.StateMerged, oldHead)
	f.run(f.repos["a"], "merge", "--no-ff", "-q", "-m", "Merge PR #97", "slop-bot/t3/work")
	f.run(f.repos["a"], "push", "-q", "origin", "main")
	f.run(f.repos["a"], "fetch", "-q", "origin")
	require.NoError(t, os.RemoveAll(wt.Path))
	f.run(wt.RepoPath, "worktree", "prune")
	f.names.forget()

	_, err := f.m.Create(context.Background(), "3", []string{"a"}, "a")
	require.ErrorIs(t, err, ErrBranchRefused)
	assert.Contains(t, err.Error(), "slop-bot/t3/work")
	assert.NoDirExists(t, wt.Path)
}

func TestAFailedFirstCheckoutRetriesWithoutAskingTheForge(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("3", []string{"a"}, "a")[0]
	require.NoError(t, os.RemoveAll(wt.Path))
	f.run(wt.RepoPath, "worktree", "prune")
	f.names.forget()
	f.forge.err = errors.New("forge unavailable")

	got := f.create("3", []string{"a"}, "a")[0]
	assert.Equal(t, "slop-bot/t3/work", got.Branch)
	assert.Empty(t, f.forge.asked, "a branch left at the default head needs no forge check")
}

func TestAttachExistingRefusesAMissingBranchEvenWhenOriginHasIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("3", []string{"a"}, "a")[0]
	f.run(wt.Path, "push", "-q", "origin", "slop-bot/t3/work")
	require.NoError(t, os.RemoveAll(wt.Path))
	f.run(wt.RepoPath, "worktree", "prune")
	f.names.forget()
	f.run(wt.RepoPath, "branch", "-D", "slop-bot/t3/work")
	op, err := f.m.op(context.Background(), f.repos["a"])
	require.NoError(t, err)

	err = f.m.attachExisting(context.Background(), op, wt, "slop-bot/t3/work", true)
	require.ErrorIs(t, err, ErrBranchRefused)
	assert.False(t, f.branchExists("a", "slop-bot/t3/work"))
	assert.NoDirExists(t, wt.Path)
}

func TestCreateRefusesAnExistingDefaultBranchWithNoPR(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("3", []string{"a"}, "a")[0]
	head := f.commit(wt.Path, "old", "old local work")
	require.NoError(t, os.RemoveAll(wt.Path))
	f.run(wt.RepoPath, "worktree", "prune")
	f.names.forget()

	_, err := f.m.Create(context.Background(), "3", []string{"a"}, "a")
	require.ErrorIs(t, err, ErrBranchRefused)
	assert.Contains(t, err.Error(), "slop-bot/t3/work")
	assert.Contains(t, err.Error(), "not on any remote")
	assert.NoDirExists(t, wt.Path)
	assert.Equal(t, head, f.run(wt.RepoPath, "rev-parse", "refs/heads/slop-bot/t3/work"))
}

func TestCreateUsesAnUnrecordedBranchWithAnOpenPR(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("3", []string{"a"}, "a")[0]
	head := f.commit(wt.Path, "pr", "work on its open PR")
	f.review("slop-bot/t3/work", forge.StateOpen, head)
	require.NoError(t, os.RemoveAll(wt.Path))
	f.run(wt.RepoPath, "worktree", "prune")
	f.names.forget()

	got := f.create("3", []string{"a"}, "a")[0]
	assert.Equal(t, "slop-bot/t3/work", got.Branch)
	assert.Equal(t, head, f.run(got.Path, "rev-parse", "HEAD"))
}

func TestCreateRefusalSaysWhenAStaleBranchHasNoUnpushedCommits(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("3", []string{"a"}, "a")[0]
	head := f.commit(wt.Path, "old", "old PR work")
	f.run(wt.Path, "push", "-q", "origin", "slop-bot/t3/work")
	f.review("slop-bot/t3/work", forge.StateMerged, head)
	require.NoError(t, os.RemoveAll(wt.Path))
	f.run(wt.RepoPath, "worktree", "prune")
	f.names.forget()

	_, err := f.m.Create(context.Background(), "3", []string{"a"}, "a")
	require.ErrorIs(t, err, ErrBranchRefused)
	assert.Contains(t, err.Error(), "no commits missing from remotes")
}

// The recorded branch was deleted while the worktree was missing: recovery
// must refuse rather than falling back to the stale slop-bot/t3/work branch.
func TestRecoverRefusesWhenTheRecordedBranchIsGone(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("3", []string{"a"}, "a")[0]
	oldHead := f.commit(wt.Path, "old", "old PR work")
	// Even an open PR on the default-named branch must not be taken as the
	// fallback: the deleted worktree's recorded branch is what was lost.
	f.review("slop-bot/t3/work", forge.StateOpen, oldHead)

	f.run(wt.Path, "switch", "-q", "-c", "slop-bot/t3/second", "origin/main")
	f.commit(wt.Path, "second", "second PR work")
	require.NoError(t, os.RemoveAll(wt.Path))
	f.run(wt.RepoPath, "update-ref", "-d", "refs/heads/slop-bot/t3/second")

	_, err := f.m.Create(context.Background(), "3", []string{"a"}, "a")
	require.ErrorIs(t, err, ErrBranchRefused)
	assert.Contains(t, err.Error(), "slop-bot/t3/second")
	assert.NoDirExists(t, wt.Path)
	assert.Equal(t, oldHead, f.run(wt.RepoPath, "rev-parse", "refs/heads/slop-bot/t3/work"),
		"recovery did not fall back to the stale default branch")
	assert.Contains(t, f.run(wt.RepoPath, "worktree", "list"), wt.Path,
		"the registration is left intact so its admin reflog can still recover the deleted branch")
	assert.NoFileExists(t, f.m.resumePath("3", "a"))
}

func TestCreateUsesABranchBehindDefaultWhenTheRepoHasNoForge(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		setup func(f *fixture)
	}{
		{
			name: "forge none",
			setup: func(f *fixture) {
				f.repoForge["a"] = forge.None
			},
		},
		{
			name: "auto forge on an unknown host",
			setup: func(f *fixture) {
				f.forge.noForge = true
			},
		},
		{
			name: "no origin remote",
			setup: func(f *fixture) {
				f.repoForge["a"] = ""
				f.run(f.repos["a"], "remote", "remove", "origin")
			},
		},
		{
			name: "local origin remote",
			setup: func(f *fixture) {
				local := f.run(f.repos["a"], "remote", "get-url", "origin")
				f.run(f.repos["a"], "remote", "set-url", "origin", local)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, "a")
			wt := f.create("3", []string{"a"}, "a")[0]
			require.NoError(t, os.RemoveAll(wt.Path))
			f.run(wt.RepoPath, "worktree", "prune")
			f.names.forget()
			// Move the default branch ahead so the leftover branch is a
			// strict ancestor, not equal to it.
			f.commit(f.repos["a"], "README", "main moved on")
			f.run(f.repos["a"], "push", "-q", "origin", "main")
			f.run(f.repos["a"], "fetch", "-q", "origin")
			tc.setup(f)
			f.forge.asked = nil

			got := f.create("3", []string{"a"}, "a")[0]
			assert.Equal(t, "slop-bot/t3/work", got.Branch)
			assert.Empty(t, f.forge.asked, "a repo with no forge has no PR to check")
		})
	}
}

// Commits on top of the open PR's head are unpushed current work, not
// staleness: recover keeps them.
func TestRecoverKeepsCommitsAheadOfTheOpenPRHead(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("3", []string{"a"}, "a")[0]
	head := f.run(wt.Path, "rev-parse", "HEAD")
	localHead := f.commit(wt.Path, "local", "unpushed work")
	f.review("slop-bot/t3/work", forge.StateOpen, head)
	require.NoError(t, os.RemoveAll(wt.Path))

	again := f.create("3", []string{"a"}, "a")[0]
	assert.Equal(t, "slop-bot/t3/work", again.Branch)
	assert.Equal(t, localHead, f.run(again.Path, "rev-parse", "HEAD"))
	assert.FileExists(t, filepath.Join(again.Path, "local"))
}

func TestCreateRefusesToAttachWhenTheBranchReviewCannotBeChecked(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("3", []string{"a"}, "a")[0]
	f.commit(wt.Path, "old", "old work")
	require.NoError(t, os.RemoveAll(wt.Path))
	f.run(wt.RepoPath, "worktree", "prune")
	f.names.forget()
	f.forge.err = errors.New("gh: not signed in")

	_, err := f.m.Create(context.Background(), "3", []string{"a"}, "a")
	require.ErrorIs(t, err, ErrBranchRefused)
	assert.Contains(t, err.Error(), "gh: not signed in")
	assert.NoDirExists(t, wt.Path)
}

func TestRecoverRefusesAResumeWithNoBranch(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("3", []string{"a"}, "a")[0]
	require.NoError(t, os.RemoveAll(wt.Path))
	f.run(wt.RepoPath, "worktree", "prune")
	f.names.forget()
	require.NoError(t, os.WriteFile(f.m.resumePath("3", "a"), []byte("{}"), 0o600))

	_, err := f.m.Create(context.Background(), "3", []string{"a"}, "a")
	require.ErrorIs(t, err, ErrBranchRefused)
	assert.Contains(t, err.Error(), "no recorded branch")
	assert.NoDirExists(t, wt.Path)
}
