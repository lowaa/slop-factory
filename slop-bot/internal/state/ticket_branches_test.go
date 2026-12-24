package state_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
)

// A worktree's branch is learnt where agent_worktrees is written, so the
// record and the worktree never disagree about which branches a ticket had.
func TestAWorktreesBranchIsRecordedAsItsTickets(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	n := newAgent("a", "3")
	n.Worktrees = []state.Worktree{{Repo: "app", Path: "/w/t3-app", Branch: "slop-bot/s0a1b2c3d4e/t3/work", Primary: true}}
	_, err := f.Agents.Create(ctx, n)
	require.NoError(t, err)
	require.NoError(t, f.Agents.AddWorktree(ctx, "a", &state.Worktree{Repo: "lib", Path: "/w/t3-lib"}))
	require.NoError(t, f.TicketBranches.Record(ctx, "3", "app", "slop-bot/s0a1b2c3d4e/t3/detached-abc", state.HowCut))
	require.NoError(t, f.TicketBranches.Record(ctx, "3", "app", "slop-bot/s0a1b2c3d4e/t3/work", state.HowCut))
	require.NoError(t, f.TicketBranches.Record(ctx, "4", "app", "slop-bot/s0a1b2c3d4e/t4/work", state.HowCut))

	got, err := f.TicketBranches.Of(ctx, "3")
	require.NoError(t, err)
	assert.Equal(t, []state.TicketBranch{
		{Ticket: "3", Repo: "app", Branch: "slop-bot/s0a1b2c3d4e/t3/detached-abc", How: state.HowCut},
		{Ticket: "3", Repo: "app", Branch: "slop-bot/s0a1b2c3d4e/t3/work", How: state.HowWorktree},
	}, got, "a worktree on no branch records none; recording again keeps how it was first learnt")
	none, err := f.TicketBranches.ForTickets(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, none)
}

// A branch a worktree is seen to have moved to is learnt as the ticket's,
// as one it was made on is: one place records both. A conflicting write
// learns nothing.
func TestAWorktreesNewBranchIsRecordedAsItsTickets(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	n := newAgent("a", "3")
	n.Worktrees = []state.Worktree{{Repo: "app", Path: "/w/t3-app", Branch: "slop-bot/s0a1b2c3d4e/t3/work", Primary: true}}
	_, err := f.Agents.Create(ctx, n)
	require.NoError(t, err)

	require.NoError(t, f.Agents.SetWorktreeBranch(ctx, "a", "app", "slop-bot/s0a1b2c3d4e/t3/work", "fix-the-thing"))
	assert.ErrorIs(t, f.Agents.SetWorktreeBranch(ctx, "a", "app", "stale", "not-learnt"), state.ErrConflict)

	got, err := f.TicketBranches.Of(ctx, "3")
	require.NoError(t, err)
	assert.Equal(t, []state.TicketBranch{
		{Ticket: "3", Repo: "app", Branch: "fix-the-thing", How: state.HowWorktree},
		{Ticket: "3", Repo: "app", Branch: "slop-bot/s0a1b2c3d4e/t3/work", How: state.HowWorktree},
	}, got)
}

func TestATicketsNamesAreChosenOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	_, ok, err := f.TicketBranches.Names(ctx, "3")
	require.NoError(t, err)
	assert.False(t, ok)
	got, err := f.TicketBranches.ChooseNames(ctx, "3", "s0a1b2c3d4e")
	require.NoError(t, err)
	assert.Equal(t, &state.BranchNames{Store: "s0a1b2c3d4e"}, got)
	// Another host's answer, or a server since upgraded, changes nothing.
	got, err = f.TicketBranches.ChooseNames(ctx, "3", "")
	require.NoError(t, err)
	assert.Equal(t, ident.StoreID("s0a1b2c3d4e"), got.Store)
	read, ok, err := f.TicketBranches.Names(ctx, "3")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, got, read)
}

// What was cut for a ticket is its own, whichever others' worktrees were on
// it: the branches cut in a repo are each ticket's, and nothing seen counts.
func TestTheBranchesCutInARepoAreEachTicketsOwn(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	require.NoError(t, f.TicketBranches.Record(ctx, "4", "app", "feature", state.HowCut))
	require.NoError(t, f.TicketBranches.Record(ctx, "3", "app", "slop-bot/t3/work", state.HowCut))
	require.NoError(t, f.TicketBranches.Record(ctx, "3", "lib", "slop-bot/t3/lib", state.HowCut))
	require.NoError(t, f.TicketBranches.Record(ctx, "5", "app", "feature", state.HowWorktree))
	require.NoError(t, f.TicketBranches.Record(ctx, "5", "app", "old", state.HowUpgrade))

	got, err := f.TicketBranches.CutIn(ctx, "app")
	require.NoError(t, err)
	assert.Equal(t, []state.TicketBranch{
		{Ticket: "3", Repo: "app", Branch: "slop-bot/t3/work", How: state.HowCut},
		{Ticket: "4", Repo: "app", Branch: "feature", How: state.HowCut},
	}, got)
}

func TestTicketBranchFailuresSayWhat(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	require.NoError(t, f.exec(t, "DROP TABLE ticket_branch_names"))
	require.NoError(t, f.exec(t, "DROP TABLE ticket_branches"))
	assert.ErrorContains(t, f.TicketBranches.Record(ctx, "3", "app", "b", state.HowCut), "recording branch b as ticket 3's")
	_, err := f.TicketBranches.Of(ctx, "3")
	assert.ErrorContains(t, err, "reading tickets' branches")
	_, err = f.TicketBranches.CutIn(ctx, "app")
	assert.ErrorContains(t, err, "reading the branches cut in app")
	_, _, err = f.TicketBranches.Names(ctx, "3")
	assert.ErrorContains(t, err, "reading how ticket 3's branches are named")
	_, err = f.TicketBranches.ChooseNames(ctx, "3", "")
	assert.ErrorContains(t, err, "choosing how ticket 3's branches are named")
}

// The upgrade records what this host's own worktrees were on, and keeps the
// old names for every ticket it had worked: a live ticket carries on with
// its branch and its PR. Nothing else is adopted, a branch of the same name
// on the remote least of all.
func TestTheUpgradeRecordsTheBranchesThisHostsWorktreesAreOn(t *testing.T) {
	t.Parallel()
	path := t.TempDir() + "/state.db"
	ctx := context.Background()
	db, err := sqlitex.Open(ctx, &sqlitex.Options{Path: path, Migrations: migrationsUpTo(t, 38), Logger: discardLogger()})
	require.NoError(t, err)
	insertOldAgent(t, db, "live", "3")
	insertOldAgent(t, db, "other", "2")
	insertOldAgent(t, db, "done", "1")
	for _, w := range [][3]string{
		{"live", "app", "slop-bot/t2/part3b"},
		{"live", "lib", ""},
		{"other", "app", "slop-bot/t2/work"},
	} {
		require.NoError(t, sqlitextest.Exec(t, db, `INSERT INTO agent_worktrees (agent_id, repo, path, branch) VALUES (?, ?, ?, ?)`,
			w[0], w[1], "/w/"+w[0]+"-"+w[1], w[2]))
	}
	require.NoError(t, sqlitextest.Exec(t, db, `INSERT INTO reviews (ticket_id, repo, url, number, state, branch, checked_at)
		VALUES ('9', 'app', 'https://github.com/o/app/pull/97', 97, 'merged', 'slop-bot/t9/work', 0)`))
	require.NoError(t, db.Close())

	now, err := state.Open(ctx, &state.Options{Path: path, Clock: newFakeClock(), Logger: discardLogger()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = now.Close() })
	got, err := now.TicketBranches.ForTickets(ctx, []ident.TicketID{"1", "2", "3", "9"})
	require.NoError(t, err)
	assert.Equal(t, []state.TicketBranch{
		{Ticket: "2", Repo: "app", Branch: "slop-bot/t2/work", How: state.HowUpgrade},
		{Ticket: "3", Repo: "app", Branch: "slop-bot/t2/part3b", How: state.HowUpgrade},
	}, got, "a review's branch is the forge's word, not this host's, so it isn't adopted")
	for _, id := range []ident.TicketID{"1", "2", "3", "9"} {
		names, ok, err := now.TicketBranches.Names(ctx, id)
		require.NoError(t, err)
		require.True(t, ok, id)
		assert.Equal(t, &state.BranchNames{Store: "", Upgraded: true}, names, id)
	}
	_, ok, err := now.TicketBranches.Names(ctx, "4")
	require.NoError(t, err)
	assert.False(t, ok, "a ticket this host never worked takes its store's names")
}

func TestRecordingNoBranchRecordsNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	require.NoError(t, f.TicketBranches.Record(ctx, "3", "app", "", state.HowCut))
	got, err := f.TicketBranches.Of(ctx, "3")
	require.NoError(t, err)
	assert.Empty(t, got, "a worktree on no branch says nothing of which are the ticket's")
}

func TestAWorktreeOfNoAgentRecordsNoBranch(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	err := f.Agents.AddWorktree(ctx, "ghost", &state.Worktree{Repo: "app", Path: "/w/x", Branch: "b"})
	require.Error(t, err)
	got, err := f.TicketBranches.Of(ctx, "3")
	require.NoError(t, err)
	assert.Empty(t, got)
}
