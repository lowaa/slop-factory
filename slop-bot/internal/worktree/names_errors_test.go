package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

var errNames = errors.New("the names store is down")

// failingNames is fakeNames with a failure per method, so a test can break
// the one call it is about and let the rest of the operation reach it.
type failingNames struct {
	*fakeNames
	prefix, branches, record error
	// unusablePrefix names branches git can't be asked about.
	unusablePrefix bool
}

func (n *failingNames) Prefix(ctx context.Context, ticket ident.TicketID) (string, error) {
	if n.unusablePrefix {
		return "slop-bot/\x00/", nil
	}
	if n.prefix != nil {
		return "", n.prefix
	}
	return n.fakeNames.Prefix(ctx, ticket)
}

func (n *failingNames) Branches(ctx context.Context, ticket ident.TicketID, repo string) (*Branches, error) {
	if n.branches != nil {
		return nil, n.branches
	}
	return n.fakeNames.Branches(ctx, ticket, repo)
}

func (n *failingNames) Record(ctx context.Context, ticket ident.TicketID, repo, branch string) error {
	if n.record != nil {
		return n.record
	}
	return n.fakeNames.Record(ctx, ticket, repo, branch)
}

func (n *failingNames) RecordSeen(ctx context.Context, ticket ident.TicketID, repo, branch string) error {
	if n.record != nil {
		return n.record
	}
	return n.fakeNames.RecordSeen(ctx, ticket, repo, branch)
}

// breakNames swaps f's names for ones that fail as the returned value says;
// set its fields after the worktree is made to break a later step only.
func (f *fixture) breakNames() *failingNames {
	n := &failingNames{fakeNames: f.names}
	f.m.names = n
	return n
}

func TestManagerPrefixIsWhatNamesSays(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	prefix, err := f.m.Prefix(context.Background(), "7")
	require.NoError(t, err)
	assert.Equal(t, "slop-bot/t7/", prefix)

	f.breakNames().prefix = errNames
	_, err = f.m.Prefix(context.Background(), "7")
	require.ErrorIs(t, err, errNames)
}

func TestCreateWithoutABranchNameMakesNothing(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(n *failingNames){
		"no prefix":        func(n *failingNames) { n.prefix = errNames },
		"cannot record it": func(n *failingNames) { n.record = errNames },
	} {
		f := newFixture(t, "a")
		set(f.breakNames())
		_, err := f.m.Create(context.Background(), "7", []string{"a"}, "a")
		require.ErrorIs(t, err, errNames, name)
		assert.False(t, onDisk(t, f.m.path("7", "a")), name)
		assert.False(t, f.branchExists("a", "slop-bot/t7/main"), name)
	}
}

// The branch a deleted worktree was on is gone too: the worktree comes back
// on the ticket's first branch rather than failing on a missing one.
// A worktree whose recorded branch is gone is refused, not put on a new
// branch: the names store isn't asked for one.
func TestRecoveryOfAGoneBranchNamesNoNewOne(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("22", []string{"a"}, "a")[0]
	require.NoError(t, os.RemoveAll(wt.Path))
	f.run(wt.RepoPath, "update-ref", "-d", "refs/heads/"+wt.Branch)
	f.breakNames().prefix = errNames

	_, err := f.m.Create(context.Background(), "22", []string{"a"}, "a")
	require.ErrorIs(t, err, ErrBranchRefused)
	assert.NotErrorIs(t, err, errNames)
}

// A branch the ticket is recorded as having is its own: a worktree is put
// back on it, commits and all, with no forge to show it is current work.
// Where nothing recorded it, the same branch is refused
// (TestCreateRefusesAnExistingDefaultBranchWithNoPR).
func TestCreateAttachesARecordedBranchWithoutAskingTheForge(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("3", []string{"a"}, "a")[0]
	head := f.commit(wt.Path, "old", "the ticket's own work")
	require.NoError(t, os.RemoveAll(wt.Path))
	f.run(wt.RepoPath, "worktree", "prune")

	got := f.create("3", []string{"a"}, "a")[0]
	assert.Equal(t, wt.Branch, got.Branch)
	assert.Equal(t, head, f.run(got.Path, "rev-parse", "HEAD"))
	assert.Empty(t, f.forge.asked, "the record is the evidence")
}

// A ticket whose worktree was once on another ticket's branch doesn't take
// it as its own when a worktree is made on it again, even though that
// ticket's open PR on it would pass for current work.
func TestAWorktreeIsNotPutOnAnotherTicketsVisitedBranch(t *testing.T) {
	t.Parallel()
	f, wt, _ := visited(t)
	err := f.m.checkExistingBranch(context.Background(), wt, "slop-bot/t3/work")
	require.ErrorIs(t, err, ErrBranchRefused)
	assert.ErrorContains(t, err, "another ticket's")
	assert.Empty(t, f.forge.asked)
	require.NoError(t, f.m.checkExistingBranch(context.Background(), wt, "slop-bot/t5/work"))
}

func TestNewBranchFailsCleanlyWhenTheNamesStoreDoes(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(n *failingNames){
		"no prefix":        func(n *failingNames) { n.prefix = errNames },
		"cannot record it": func(n *failingNames) { n.record = errNames },
	} {
		f := newFixture(t, "a")
		wt := f.create("7", []string{"a"}, "a")[0]
		set(f.breakNames())

		_, err := f.m.NewBranch(context.Background(), wt, "second")
		require.ErrorIs(t, err, errNames, name)
		assert.False(t, f.branchExists("a", "slop-bot/t7/second"), name)
		assert.Equal(t, wt.Branch, f.run(wt.Path, "branch", "--show-current"), name)
	}
}

// A detached worktree's commits are saved on a branch the ticket owns; when
// that branch can't be named or recorded, the cleanup stops, keeping the
// registration that alone holds the commits.
func TestCleanupKeepsADetachedWorktreeWhoseRescueBranchCantBeNamed(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(n *failingNames){
		"no prefix":        func(n *failingNames) { n.prefix = errNames },
		"cannot record it": func(n *failingNames) { n.record = errNames },
	} {
		f := newFixture(t, "a")
		wt := f.create("43", []string{"a"}, "a")[0]
		f.run(wt.Path, "switch", "-q", "--detach")
		head := f.commit(wt.Path, "work", "detached")
		require.NoError(t, os.RemoveAll(wt.Path))
		set(f.breakNames())

		r := f.m.Cleanup(context.Background(), "43", []*Worktree{wt})[0]
		require.ErrorIs(t, r.Err, errNames, name)
		assert.False(t, r.Removed, name)
		assert.Contains(t, f.run(wt.RepoPath, "worktree", "list", "--porcelain"), head, name)
	}
}

func TestCleanupChecksNothingWhenTheTicketsBranchesCantBeRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("43", []string{"a"}, "a")[0]
	f.breakNames().branches = errNames

	r := f.m.Cleanup(context.Background(), "43", []*Worktree{wt})[0]
	require.ErrorIs(t, r.Err, errNames)
	assert.False(t, r.Removed)
	assert.True(t, onDisk(t, wt.Path))
}

// A ticket whose names store has no prefix and nothing recorded has no
// branches to look at; there is nothing for for-each-ref to be asked, and an
// empty pattern list would have it list every ref in the repo.
func TestATicketWithNoBranchNamesHasNoBranches(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	branches, err := f.m.ticketBranches(context.Background(), f.repos["a"], &Branches{})
	require.NoError(t, err)
	assert.Empty(t, branches)
}

// With origin/HEAD pointing nowhere the default branch can't be told, so a
// recorded branch outside the prefix could be it: only the prefixed ones are
// the ticket's, and a fix/x branch is not pushed.
func TestPublishPushesOnlyPrefixedBranchesWhenTheDefaultBranchCantBeTold(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "app")
	wt := f.create("7", []string{"app"}, "app")[0]
	f.run(wt.Path, "checkout", "-q", "-b", "fix/x")
	require.NoError(t, f.names.Record(context.Background(), "7", "app", "fix/x"))
	f.commit(wt.Path, "a", "work on a branch outside the prefix")
	wt.Branch = "fix/x"
	f.run(f.repos["app"], "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/gone")

	b, err := f.m.branches(context.Background(), "7", "app", f.repos["app"])
	require.NoError(t, err)
	assert.Equal(t, []string{"slop-bot/t7/work"}, b.Recorded, "only the prefixed branch is taken as the ticket's")

	// Publishing can't tell the default branch either, so it stops; what
	// matters is that the branch outside the prefix isn't pushed meanwhile.
	_, err = f.m.Publish(context.Background(), "7", wt, false)
	require.Error(t, err)
	assert.Empty(t, f.onRemote("app", "fix/x"), "a branch outside the prefix may be the default one")
}

func TestPublishFailsWhenTheTicketsBranchesCantBeRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "app")
	wt := f.create("7", []string{"app"}, "app")[0]
	f.breakNames().branches = errNames

	_, err := f.m.Publish(context.Background(), "7", wt, false)
	require.ErrorIs(t, err, errNames)
}

// A recorded branch outside the prefix is fetched by name, so the remote is
// asked first which it has; an unreachable remote is a reason to keep the
// worktree, not a crash.
func TestPublishKeepsTheWorktreeWhenTheRemoteCantBeAskedAboutARecordedBranch(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "app")
	wt := f.create("7", []string{"app"}, "app")[0]
	f.run(wt.Path, "checkout", "-q", "-b", "fix/x")
	require.NoError(t, f.names.Record(context.Background(), "7", "app", "fix/x"))
	f.commit(wt.Path, "a", "work")
	wt.Branch = "fix/x"
	f.run(f.repos["app"], "remote", "set-url", "origin", filepath.Join(f.root, "no-such-remote.git"))

	p, err := f.m.Publish(context.Background(), "7", wt, false)
	require.NoError(t, err)
	assert.Equal(t, []ReasonKind{Unpushed}, kinds(p.Kept))
	assert.Contains(t, p.Kept[0].Detail, "couldn't be asked")
	assert.Empty(t, p.Pushed)
}

// A recorded branch the remote no longer has is forgotten from the clone's
// remote-tracking refs; if that can't be done the check fails rather than
// leaving a stale ref that makes the branch look saved.
// What the remote has of a recorded branch is fetched by name, so a branch
// someone else moved on is known here as it is there.
func TestPublishFetchesARecordedBranchTheRemoteHas(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "app")
	wt := f.create("7", []string{"app"}, "app")[0]
	f.run(wt.Path, "checkout", "-q", "-b", "fix/x")
	require.NoError(t, f.names.Record(context.Background(), "7", "app", "fix/x"))
	before := f.commit(wt.Path, "a", "work")
	wt.Branch = "fix/x"
	f.publish(wt, false)
	ahead := f.commit(wt.Path, "b", "work pushed from elsewhere")
	f.run(wt.Path, "push", "-q", "origin", "HEAD:refs/heads/fix/x")
	f.run(wt.Path, "reset", "-q", "--hard", "HEAD~1")
	f.run(f.repos["app"], "update-ref", "refs/remotes/origin/fix/x", before)

	_, err := f.m.Publish(context.Background(), "7", wt, false)
	require.NoError(t, err)
	assert.Equal(t, ahead, f.run(f.repos["app"], "rev-parse", "refs/remotes/origin/fix/x"), "the remote's branch is known here as it is there")
}

func TestPublishForgetsARecordedBranchTheRemoteLost(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "app")
	wt := f.create("7", []string{"app"}, "app")[0]
	require.NoError(t, f.names.Record(context.Background(), "7", "app", "fix/x"))
	repo := f.repos["app"]
	f.run(repo, "update-ref", "refs/remotes/origin/fix/x", "origin/main")

	_, err := f.m.Publish(context.Background(), "7", wt, false)
	require.NoError(t, err)
	assert.Empty(t, f.run(repo, "for-each-ref", "refs/remotes/origin/fix/"), "the stale remote-tracking ref is dropped")

	f.run(repo, "update-ref", "refs/remotes/origin/fix/x", "origin/main")
	gitDir := f.run(repo, "rev-parse", "--absolute-git-dir")
	require.NoError(t, os.WriteFile(filepath.Join(gitDir, "refs", "remotes", "origin", "fix", "x.lock"), nil, 0o600))
	_, err = f.m.Publish(context.Background(), "7", wt, false)
	require.Error(t, err, "a ref that can't be dropped fails the check")
}

// A ref git can't be asked about is an error, not a ticket with no branches.
func TestTicketBranchesFailsWhenGitCantBeAskedAboutABranch(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	_, err := f.m.ticketBranches(context.Background(), f.repos["a"], &Branches{Prefix: "slop-bot/t7/", Cut: []string{"bad\x00name"}})
	require.Error(t, err)
}

func TestCleanupKeepsADetachedWorktreeWhenItsRescueBranchCantBeLookedUp(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("43", []string{"a"}, "a")[0]
	f.run(wt.Path, "switch", "-q", "--detach")
	head := f.commit(wt.Path, "work", "detached")
	require.NoError(t, os.RemoveAll(wt.Path))
	f.breakNames().unusablePrefix = true

	r := f.m.Cleanup(context.Background(), "43", []*Worktree{wt})[0]
	require.Error(t, r.Err)
	assert.False(t, r.Removed)
	assert.Contains(t, f.run(wt.RepoPath, "worktree", "list", "--porcelain"), head)
}

// A names store with no prefix and nothing recorded outside it leaves nothing
// to ask the remote about.
func TestPublishAsksNothingOfTheRemoteForATicketWithNoBranchNames(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "app")
	f.m.names = emptyNames{}

	reasons, err := f.m.askRemote(context.Background(), &repoOp{repo: f.repos["app"]}, "7", "app")
	require.NoError(t, err)
	assert.Empty(t, reasons)
}

type emptyNames struct{}

func (emptyNames) Prefix(context.Context, ident.TicketID) (string, error) { return "", nil }
func (emptyNames) Branches(context.Context, ident.TicketID, string) (*Branches, error) {
	return &Branches{}, nil
}
func (emptyNames) Record(context.Context, ident.TicketID, string, string) error     { return nil }
func (emptyNames) RecordSeen(context.Context, ident.TicketID, string, string) error { return nil }

func TestCleanupChecksNothingWhenAnyOfTheTicketsBranchesCantBeLookedUp(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("43", []string{"a"}, "a")[0]
	f.names.recorded["43 a"] = []string{"bad\x00name"}

	r := f.m.Cleanup(context.Background(), "43", []*Worktree{wt})[0]
	require.Error(t, r.Err)
	assert.False(t, r.Removed)
	assert.True(t, onDisk(t, wt.Path))
}

// A branch refused as not shown to be the ticket's isn't recorded as its
// own: the record would be evidence for its PR's link.
func TestARefusedBranchIsNotRecorded(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("3", []string{"a"}, "a")[0]
	f.commit(wt.Path, "old", "another store's ticket 3's work")
	require.NoError(t, os.RemoveAll(wt.Path))
	f.run(wt.RepoPath, "worktree", "prune")
	f.names.forget()

	_, err := f.m.Create(context.Background(), "3", []string{"a"}, "a")
	require.ErrorIs(t, err, ErrBranchRefused)
	b, err := f.names.Branches(context.Background(), "3", "a")
	require.NoError(t, err)
	assert.NotContains(t, b.Recorded, wt.Branch)
}
