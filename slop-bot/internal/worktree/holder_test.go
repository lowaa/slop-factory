package worktree

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A held branch names the worktree holding it, and the ticket when the
// holder is a slop-bot workspace worktree. Anything else is named by path
// alone: a ticket is never guessed from a name that merely looks like one.
func TestHolderDescription(t *testing.T) {
	t.Parallel()
	m := &Manager{workspace: "/ws"}
	for _, tc := range []struct{ path, want string }{
		{"/ws/t42-a", "/ws/t42-a (ticket 42)"},
		{"/repos/a", "/repos/a"},                                           // main checkout
		{"/ws/handmade", "/ws/handmade"},                                   // hand-made worktree in the workspace
		{"/elsewhere/t42-a", "/elsewhere/t42-a"},                           // t<id>-<repo> outside the workspace
		{"/ws/t42", "/ws/t42"},                                             // no repo part
		{"/repos/a/.git/worktrees/t42-a", "/repos/a/.git/worktrees/t42-a"}, // rebase admin dir
	} {
		assert.Equal(t, tc.want, m.holderDescription(tc.path), tc.path)
	}
}

// deleteBranches keeps a branch another worktree has checked out, and the
// refusal names that worktree's ticket as well as its path.
func TestDeleteBranchesNamesTheHoldingTicket(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	ctx := context.Background()
	wt := f.create("42", []string{"a"}, "a")[0]
	op, err := f.m.op(ctx, wt.RepoPath)
	require.NoError(t, err)

	branch := "slop-bot/t42/work"
	oid := f.run(wt.RepoPath, "rev-parse", branch)
	err = f.m.deleteBranches(ctx, op, []branchRef{{ref: "refs/heads/" + branch, oid: oid}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), wt.Path)
	assert.Contains(t, err.Error(), "ticket 42")
	assert.True(t, f.branchExists("a", branch))
}

// refuseCheckedOutBranch names the holding ticket for a workspace
// worktree, and only the path for the main checkout.
func TestRefuseCheckedOutBranchNamesTheHoldingTicket(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("35", []string{"a"}, "a")[0]

	holder := f.m.path(ticketID("42"), "a")
	err := f.m.refuseCheckedOutBranch([]*registration{{path: holder, branch: "slop-bot/t42/work"}}, wt, "slop-bot/t42/work")
	require.ErrorIs(t, err, ErrBranchRefused)
	assert.Contains(t, err.Error(), holder)
	assert.Contains(t, err.Error(), "ticket 42")

	err = f.m.refuseCheckedOutBranch([]*registration{{path: f.repos["a"], branch: "slop-bot/t42/work"}}, wt, "slop-bot/t42/work")
	require.ErrorIs(t, err, ErrBranchRefused)
	assert.Contains(t, err.Error(), f.repos["a"])
	assert.NotContains(t, err.Error(), "ticket")
}
