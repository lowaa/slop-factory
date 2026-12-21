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

const (
	workBranch = "slop-bot/t9/work"
	prURL      = "https://forge.example/o/a/pull/5"
)

// review has the forge answer that branch's review is in state, ending at
// head and merging into main.
func (f *fixture) review(branch string, state forge.State, head string) *forge.Review {
	rv := &forge.Review{URL: prURL, Number: 5, State: state, Branch: branch, Head: head, Base: "main"}
	if f.forge.byBranch == nil {
		f.forge.byBranch = map[string]*forge.Review{}
	}
	f.forge.byBranch[branch] = rv
	return rv
}

// onMain has the user's checkout of the repo do something on main, and push
// it: how a merge made elsewhere reaches origin/main.
func (f *fixture) onMain(wt *Worktree, do func(repo string)) {
	f.t.Helper()
	do(wt.RepoPath)
	f.run(wt.RepoPath, "push", "-q", "origin", "main")
}

func (f *fixture) squash(wt *Worktree, branch string) {
	f.t.Helper()
	f.onMain(wt, func(repo string) {
		f.run(repo, "merge", "-q", "--squash", branch)
		f.run(repo, "commit", "-q", "-m", "squashed")
	})
}

// twoCommits is the usual branch: two commits, the second changing what the
// first wrote.
func (f *fixture) twoCommits(wt *Worktree) (tip string) {
	f.t.Helper()
	f.commit(wt.Path, "work", "first")
	return f.commit(wt.Path, "work", "second")
}

func TestCleanupTellsLandedWorkFromLeftovers(t *testing.T) {
	t.Parallel()
	merged := "merged by PR #5 (" + prURL + ")"
	const inMain = "everything in it is already in origin/main"
	tests := []struct {
		name    string
		arrange func(f *fixture, wt *Worktree)
		// landed is each landing's detail; kept each reason's. With kept the
		// worktree stays.
		landed, kept []string
	}{
		{
			name: "squash-merged, and main has moved the same lines since",
			arrange: func(f *fixture, wt *Worktree) {
				f.review(workBranch, forge.StateMerged, f.twoCommits(wt))
				f.squash(wt, workBranch)
				f.onMain(wt, func(repo string) { f.commit(repo, "work", "moved on") })
			},
			landed: []string{"branch " + workBranch + ": " + merged},
		},
		{
			// origin/main as last fetched doesn't have the merge yet.
			name: "merged on the forge, not fetched",
			arrange: func(f *fixture, wt *Worktree) {
				f.review(workBranch, forge.StateMerged, f.twoCommits(wt))
			},
			landed: []string{"branch " + workBranch + ": " + merged},
		},
		{
			name: "behind the merged PR's head",
			arrange: func(f *fixture, wt *Worktree) {
				head := f.twoCommits(wt)
				f.review(workBranch, forge.StateMerged, head)
				f.run(wt.Path, "reset", "-q", "--hard", "HEAD^")
			},
			landed: []string{"branch " + workBranch + ": " + merged},
		},
		{
			name: "rebased and merged, with no PR",
			arrange: func(f *fixture, wt *Worktree) {
				f.twoCommits(wt)
				f.onMain(wt, func(repo string) {
					f.commit(repo, "other", "someone else's")
					f.run(repo, "cherry-pick", "main.."+workBranch)
				})
			},
			landed: []string{"branch " + workBranch + ": " + inMain},
		},
		{
			name: "merged with a merge commit",
			arrange: func(f *fixture, wt *Worktree) {
				f.twoCommits(wt)
				f.onMain(wt, func(repo string) { f.run(repo, "merge", "-q", "--no-ff", "-m", "merge", workBranch) })
			},
		},
		{
			// How a public repo's PR ends when it is squash-merged by hand.
			name: "squash-merged by hand, its PR closed",
			arrange: func(f *fixture, wt *Worktree) {
				f.review(workBranch, forge.StateClosed, f.twoCommits(wt))
				f.squash(wt, workBranch)
			},
			landed: []string{"branch " + workBranch + ": " + inMain},
		},
		{
			name: "a backup from before a rebase, its content in main",
			arrange: func(f *fixture, wt *Worktree) {
				f.twoCommits(wt)
				f.run(wt.Path, "branch", "slop-bot/t9/backup-1")
				f.onMain(wt, func(repo string) { f.commit(repo, "other", "someone else's") })
				f.run(wt.Path, "rebase", "-q", "origin/main")
				f.review(workBranch, forge.StateMerged, f.run(wt.Path, "rev-parse", "HEAD"))
				f.squash(wt, workBranch)
			},
			landed: []string{"branch slop-bot/t9/backup-1: " + inMain, "branch " + workBranch + ": " + merged},
		},
		{
			name: "a backup of what another branch's PR merged",
			arrange: func(f *fixture, wt *Worktree) {
				f.commit(wt.Path, "work", "first")
				f.run(wt.Path, "branch", "slop-bot/t9/backup-1")
				f.review(workBranch, forge.StateMerged, f.commit(wt.Path, "work", "second"))
			},
			landed: []string{"branch slop-bot/t9/backup-1: " + merged, "branch " + workBranch + ": " + merged},
		},
		{
			name: "a detached HEAD at what the PR merged",
			arrange: func(f *fixture, wt *Worktree) {
				f.review(workBranch, forge.StateMerged, f.twoCommits(wt))
				f.run(wt.Path, "switch", "-q", "--detach")
			},
			landed: []string{"branch " + workBranch + ": " + merged, "detached HEAD "},
		},
		{
			name: "a backup holding work the merged PR left out is kept",
			arrange: func(f *fixture, wt *Worktree) {
				f.review(workBranch, forge.StateMerged, f.twoCommits(wt))
				f.run(wt.Path, "switch", "-q", "-c", "slop-bot/t9/backup-1")
				f.commit(wt.Path, "dropped", "left out")
				f.squash(wt, workBranch)
			},
			landed: []string{"branch " + workBranch + ": " + merged},
			kept:   []string{"branch slop-bot/t9/backup-1 has 3 commits on no remote, not in origin/main, and no merged PR"},
		},
		{
			name: "more work on top of the merged PR is kept",
			arrange: func(f *fixture, wt *Worktree) {
				f.review(workBranch, forge.StateMerged, f.twoCommits(wt))
				f.squash(wt, workBranch)
				f.commit(wt.Path, "extra", "extra work")
			},
			kept: []string{"branch " + workBranch + " has 3 commits on no remote, not in origin/main, 1 of them not in its merged PR #5 either (" + prURL + ")"},
		},
		{
			name: "a merged PR ending at a commit the repo doesn't have is kept",
			arrange: func(f *fixture, wt *Worktree) {
				f.twoCommits(wt)
				f.review(workBranch, forge.StateMerged, "1234567890123456789012345678901234567890")
			},
			kept: []string{"branch " + workBranch + " has 2 commits on no remote, not in origin/main: its merged PR #5 ends at " +
				"1234567890123456789012345678901234567890, a commit this repo doesn't have, so they couldn't be compared (" + prURL + ")"},
		},
		{
			name: "a merged PR whose head isn't a commit id is kept",
			arrange: func(f *fixture, wt *Worktree) {
				f.twoCommits(wt)
				f.review(workBranch, forge.StateMerged, "--not-an-id")
			},
			kept: []string{"branch " + workBranch + " has 2 commits on no remote, not in origin/main: its merged PR #5 ends at --not-an-id, " +
				"a commit this repo doesn't have"},
		},
		{
			// git can't be told to override it, so nothing is compared.
			name: "a merge driver whose name can't be overridden keeps the work",
			arrange: func(f *fixture, wt *Worktree) {
				f.twoCommits(wt)
				f.squash(wt, workBranch)
				f.run(wt.RepoPath, "config", "merge.a=b.driver", "true")
			},
			kept: []string{"branch " + workBranch + " has 2 commits on no remote, couldn't compare it with origin/main: " +
				`worktree: can't override the merge driver "merge.a=b.driver"`},
		},
		{
			name: "merged into another branch is kept",
			arrange: func(f *fixture, wt *Worktree) {
				f.review(workBranch, forge.StateMerged, f.twoCommits(wt)).Base = "stack"
			},
			kept: []string{"branch " + workBranch + " has 2 commits on no remote, not in origin/main: its PR #5 was merged into stack (" + prURL + ")"},
		},
		{
			name: "a PR closed without merging is kept",
			arrange: func(f *fixture, wt *Worktree) {
				f.review(workBranch, forge.StateClosed, f.twoCommits(wt))
			},
			kept: []string{"branch " + workBranch + " has 2 commits on no remote, not in origin/main: its PR #5 was closed, not merged (" + prURL + ")"},
		},
		{
			name: "an open PR is kept, even with its content in main",
			arrange: func(f *fixture, wt *Worktree) {
				f.review(workBranch, forge.StateOpen, f.twoCommits(wt))
				f.squash(wt, workBranch)
			},
			kept: []string{"branch " + workBranch + " has 2 commits on no remote, not in origin/main: its PR #5 is still open (" + prURL +
				"); its newest commit's changes are already in origin/main"},
		},
		{
			name: "a failed forge lookup keeps what would have landed",
			arrange: func(f *fixture, wt *Worktree) {
				f.review(workBranch, forge.StateMerged, f.twoCommits(wt))
				f.squash(wt, workBranch)
				f.forge.err = errors.New("gh: not signed in")
			},
			kept: []string{"branch " + workBranch + " has 2 commits on no remote, not in origin/main, and whether a PR merged it couldn't be " +
				"checked (gh: not signed in); its newest commit's changes are already in origin/main"},
		},
		{
			name: "merged, then reverted on main, with no PR is kept",
			arrange: func(f *fixture, wt *Worktree) {
				f.twoCommits(wt)
				f.squash(wt, workBranch)
				f.onMain(wt, func(repo string) { f.run(repo, "revert", "--no-edit", "HEAD") })
			},
			kept: []string{"branch " + workBranch + " has 2 commits on no remote, not in origin/main, and no merged PR"},
		},
		{
			name: "a history unrelated to main's is kept",
			arrange: func(f *fixture, wt *Worktree) {
				f.run(wt.Path, "switch", "-q", "--orphan", "slop-bot/t9/fresh")
				f.commit(wt.Path, "work", "unrelated")
			},
			kept: []string{"branch slop-bot/t9/fresh has 1 commit on no remote, couldn't compare it with origin/main: "},
		},
		{
			// The driver leaves main's file as it is, so a merge using it
			// would change nothing.
			name: "work a custom merge driver would drop is kept",
			arrange: func(f *fixture, wt *Worktree) {
				f.onMain(wt, func(repo string) {
					f.commit(repo, "work", "base")
					f.commit(repo, ".gitattributes", "work merge=ours")
				})
				f.run(wt.Path, "reset", "-q", "--hard", "origin/main")
				f.commit(wt.Path, "work", "the branch's")
				f.onMain(wt, func(repo string) { f.commit(repo, "work", "main's") })
				f.run(wt.RepoPath, "config", "merge.ours.driver", "true")
			},
			kept: []string{"branch " + workBranch + " has 1 commit on no remote, not in origin/main, and no merged PR"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, "a")
			wt := f.create("9", []string{"a"}, "a")[0]
			tc.arrange(f, wt)
			refs := f.run(wt.RepoPath, "for-each-ref")

			found, err := f.m.Check(context.Background(), "9", wt)
			require.NoError(t, err)
			assertDetails(t, tc.kept, found.Reasons, func(r Reason) string { return r.Detail })
			assertDetails(t, tc.landed, found.Landed, func(l Landing) string { return l.Detail })
			assert.Equal(t, refs, f.run(wt.RepoPath, "for-each-ref"), "Check changed a ref")

			r := f.m.Cleanup(context.Background(), "9", []*Worktree{wt})[0]
			require.NoError(t, r.Err)
			assert.Equal(t, found.Reasons, r.Reasons)
			assert.Equal(t, found.Landed, r.Landed)
			assert.Equal(t, tc.kept == nil, r.Removed)
			assert.Equal(t, tc.kept != nil, onDisk(t, wt.Path))
			assert.Equal(t, tc.kept != nil, f.branchExists("a", workBranch))
			for _, l := range r.Landed {
				assert.True(t, f.reachableObject("a", l.Commit), "the commit named is the way back")
			}
		})
	}
}

// assertDetails checks each of got's details starts with want's, in order:
// git's own wording, and commit ids, may follow.
func assertDetails[T any](t *testing.T, want []string, got []T, detail func(T) string) {
	t.Helper()
	require.Len(t, got, len(want), "%v", got)
	for i := range want {
		assert.Contains(t, detail(got[i]), want[i])
		assert.Equal(t, want[i], detail(got[i])[:len(want[i])])
	}
}

// reachableObject reports whether the repo still has the commit oid.
func (f *fixture) reachableObject(repo, oid string) bool {
	_, err := f.git.Run(context.Background(), f.repos[repo], "cat-file", "-e", oid+"^{commit}")
	return err == nil
}

// Landed work doesn't excuse the rest: files nobody committed still keep the
// worktree, and its branches with it.
func TestLandedWorkWithUncommittedFilesIsKept(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("9", []string{"a"}, "a")[0]
	f.review(workBranch, forge.StateMerged, f.twoCommits(wt))
	f.write(wt.Path, "notes", "x")

	r := f.m.Cleanup(context.Background(), "9", []*Worktree{wt})[0]
	require.NoError(t, r.Err)
	assert.False(t, r.Removed)
	assert.Equal(t, []ReasonKind{Untracked}, kinds(r.Reasons))
	assert.Len(t, r.Landed, 1)
	assert.True(t, f.branchExists("a", workBranch))
}

// The forge is asked only when some commit needs explaining, and then once,
// about every branch: a backup may have landed through another's review.
func TestTheForgeIsAskedOnceAndOnlyWhenNeeded(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("9", []string{"a"}, "a")[0]
	_, err := f.m.Check(context.Background(), "9", wt)
	require.NoError(t, err)
	assert.Empty(t, f.forge.asked)

	f.twoCommits(wt)
	f.run(wt.Path, "branch", "slop-bot/t9/backup-1")
	f.run(wt.Path, "switch", "-q", "-c", "fix-ci")
	_, err = f.m.Check(context.Background(), "9", wt)
	require.NoError(t, err)
	assert.Equal(t, [][]string{{"slop-bot/t9/backup-1", workBranch, "fix-ci"}}, f.forge.asked)
}

// A deleted worktree's branches are judged the same way.
func TestLandedWorkOfADeletedWorktreeIsCleanedUp(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("9", []string{"a"}, "a")[0]
	tip := f.twoCommits(wt)
	f.review(workBranch, forge.StateMerged, tip)
	require.NoError(t, os.RemoveAll(filepath.Clean(wt.Path)))

	r := f.m.Cleanup(context.Background(), "9", []*Worktree{wt})[0]
	require.NoError(t, r.Err)
	assert.True(t, r.Removed)
	assert.False(t, f.branchExists("a", workBranch))
	require.Len(t, r.Landed, 1)
	assert.Equal(t, tip, r.Landed[0].Commit)
}
