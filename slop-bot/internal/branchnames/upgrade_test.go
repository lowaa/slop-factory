package branchnames_test

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/reviews"
	"github.com/lowaa/slop-factory/slop-bot/internal/state/statetest"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
)

// beforeStoreIDs leaves h as the slop-bot before store ids left it, working
// ticket 3: a worktree on slop-bot/t3/work with a commit pushed, its agent
// live in a state.db at the last migration before them, and its PR linked
// by branch name alone. It returns the worktree and the pushed commit.
func (h *host) beforeStoreIDs(pr string) (*worktree.Worktree, string) {
	t := h.w.t
	t.Helper()
	wt := &worktree.Worktree{Ticket: "3", Repo: "app", RepoPath: h.clone, Path: filepath.Join(h.ws, worktree.DirName("3", "app")),
		Branch: "slop-bot/t3/work", Primary: true}
	require.NoError(t, os.MkdirAll(h.ws, 0o700))
	h.w.run(h.clone, "worktree", "add", "-q", "-b", wt.Branch, wt.Path, "origin/main")
	head := h.w.commit(wt.Path, "old.txt", "work from before store ids")
	h.w.run(wt.Path, "push", "-q", "-u", "origin", wt.Branch)

	ctx := context.Background()
	db, err := sqlitex.Open(ctx, &sqlitex.Options{Path: h.db, Migrations: statetest.MigrationsUpTo(t, 38), Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	exec := func(stmt string, args ...any) { require.NoError(t, sqlitextest.Exec(t, db, stmt, args...)) }
	exec(`INSERT INTO agents (id, ticket_id, harness, driver, pool, state, state_since, token_hash, created_at)
		VALUES ('old-3', '3', 'claude-code', 'rpc', 'normal', 'working', 0, ?, 0)`, strings.Repeat("c", 64))
	exec(`INSERT INTO agent_worktrees (agent_id, repo, path, branch) VALUES ('old-3', 'app', ?, ?)`, wt.Path, wt.Branch)
	exec(`INSERT INTO reviews (ticket_id, repo, url, number, state, branch, checked_at) VALUES ('3', 'app', ?, 1, 'open', ?, 0)`, pr, wt.Branch)
	require.NoError(t, db.Close())
	return wt, head
}

// A host upgrades with ticket 3 live. The ticket carries on with its branch
// and PR as they were; its new branches keep the old names; its link, made
// on a name alone, is proven by its commits before anything acts on it; and
// nothing on the remote is renamed or deleted. Another store's ticket 3,
// started after, is named apart and never takes its PR.
func TestAnUpgradeKeepsALiveTicketsBranchesAndPR(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld(t)
	const prA, prB = "https://forge.example/o/app/pull/1", "https://forge.example/o/app/pull/2"
	a := w.newStoppedHost("a", "sa1b2c3d4e5")
	wa, head := a.beforeStoreIDs(prA)
	w.forge.open(prA, wa.Branch, head)
	onRemote := w.remoteBranches()

	a.start()
	prefix, err := a.wts.Prefix(ctx, "3")
	require.NoError(t, err)
	assert.Equal(t, "slop-bot/t3/", prefix, "a ticket worked before the upgrade keeps its names")
	again, err := a.wts.Create(ctx, "3", []string{"app"}, "app")
	require.NoError(t, err)
	require.Len(t, again, 1)
	assert.Equal(t, wa.Branch, again[0].Branch, "its worktree carries on on its branch")
	assert.Equal(t, onRemote, w.remoteBranches(), "the upgrade renames and deletes nothing on the remote")

	stored, err := a.st.Reviews.ForTicket(ctx, "3")
	require.NoError(t, err)
	require.Len(t, stored, 1)
	assert.False(t, stored[0].Verified, "a link made on a name alone isn't acted on until it is proven")
	done, err := a.rv.Recheck(ctx, a.st.Reviews, func(ident.TicketID) bool { return true })
	require.NoError(t, err)
	require.Len(t, done, 1)
	assert.Equal(t, reviews.OutcomeVerified, done[0].Outcome, done[0].Why)

	next, err := a.wts.NewBranch(ctx, again[0], "part2")
	require.NoError(t, err)
	assert.Equal(t, "slop-bot/t3/part2", next.Branch)
	w.commit(next.Path, "new.txt", "work after the upgrade")
	assert.Equal(t, []string{next.Branch}, a.publish("3", next).Pushed)
	fresh := a.begin("4")
	assert.Equal(t, "slop-bot/sa1b2c3d4e5/t4/work", fresh.Branch, "a ticket first worked after the upgrade takes its store's names")

	b := w.newHost("b", "sf6e5d4c3b2")
	wb := b.begin("3")
	assert.Equal(t, "slop-bot/sf6e5d4c3b2/t3/work", wb.Branch)
	w.forge.open(prB, wb.Branch, w.commit(wb.Path, "b.txt", "b's work"))
	assert.Equal(t, []string{wb.Branch}, b.publish("3", wb).Pushed)
	got := b.rv.Refresh(ctx, "3")
	require.Len(t, got, 1)
	assert.Equal(t, prB, got[0].URL)
	_, err = b.rv.Check(ctx, "3", prA)
	require.ErrorIs(t, err, reviews.ErrMismatch, "b's ticket 3 never takes a's PR")
	assert.Equal(t, head, w.remoteBranches()[wa.Branch])
}
