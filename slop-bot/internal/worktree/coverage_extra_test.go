package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
)

func TestAttachExistingRefusalNamesRecordedOrUnrecordedBranch(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	ctx := context.Background()
	op, err := f.m.op(ctx, f.repos["a"])
	require.NoError(t, err)
	wt := &Worktree{Ticket: "3", Repo: "a", Path: filepath.Join(f.ws, "missing"), RepoPath: f.repos["a"]}

	err = f.m.attachExisting(ctx, op, wt, "slop-bot/t2/gone", true)
	require.ErrorIs(t, err, ErrBranchRefused)
	assert.Contains(t, err.Error(), "recorded branch slop-bot/t2/gone no longer exists")
	assert.Contains(t, err.Error(), f.m.resumePath("3", "a"))

	err = f.m.attachExisting(ctx, op, wt, "slop-bot/t2/gone", false)
	require.ErrorIs(t, err, ErrBranchRefused)
	assert.Contains(t, err.Error(), "remote-tracking branch")
}

func TestPointAtAttachedBranchRollsBackWhenBranchVanishesOrMoves(t *testing.T) {
	t.Parallel()
	t.Run("vanished", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, "a")
		ctx := context.Background()
		repo := f.repos["a"]
		head := f.run(repo, "rev-parse", "HEAD")
		path := filepath.Join(f.ws, "attach-vanished")
		require.NoError(t, os.MkdirAll(f.ws, 0o700))
		f.run(repo, "worktree", "add", "-q", "--detach", path, head)
		op, err := f.m.op(ctx, repo)
		require.NoError(t, err)
		wt := &Worktree{Ticket: "3", Repo: "a", Path: path, RepoPath: repo}
		err = f.m.pointAtAttachedBranch(ctx, op, wt, "slop-bot/t2/gone", head, func() error {
			return ErrBranchRefused
		})
		require.ErrorIs(t, err, ErrBranchRefused)
		assert.False(t, onDisk(t, path), "the half-attached worktree is rolled back")
	})

	t.Run("moved", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, "a")
		ctx := context.Background()
		repo := f.repos["a"]
		head := f.run(repo, "rev-parse", "HEAD")
		f.run(repo, "branch", "slop-bot/t2/part3b", head)
		path := filepath.Join(f.ws, "attach-moved")
		require.NoError(t, os.MkdirAll(f.ws, 0o700))
		f.run(repo, "worktree", "add", "-q", "--detach", path, head)
		op, err := f.m.op(ctx, repo)
		require.NoError(t, err)
		wt := &Worktree{Ticket: "3", Repo: "a", Path: path, RepoPath: repo}
		err = f.m.pointAtAttachedBranch(ctx, op, wt, "slop-bot/t2/part3b", strings.Repeat("a", 40), func() error {
			return errors.New("unused")
		})
		require.ErrorIs(t, err, ErrBranchRefused)
		assert.Contains(t, err.Error(), "moved while attaching it")
		assert.False(t, onDisk(t, path), "the half-attached worktree is rolled back")
	})

	t.Run("not a repo, and not a worktree", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, "a")
		ctx := context.Background()
		repo := f.repos["a"]
		head := f.run(repo, "rev-parse", "HEAD")
		f.run(repo, "branch", "slop-bot/t2/part3b", head)
		op, err := f.m.op(ctx, repo)
		require.NoError(t, err)

		badRepo := &Worktree{Ticket: "3", Repo: "a", Path: filepath.Join(f.ws, "nowhere"),
			RepoPath: filepath.Join(f.root, "no-such-repo")}
		err = f.m.pointAtAttachedBranch(ctx, op, badRepo, "slop-bot/t2/part3b", head, func() error { return nil })
		require.Error(t, err, "reading the branch from a missing repo fails")

		require.NoError(t, os.MkdirAll(f.ws, 0o700))
		path := filepath.Join(f.ws, "plain-dir")
		require.NoError(t, os.MkdirAll(path, 0o700))
		wt := &Worktree{Ticket: "3", Repo: "a", Path: path, RepoPath: repo}
		err = f.m.pointAtAttachedBranch(ctx, op, wt, "slop-bot/t2/part3b", head, func() error { return nil })
		require.Error(t, err, "pointing a plain directory's HEAD at the branch fails")
	})
}

func TestFinishPopulatingRefusesMissingOrCheckedOutBranch(t *testing.T) {
	t.Parallel()
	t.Run("missing branch", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, "a")
		ctx := context.Background()
		repo := f.repos["a"]
		base := f.run(repo, "rev-parse", "HEAD")
		require.NoError(t, os.MkdirAll(f.ws, 0o700))
		path := filepath.Join(f.ws, "pop-missing")
		f.run(repo, "worktree", "add", "-q", "--detach", "--lock", "--reason", lockPopulating, path, base)
		require.NoError(t, f.m.writeResume("3", "a", &resume{Branch: "slop-bot/t2/gone"}))
		op, err := f.m.op(ctx, repo)
		require.NoError(t, err)
		wt := &Worktree{Ticket: "3", Repo: "a", Path: path, RepoPath: repo}
		_, _, err = f.m.finishPopulating(ctx, op, wt, &registration{path: path})
		require.ErrorIs(t, err, ErrBranchRefused)
		assert.Contains(t, err.Error(), "interrupted checkout's recorded branch slop-bot/t2/gone no longer exists")
	})

	t.Run("checked out elsewhere", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, "a")
		ctx := context.Background()
		repo := f.repos["a"]
		branch := "slop-bot/t2/part3b"
		f.run(repo, "switch", "-q", "-c", branch)
		base := f.run(repo, "rev-parse", "HEAD")
		require.NoError(t, os.MkdirAll(f.ws, 0o700))
		path := filepath.Join(f.ws, "pop-checked-out")
		f.run(repo, "worktree", "add", "-q", "--detach", "--lock", "--reason", lockPopulating, path, base)
		require.NoError(t, f.m.writeResume("3", "a", &resume{Branch: branch}))
		op, err := f.m.op(ctx, repo)
		require.NoError(t, err)
		wt := &Worktree{Ticket: "3", Repo: "a", Path: path, RepoPath: repo}
		_, _, err = f.m.finishPopulating(ctx, op, wt, &registration{path: path})
		require.ErrorIs(t, err, ErrBranchRefused)
		assert.Contains(t, err.Error(), "already checked out in")
	})
}

func TestCreateBehindDefaultChecksItsForge(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T, review *forge.Review, reviewErr error) (*fixture, string) {
		t.Helper()
		f := newFixture(t, "a")
		wt := f.create("3", []string{"a"}, "a")[0]
		head := f.run(wt.Path, "rev-parse", "HEAD")
		require.NoError(t, os.RemoveAll(wt.Path))
		f.run(wt.RepoPath, "worktree", "prune")
		f.names.forget()
		f.commit(f.repos["a"], "README", "main moved on")
		f.run(f.repos["a"], "push", "-q", "origin", "main")
		f.run(f.repos["a"], "fetch", "-q", "origin")
		if review != nil {
			f.forge.byBranch = map[string]*forge.Review{"slop-bot/t3/work": review}
		}
		f.forge.err = reviewErr
		return f, head
	}

	t.Run("open PR is allowed", func(t *testing.T) {
		t.Parallel()
		f, head := setup(t, nil, nil)
		f.review("slop-bot/t3/work", forge.StateOpen, head)
		got := f.create("3", []string{"a"}, "a")[0]
		assert.Equal(t, "slop-bot/t3/work", got.Branch)
		assert.Equal(t, []string{"slop-bot/t3/work"}, f.forge.asked[0])
	})

	for _, state := range []forge.State{forge.StateMerged, forge.StateClosed} {
		t.Run(string(state)+" PR is refused", func(t *testing.T) {
			t.Parallel()
			f, head := setup(t, nil, nil)
			f.review("slop-bot/t3/work", state, head)
			_, err := f.m.Create(context.Background(), "3", []string{"a"}, "a")
			require.ErrorIs(t, err, ErrBranchRefused)
			assert.Contains(t, err.Error(), "behind the default branch and belongs to "+string(state)+" PR #5")
		})
	}

	t.Run("forge error is refused", func(t *testing.T) {
		t.Parallel()
		f, _ := setup(t, nil, errors.New("gh: not signed in"))
		_, err := f.m.Create(context.Background(), "3", []string{"a"}, "a")
		require.ErrorIs(t, err, ErrBranchRefused)
		assert.Contains(t, err.Error(), "whether it has a merged or closed PR couldn't be checked")
	})
}

func TestDefaultBranchCommitReportsADanglingOriginHead(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("3", []string{"a"}, "a")[0]
	require.NoError(t, os.RemoveAll(wt.Path))
	f.run(wt.RepoPath, "worktree", "prune")
	f.names.forget()
	f.run(f.repos["a"], "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/gone")

	_, err := f.m.Create(context.Background(), "3", []string{"a"}, "a")
	require.ErrorIs(t, err, ErrNoDefaultBranch)
}

func TestWithAttachMarkerCreatesKeepsAndCleansUpTheMarker(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	ctx := context.Background()
	wt := &Worktree{Ticket: "3", Repo: "a", Path: filepath.Join(f.ws, "x"), RepoPath: f.repos["a"]}
	marker := f.m.resumePath("3", "a")

	require.NoError(t, f.m.withAttachMarker(ctx, wt, "slop-bot/t2/part3b", func() error {
		assert.FileExists(t, marker)
		return nil
	}))
	assert.FileExists(t, marker, "a successful run leaves the marker for finishAdd to drop")
	require.NoError(t, os.Remove(marker))

	err := f.m.withAttachMarker(ctx, wt, "slop-bot/t2/part3b", func() error {
		assert.FileExists(t, marker)
		return errors.New("boom")
	})
	require.ErrorContains(t, err, "boom")
	assert.NoFileExists(t, marker, "a failed run drops the marker it created")

	require.NoError(t, f.m.writeResume("3", "a", &resume{Branch: "slop-bot/t2/existing"}))
	err = f.m.withAttachMarker(ctx, wt, "slop-bot/t2/new", func() error {
		res, rerr := f.m.readResume("3", "a")
		require.NoError(t, rerr)
		assert.Equal(t, "slop-bot/t2/existing", res.Branch, "an existing marker is not overwritten")
		return errors.New("boom")
	})
	require.ErrorContains(t, err, "boom")
	assert.FileExists(t, marker, "a marker that was already there is kept on failure")

	require.NoError(t, os.WriteFile(marker, []byte("{"), 0o600))
	err = f.m.withAttachMarker(ctx, wt, "slop-bot/t2/part3b", func() error { return nil })
	require.ErrorContains(t, err, "reading what to resume")
}

func TestBranchTipReportsAMissingBranch(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	_, err := f.m.branchTip(context.Background(), f.repos["a"], "slop-bot/t2/gone")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reading branch slop-bot/t2/gone")
}
