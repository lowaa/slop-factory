package worktree

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A ticket can work on a branch named for another ticket. Recovering its
// worktree must keep that branch, not fall back to the ticket's first branch.
func TestCreateKeepsABranchNamedForAnotherTicket(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("3", []string{"a"}, "a")[0]
	f.run(wt.Path, "switch", "-q", "-c", "slop-bot/t2/part3b")
	head := f.commit(wt.Path, "part3b", "ticket 3's work on ticket 2's branch")
	require.NoError(t, os.RemoveAll(wt.Path))

	again := f.create("3", []string{"a"}, "a")[0]
	assert.Equal(t, "slop-bot/t2/part3b", again.Branch)
	assert.Equal(t, "slop-bot/t2/part3b", f.run(again.Path, "branch", "--show-current"))
	assert.Equal(t, head, f.run(again.Path, "rev-parse", "HEAD"))
}

// When recovery recorded a branch whose local ref is gone, even an origin
// ref of the same name is refused rather than restored or falling back to the
// ticket's first branch.
func TestCreateRefusesARecordedBranchGoneLocallyEvenWhenOriginHasIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	ctx := context.Background()
	wt := f.create("4", []string{"a"}, "a")[0]
	base := f.run(wt.Path, "rev-parse", "HEAD")
	f.run(wt.Path, "switch", "-q", "-c", "slop-bot/t2/part3b")
	f.commit(wt.Path, "part3b", "ticket 4's work on ticket 2's branch")
	f.run(wt.Path, "push", "-q", "origin", "slop-bot/t2/part3b")
	require.NoError(t, os.RemoveAll(wt.Path))
	require.NoError(t, f.m.writeResume("4", "a", &resume{Branch: "slop-bot/t2/part3b"}))
	op, err := f.m.op(ctx, wt.RepoPath)
	require.NoError(t, err)
	require.NoError(t, op.unregister(ctx, wt.Path))
	f.run(f.repos["a"], "branch", "-D", "slop-bot/t2/part3b")

	_, err = f.m.Create(ctx, "4", []string{"a"}, "a")
	require.ErrorIs(t, err, ErrBranchRefused)
	assert.Contains(t, err.Error(), "slop-bot/t2/part3b")
	assert.NoDirExists(t, wt.Path)
	assert.False(t, f.branchExists("a", "slop-bot/t2/part3b"), "the branch is not restored from the remote")
	assert.Equal(t, base, f.run(wt.RepoPath, "rev-parse", "refs/heads/slop-bot/t4/work"), "the old default branch is untouched")
	assert.FileExists(t, f.m.resumePath("4", "a"), "the resume file stays for the next try")
}

// A crash between the detached add and pointing HEAD at the branch leaves a
// locked populating worktree with the branch in its resume marker; the next
// Create finishes on that branch rather than handing out a detached HEAD.
func TestCreateFinishesAPopulatingAttachOnItsBranch(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	ctx := context.Background()
	wt := f.create("6", []string{"a"}, "a")[0]
	f.run(wt.Path, "switch", "-q", "-c", "slop-bot/t2/part3b")
	tip := f.commit(wt.Path, "part3b", "work on the branch")
	require.NoError(t, os.RemoveAll(wt.Path))
	op, err := f.m.op(ctx, wt.RepoPath)
	require.NoError(t, err)
	require.NoError(t, op.unregister(ctx, wt.Path))
	f.run(wt.RepoPath, "worktree", "add", "--quiet", "--detach", "--lock", "--reason", lockPopulating, wt.Path, tip)
	require.NoError(t, f.m.writeResume("6", "a", &resume{Branch: "slop-bot/t2/part3b"}))

	again := f.create("6", []string{"a"}, "a")[0]
	assert.Equal(t, "slop-bot/t2/part3b", again.Branch)
	assert.Equal(t, "slop-bot/t2/part3b", f.run(again.Path, "branch", "--show-current"))
	assert.Equal(t, tip, f.run(again.Path, "rev-parse", "HEAD"))
	assert.NoFileExists(t, f.m.resumePath("6", "a"))
}

// A branch already checked out in another worktree cannot be attached; git's
// own check is bypassed by the detached add, so refuse it explicitly.
func TestCreateRefusesABranchAlreadyCheckedOutElsewhere(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	f.run(f.repos["a"], "switch", "-q", "-c", "slop-bot/t3/work")

	_, err := f.m.Create(context.Background(), "3", []string{"a"}, "a")
	require.ErrorIs(t, err, ErrBranchRefused)
	assert.Contains(t, err.Error(), "already checked out in")
}
