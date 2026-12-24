package worktree

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

// visited is ticket 3 with an unpushed commit on its first branch, since
// moved to its next one, and ticket 5, whose agent switched to that first
// branch to read it and back again. The reconcile pass saw it there, and
// state.db recorded it as one ticket 5's worktree was on.
func visited(t *testing.T) (f *fixture, wt *Worktree, tip string) {
	t.Helper()
	f = newFixture(t, "app")
	theirs := f.create("3", []string{"app"}, "app")[0]
	tip = f.commit(theirs.Path, "a", "ticket 3's only copy")
	_, err := f.m.NewBranch(context.Background(), theirs, "next")
	require.NoError(t, err)
	wt = f.create("5", []string{"app"}, "app")[0]
	f.run(wt.Path, "switch", "-q", "slop-bot/t3/work")
	f.names.see(ident.TicketID("5"), "app", "slop-bot/t3/work")
	f.run(wt.Path, "switch", "-q", "slop-bot/t5/work")
	return f, wt, tip
}

func TestForceCleanupLeavesABranchTheTicketOnlyVisited(t *testing.T) {
	t.Parallel()
	f, wt, _ := visited(t)
	require.NoError(t, f.m.ForceCleanup(context.Background(), "5", wt))
	assert.True(t, f.branchExists("app", "slop-bot/t3/work"), "ticket 3's branch, with work that is nowhere else")
}

func TestCleanupLeavesAPushedBranchTheTicketOnlyVisited(t *testing.T) {
	t.Parallel()
	f, wt, _ := visited(t)
	f.run(wt.Path, "push", "-q", "origin", "slop-bot/t3/work")
	require.NoError(t, f.m.Cleanup(context.Background(), "5", []*Worktree{wt})[0].Err)
	assert.True(t, f.branchExists("app", "slop-bot/t3/work"))
}

func TestPublishLeavesABranchTheTicketOnlyVisited(t *testing.T) {
	t.Parallel()
	f, wt, _ := visited(t)
	f.commit(wt.Path, "b", "ticket 5's own")
	p := f.publish(wt, false)
	assert.Equal(t, []string{"slop-bot/t5/work"}, p.Pushed)
	assert.Empty(t, f.onRemote("app", "slop-bot/t3/work"))
}

func TestARecordedBranchIsNotItsNamesNamesake(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "app")
	wt := f.create("5", []string{"app"}, "app")[0]
	require.NoError(t, f.names.Record(context.Background(), "5", "app", "feature"))
	f.run(f.repos["app"], "branch", "feature/other")
	require.NoError(t, f.m.ForceCleanup(context.Background(), "5", wt))
	assert.True(t, f.branchExists("app", "feature/other"), "the recorded branch was feature, which is gone")
}
