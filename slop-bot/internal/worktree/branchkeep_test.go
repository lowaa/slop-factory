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

// If recovery recorded a branch whose local ref is gone, the remote ref of
// the same name still restores it rather than creating the first branch.
func TestCreateRestoresARecordedBranchFromItsRemote(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	ctx := context.Background()
	wt := f.create("4", []string{"a"}, "a")[0]
	f.run(wt.Path, "switch", "-q", "-c", "slop-bot/t2/part3b")
	head := f.commit(wt.Path, "part3b", "ticket 4's work on ticket 2's branch")
	f.run(wt.Path, "push", "-q", "origin", "slop-bot/t2/part3b")
	require.NoError(t, os.RemoveAll(wt.Path))
	require.NoError(t, f.m.writeResume("4", "a", &resume{Branch: "slop-bot/t2/part3b"}))
	op, err := f.m.op(ctx, wt.RepoPath)
	require.NoError(t, err)
	require.NoError(t, op.unregister(ctx, wt.Path))
	f.run(f.repos["a"], "branch", "-D", "slop-bot/t2/part3b")

	again := f.create("4", []string{"a"}, "a")[0]
	assert.Equal(t, "slop-bot/t2/part3b", again.Branch)
	assert.Equal(t, "slop-bot/t2/part3b", f.run(again.Path, "branch", "--show-current"))
	assert.Equal(t, head, f.run(again.Path, "rev-parse", "HEAD"))
	assert.False(t, onDisk(t, f.m.resumePath("4", "a")), "the resume file goes once the worktree is back")
}

// A recorded branch that is gone locally and from every remote still falls
// back to the ticket's first branch as before.
func TestCreateFallsBackWhenTheRecordedBranchIsGoneEverywhere(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	ctx := context.Background()
	wt := f.create("5", []string{"a"}, "a")[0]
	f.run(wt.Path, "switch", "-q", "-c", "slop-bot/t2/part3b")
	head := f.commit(wt.Path, "part3b", "work on a branch that will vanish")
	require.NoError(t, os.RemoveAll(wt.Path))
	require.NoError(t, f.m.writeResume("5", "a", &resume{Branch: "slop-bot/t2/part3b"}))
	op, err := f.m.op(ctx, wt.RepoPath)
	require.NoError(t, err)
	require.NoError(t, op.unregister(ctx, wt.Path))
	f.run(f.repos["a"], "branch", "-D", "slop-bot/t2/part3b")

	again := f.create("5", []string{"a"}, "a")[0]
	assert.Equal(t, "slop-bot/t5/work", again.Branch)
	assert.Equal(t, "slop-bot/t5/work", f.run(again.Path, "branch", "--show-current"))
	assert.NotEqual(t, head, f.run(again.Path, "rev-parse", "HEAD"))
}
