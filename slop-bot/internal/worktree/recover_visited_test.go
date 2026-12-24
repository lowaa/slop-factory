package worktree

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Ticket 5's worktree was lost while its agent was reading ticket 3's
// branch. Recovering it there doesn't make the branch ticket 5's.
func TestRecoveringOntoAVisitedBranchDoesNotTakeIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "app")
	ctx := context.Background()
	theirs := f.create("3", []string{"app"}, "app")[0]
	f.commit(theirs.Path, "a", "ticket 3's only copy")
	_, err := f.m.NewBranch(ctx, theirs, "next")
	require.NoError(t, err)
	wt := f.create("5", []string{"app"}, "app")[0]
	f.run(wt.Path, "switch", "-q", "slop-bot/t3/work")
	require.NoError(t, os.RemoveAll(wt.Path))

	again := f.create("5", []string{"app"}, "app")[0]
	require.Equal(t, "slop-bot/t3/work", again.Branch)
	b, err := f.names.Branches(ctx, "5", "app")
	require.NoError(t, err)
	assert.NotContains(t, b.Cut, "slop-bot/t3/work", "recovered onto, not cut for")

	f.run(again.Path, "switch", "-q", "slop-bot/t5/work")
	require.NoError(t, f.m.ForceCleanup(ctx, "5", again))
	assert.True(t, f.branchExists("app", "slop-bot/t3/work"), "ticket 3's only copy")
}

// A wrong record, a branch of ticket 3's recorded as cut for ticket 5 too
// (as recovering onto it did before), doesn't make it ticket 5's: ticket 3
// has it as cut, so clean-up keeps it, and says so.
func TestABranchAnotherTicketHasAsCutIsNeverOwned(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "app")
	ctx := context.Background()
	var log bytes.Buffer
	f.m.logger = slog.New(slog.NewTextHandler(&log, nil))
	theirs := f.create("3", []string{"app"}, "app")[0]
	f.commit(theirs.Path, "a", "ticket 3's only copy")
	_, err := f.m.NewBranch(ctx, theirs, "next")
	require.NoError(t, err)
	wt := f.create("5", []string{"app"}, "app")[0]
	require.NoError(t, f.names.Record(ctx, "5", "app", "slop-bot/t3/work"))

	b, err := f.m.branches(ctx, "5", "app", wt.RepoPath)
	require.NoError(t, err)
	assert.False(t, b.Owns("slop-bot/t3/work"))
	assert.True(t, b.Owns("slop-bot/t5/work"), "under its own prefix")

	require.NoError(t, f.m.ForceCleanup(ctx, "5", wt))
	assert.True(t, f.branchExists("app", "slop-bot/t3/work"), "ticket 3's only copy")
	assert.False(t, f.branchExists("app", "slop-bot/t5/work"))
	assert.Contains(t, log.String(), "another ticket has as cut too")
	assert.Contains(t, log.String(), "slop-bot/t3/work")
}

// Work left uncommitted on another ticket's branch is kept, not committed
// to it, and the reason says whose branch it is.
func TestWIPOnAnotherTicketsBranchIsKept(t *testing.T) {
	t.Parallel()
	f, wt, tip := visited(t)
	f.run(wt.Path, "switch", "-q", "slop-bot/t3/work")
	require.NoError(t, os.WriteFile(filepath.Join(wt.Path, "wip"), []byte("ticket 5's notes\n"), 0o600))

	p := f.publish(wt, true)
	require.NotEmpty(t, p.Kept)
	assert.Contains(t, p.Kept[0].Detail, "branch slop-bot/t3/work, which is another ticket's")
	assert.Equal(t, tip, f.run(wt.Path, "rev-parse", "HEAD"), "nothing committed to ticket 3's branch")
}

// Attaching an existing branch must know whether it is under the ticket's
// prefix to say how it was learnt; when the names can't be read, nothing is
// attached on a guess.
func TestRecoveryFailsWhenTheTicketsBranchesCantBeRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "app")
	wt := f.create("5", []string{"app"}, "app")[0]
	require.NoError(t, os.RemoveAll(wt.Path))
	f.breakNames().branches = errNames

	_, err := f.m.Create(context.Background(), "5", []string{"app"}, "app")
	require.ErrorIs(t, err, errNames)
}
