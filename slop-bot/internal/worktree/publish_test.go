package worktree

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
)

func (f *fixture) publish(wt *Worktree, wip bool) *Published {
	f.t.Helper()
	p, err := f.m.Publish(context.Background(), wt.Ticket, wt, wip)
	require.NoError(f.t, err)
	return p
}

// onRemote is where repo's remote itself has branch, "" when it hasn't.
func (f *fixture) onRemote(repo, branch string) string {
	f.t.Helper()
	out := f.run(f.repos[repo], "ls-remote", "origin", "refs/heads/"+branch)
	oid, _, _ := strings.Cut(out, "\t")
	return oid
}

func TestPublishPushesEveryBranchOfTheTicket(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "app")
	wt := f.create("7", []string{"app"}, "app")[0]
	first := f.commit(wt.Path, "a", "first PR")
	next, err := f.m.NewBranch(context.Background(), wt, "next")
	require.NoError(t, err)
	second := f.commit(wt.Path, "b", "second PR")
	f.run(f.repos["app"], "branch", "slop-bot/t70/work", second)

	p := f.publish(next, false)
	assert.Equal(t, []string{"slop-bot/t7/next", "slop-bot/t7/work"}, p.Pushed)
	assert.Empty(t, p.Kept)
	assert.Equal(t, first, f.onRemote("app", "slop-bot/t7/work"))
	assert.Equal(t, second, f.onRemote("app", "slop-bot/t7/next"))
	assert.Empty(t, f.onRemote("app", "slop-bot/t70/work"), "another ticket's")

	both := []string{"slop-bot/t7/next", "slop-bot/t7/work"}
	assert.Equal(t, both, p.Remote)
	assert.Equal(t, &Published{Remote: both}, f.publish(next, false), "and again changes nothing")
}

func TestPublishPushesNoBranchWithNothingOfItsOwn(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "app")
	wt := f.create("7", []string{"app"}, "app")[0]
	p := f.publish(wt, false)
	assert.Empty(t, p.Pushed)
	assert.Empty(t, p.Kept)
	assert.Empty(t, f.onRemote("app", wt.Branch))
}

// The remote branch has moved on past this one: nothing here is missing
// there, and a push would be refused.
func TestPublishLeavesABranchTheRemoteIsAheadOf(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "app")
	wt := f.create("7", []string{"app"}, "app")[0]
	f.commit(wt.Path, "a", "one")
	ahead := f.commit(wt.Path, "b", "two")
	f.run(wt.Path, "push", "-q", "origin", wt.Branch)
	f.run(wt.Path, "reset", "-q", "--hard", "HEAD~1")
	p := f.publish(wt, false)
	assert.Empty(t, p.Pushed)
	assert.Empty(t, p.Kept)
	assert.Equal(t, ahead, f.onRemote("app", wt.Branch))
}

// What this clone last saw of the remote isn't what the remote has: a branch
// deleted there since is pushed again, being the only copy.
func TestPublishAsksTheRemoteWhatItHas(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "app")
	wt := f.create("7", []string{"app"}, "app")[0]
	tip := f.commit(wt.Path, "a", "work")
	f.run(wt.Path, "push", "-q", "origin", wt.Branch)
	remote := f.run(f.repos["app"], "remote", "get-url", "origin")
	f.run(remote, "update-ref", "-d", "refs/heads/"+wt.Branch)
	require.Empty(t, f.onRemote("app", wt.Branch))
	p := f.publish(wt, false)
	assert.Empty(t, p.Kept)
	assert.Equal(t, []string{wt.Branch}, p.Pushed)
	assert.Equal(t, []string{wt.Branch}, p.Remote)
	assert.Equal(t, tip, f.onRemote("app", wt.Branch))
}

// A branch names a submodule's commit, but pushing it doesn't send that.
func TestPublishKeepsASubmodulesUnpushedWork(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "app", "lib")
	wt := f.create("7", []string{"app"}, "app")[0]
	lib := f.run(f.repos["lib"], "remote", "get-url", "origin")
	f.run(wt.Path, "-c", "protocol.file.allow=always", "submodule", "add", "-q", lib, "lib")
	f.run(wt.Path, "commit", "-q", "-m", "Add lib")
	sub := filepath.Join(wt.Path, "lib")
	f.commit(sub, "a", "work in lib")

	for _, wip := range []bool{false, true} {
		p := f.publish(wt, wip)
		require.NotEmpty(t, p.Kept)
		assert.Contains(t, p.Kept[len(p.Kept)-1].Detail, "submodule lib")
		assert.Empty(t, f.onRemote("app", wt.Branch))
	}
	f.run(wt.Path, "commit", "-q", "-a", "-m", "Use it")
	p := f.publish(wt, false)
	assert.Equal(t, []ReasonKind{Unpushed}, kinds(p.Kept), "committed here, it is still only here")

	f.run(sub, "push", "-q", "origin", "HEAD:refs/heads/work")
	p = f.publish(wt, false)
	assert.Empty(t, p.Kept)
	assert.Equal(t, []string{wt.Branch}, p.Pushed)
}

func TestPublishDoesNotBringBackALandedBranch(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "app")
	wt := f.create("7", []string{"app"}, "app")[0]
	tip := f.commit(wt.Path, "a", "landed")
	f.forge.byBranch = map[string]*forge.Review{wt.Branch: {Number: 5, State: forge.StateMerged, Base: "main", Head: tip}}
	p := f.publish(wt, false)
	assert.Empty(t, p.Pushed)
	assert.Empty(t, p.Kept)
	assert.Empty(t, p.Remote)
	assert.Empty(t, f.onRemote("app", wt.Branch))
}

func TestPublishKeepsUncommittedWorkUnlessToldToCommitIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "app")
	wt := f.create("7", []string{"app"}, "app")[0]
	f.write(wt.Path, ".gitignore", "secret.env\n")
	f.run(wt.Path, "add", ".gitignore")
	was := f.run(wt.Path, "commit", "-q", "-m", "ignore") + f.run(wt.Path, "rev-parse", "HEAD")
	f.write(wt.Path, "README", "changed\n")
	f.write(wt.Path, "new", "untracked\n")
	f.write(wt.Path, "secret.env", "KEY=1\n")

	p := f.publish(wt, false)
	assert.Equal(t, []ReasonKind{Uncommitted, Untracked}, kinds(p.Kept))
	assert.Empty(t, p.Pushed)
	assert.Empty(t, f.onRemote("app", wt.Branch), "nothing is pushed of a worktree that stays")
	assert.Equal(t, was, f.run(wt.Path, "rev-parse", "HEAD"), "nor committed")

	p = f.publish(wt, true)
	assert.Empty(t, p.Kept)
	assert.Equal(t, []string{wt.Branch}, p.Pushed)
	tip := f.onRemote("app", wt.Branch)
	assert.Equal(t, wipMessage, f.run(wt.Path, "log", "-1", "--format=%s", tip))
	assert.Equal(t, "README\nnew", f.run(wt.Path, "show", "--format=", "--name-only", tip), "ignored files stay out")
}

func TestPublishKeepsWhatItMustNotPush(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		wip  bool
		do   func(f *fixture, wt *Worktree)
		want ReasonKind
		says string
	}{
		{"commits on a branch that isn't the ticket's", false, func(f *fixture, wt *Worktree) {
			f.run(wt.Path, "switch", "-q", "-c", "mine")
			f.commit(wt.Path, "a", "work")
		}, Unpushed, "branch mine"},
		{"commits on a detached HEAD", false, func(f *fixture, wt *Worktree) {
			f.run(wt.Path, "switch", "-q", "--detach")
			f.commit(wt.Path, "a", "work")
		}, Unpushed, "detached HEAD"},
		{"uncommitted work on a branch that isn't the ticket's", true, func(f *fixture, wt *Worktree) {
			f.run(wt.Path, "switch", "-q", "-c", "mine")
			f.write(wt.Path, "README", "changed\n")
		}, Uncommitted, "branch mine, which isn't one of the ticket's"},
		{"uncommitted work on a detached HEAD", true, func(f *fixture, wt *Worktree) {
			f.run(wt.Path, "switch", "-q", "--detach")
			f.write(wt.Path, "README", "changed\n")
		}, Uncommitted, "a detached HEAD, which isn't"},
		{"a branch the remote has gone another way on", false, func(f *fixture, wt *Worktree) {
			f.commit(wt.Path, "a", "work")
			f.run(wt.Path, "push", "-q", "origin", wt.Branch)
			f.run(wt.Path, "commit", "-q", "--amend", "-m", "rebased")
		}, Unpushed, "couldn't be pushed"},
		{"a repo whose remote can't be reached", false, func(f *fixture, wt *Worktree) {
			f.commit(wt.Path, "a", "work")
			f.run(wt.Path, "remote", "set-url", "origin", filepath.Join(f.root, "gone.git"))
		}, Unpushed, "remote couldn't be asked"},
		{"a commit its hook refuses", true, func(f *fixture, wt *Worktree) {
			hook := filepath.Join(f.repos["app"], ".git", "hooks", "pre-commit")
			require.NoError(f.t, os.MkdirAll(filepath.Dir(hook), 0o700))
			require.NoError(f.t, os.WriteFile(hook, []byte("#!/bin/sh\necho 'found a secret' >&2\nexit 1\n"), 0o700)) // #nosec G306 -- a hook has to be executable
			f.write(wt.Path, "README", "changed\n")
		}, Uncommitted, "found a secret"},
		{"a cherry-pick stopped part way", true, func(f *fixture, wt *Worktree) {
			base := f.run(wt.Path, "rev-parse", "HEAD")
			f.commit(wt.Path, "README", "ours")
			f.run(wt.Path, "switch", "-q", "-c", "other", base)
			f.commit(wt.Path, "README", "theirs")
			f.run(wt.Path, "switch", "-q", wt.Branch)
			_, err := f.git.Run(context.Background(), wt.Path, "cherry-pick", "other")
			require.Error(f.t, err)
		}, InProgress, "in progress"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, "app")
			wt := f.create("7", []string{"app"}, "app")[0]
			tc.do(f, wt)
			was := f.run(f.root, "-C", filepath.Join(f.root, "remotes", "app.git"), "for-each-ref")
			p := f.publish(wt, tc.wip)
			require.NotEmpty(t, p.Kept)
			assert.Equal(t, tc.want, p.Kept[0].Kind)
			assert.Contains(t, p.Kept[0].Detail, tc.says)
			assert.Equal(t, was, f.run(f.root, "-C", filepath.Join(f.root, "remotes", "app.git"), "for-each-ref"), "the remote is as it was")
		})
	}
}

func TestPublishStoppedIsAnErrorNotAReason(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "app")
	wt := f.create("7", []string{"app"}, "app")[0]
	f.commit(wt.Path, "a", "work")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := f.m.Publish(ctx, wt.Ticket, wt, false)
	require.ErrorIs(t, err, context.Canceled)
}

func TestPublishRefusesAnotherTicketsWorktree(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "app")
	wt := f.create("7", []string{"app"}, "app")[0]
	_, err := f.m.Publish(context.Background(), "8", wt, false)
	require.ErrorIs(t, err, ErrNotOurs)
}

// A branch the agent cut under a name of its own is the ticket's because it
// is recorded, and published as its others are: pushed, and pushed again
// when the remote has lost it. Another store's ticket of the same number
// has slop-bot/t7/work on the remote; it is no branch of this one's.
func TestPublishPushesARecordedBranchOutsideThePrefix(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "app")
	f.names.store = "sabc1234567"
	wt := f.create("7", []string{"app"}, "app")[0]
	require.Equal(t, "slop-bot/sabc1234567/t7/work", wt.Branch)
	f.run(wt.Path, "checkout", "-q", "-b", "fix/parser")
	require.NoError(t, f.names.Record(context.Background(), "7", "app", "fix/parser"))
	tip := f.commit(wt.Path, "a", "work on a branch of its own")
	other := f.commit(f.repos["app"], "o", "another store's ticket 7")
	f.run(f.repos["app"], "push", "-q", "origin", other+":refs/heads/slop-bot/t7/work")
	f.run(f.repos["app"], "reset", "-q", "--hard", "HEAD~1")
	wt.Branch = "fix/parser"

	p := f.publish(wt, false)
	assert.Empty(t, p.Kept)
	assert.Equal(t, []string{"fix/parser"}, p.Pushed)
	assert.Equal(t, tip, f.onRemote("app", "fix/parser"))

	remote := f.run(f.repos["app"], "remote", "get-url", "origin")
	f.run(remote, "update-ref", "-d", "refs/heads/fix/parser")
	p = f.publish(wt, false)
	assert.Empty(t, p.Kept)
	assert.Equal(t, []string{"fix/parser"}, p.Pushed, "the only copy is pushed again")
	assert.Equal(t, tip, f.onRemote("app", "fix/parser"))
	assert.Equal(t, other, f.onRemote("app", "slop-bot/t7/work"), "another store's branch is left as it is")
	assert.NotContains(t, p.Remote, "slop-bot/t7/work")
}

// An agent that puts its worktree on main has main recorded as a branch it
// was on. main is still no ticket's: publishing pushes nothing to it, and
// cleaning up leaves it.
func TestTheDefaultBranchIsNoTicketsBranch(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "app")
	wt := f.create("7", []string{"app"}, "app")[0]
	main := f.run(f.repos["app"], "rev-parse", "main")
	f.run(f.repos["app"], "checkout", "-q", "--detach")
	f.run(wt.Path, "checkout", "-q", "main")
	require.NoError(t, f.names.Record(context.Background(), "7", "app", "main"))
	f.commit(wt.Path, "a", "a commit on main, in the ticket's worktree")
	wt.Branch = "main"

	p := f.publish(wt, false)
	assert.NotContains(t, p.Pushed, "main")
	assert.Equal(t, main, f.onRemote("app", "main"), "nothing is pushed to the default branch")
	assert.NotContains(t, p.Remote, "main")
}

// With origin/HEAD unset, the default is the branch the repo's checkout is
// on (base), and main and master are never a ticket's either.
func TestTheDefaultBranchIsNoTicketsBranchWithNoOriginHEAD(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "app")
	wt := f.create("7", []string{"app"}, "app")[0]
	repo := f.repos["app"]
	f.run(repo, "symbolic-ref", "-d", "refs/remotes/origin/HEAD")
	f.run(repo, "checkout", "-q", "-b", "trunk")
	ctx := context.Background()
	for _, b := range []string{"trunk", "main", "master", "fix-it"} {
		require.NoError(t, f.names.Record(ctx, "7", "app", b))
	}

	got, err := f.m.branches(ctx, "7", "app", repo)
	require.NoError(t, err)
	assert.True(t, got.Has(wt.Branch))
	assert.True(t, got.Has("fix-it"), "a recorded branch of the ticket's own")
	for _, b := range []string{"trunk", "main", "master"} {
		assert.False(t, got.Has(b), b)
	}
}
