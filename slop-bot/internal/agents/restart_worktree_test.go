package agents_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx/gitxtest"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// A daemon restart with an active ticket whose ended agent kept a worktree on
// another ticket's branch, but whose recorded branch is stale, leaves the
// worktree on its path, branch and HEAD with its uncommitted work, and
// records the branch it is actually on. The fake cleanup/create assertions guard that the restart
// ran neither, the git assertions check the on-disk worktree is untouched,
// and the record assertion guards reconciliation at Start. The worktree
// package tests cover the real ensure/recover/reAdd path.
func TestRestartKeepsAWorktreesBranchAndUpdatesTheRecord(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.file("t", func(nt *tickets.NewTicket) { nt.Assignee = "" })
	ctx := context.Background()
	repo := filepath.Join(filepath.Dir(f.wts.dir), "repo")
	path := filepath.Join(f.cfg.WorkspaceDir, "t"+string(tk.ID)+"-app")
	require.NoError(t, os.MkdirAll(repo, 0o700))
	g := gitxtest.New(t)
	run := func(dir string, args ...string) string {
		t.Helper()
		out, err := g.Run(ctx, dir, args...)
		require.NoError(t, err, strings.Join(args, " "))
		return strings.TrimSpace(out)
	}
	run(repo, "init", "-q", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "README"), []byte("base\n"), 0o600))
	run(repo, "add", "-A")
	run(repo, "commit", "-q", "-m", "base")
	run(repo, "worktree", "add", "-q", "-b", "slop-bot/t2/part3b", path)
	require.NoError(t, os.WriteFile(filepath.Join(path, "work.txt"), []byte("unpushed\n"), 0o600))
	run(path, "add", "-A")
	run(path, "commit", "-q", "-m", "unpushed work")
	head := run(path, "rev-parse", "HEAD")
	require.NoError(t, os.WriteFile(filepath.Join(path, "dirty.txt"), []byte("uncommitted\n"), 0o600))

	_, err := f.state.Agents.Create(ctx, &state.NewAgent{
		ID: "t3-live", Ticket: tk.ID, Harness: "claude-code", Driver: "rpc", Pool: state.PoolNormal,
		State: state.StateWorking, TokenHash: control.HashToken("token-t3-live"),
		Worktrees: []state.Worktree{{Repo: "app", Path: path, Branch: "slop-bot/t3/work", Primary: true}},
	})
	require.NoError(t, err)
	_, err = f.state.Agents.SetState(ctx, &state.Transition{Agent: "t3-live", To: state.StateDone})
	require.NoError(t, err)
	f.wts.mu.Lock()
	f.wts.onDisk = []*worktree.Worktree{{Ticket: tk.ID, Repo: "app", RepoPath: repo, Path: path, Branch: "slop-bot/t2/part3b"}}
	f.wts.describe = func(wt *worktree.Worktree) (*worktree.Description, error) {
		out, err := g.Run(ctx, wt.Path, "branch", "--show-current")
		return &worktree.Description{Branch: strings.TrimSpace(out), Base: "origin/main"}, err
	}
	f.wts.mu.Unlock()

	f.restartWith(nil)
	f.pass()
	f.mgr.WaitStarts()

	assert.Equal(t, "slop-bot/t2/part3b", run(path, "branch", "--show-current"))
	assert.Equal(t, head, run(path, "rev-parse", "HEAD"))
	content, err := os.ReadFile(filepath.Join(path, "dirty.txt"))
	require.NoError(t, err)
	assert.Equal(t, "uncommitted\n", string(content))
	assert.Contains(t, run(path, "status", "--porcelain"), "dirty.txt")
	assert.Empty(t, f.wts.cleanups.all())
	assert.Empty(t, f.wts.removed.all())
	assert.Empty(t, f.wts.created.all())

	kept, err := f.state.Agents.WithWorktrees(ctx)
	require.NoError(t, err)
	require.Len(t, kept, 1)
	require.Len(t, kept[0].Worktrees, 1)
	assert.Equal(t, ident.AgentID("t3-live"), kept[0].ID)
	assert.Equal(t, path, kept[0].Worktrees[0].Path)
	assert.Equal(t, "slop-bot/t2/part3b", kept[0].Worktrees[0].Branch)
	assert.False(t, f.ticket(tk.ID).Status.Terminal())
}

// An agent that switches branch while it runs is picked up by the periodic
// reconcile pass too, not only at start.
func TestPeriodicReconcileUpdatesTheRecordedBranch(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	_, a := f.working("t")
	require.Len(t, a.Worktrees, 1)
	ctx := context.Background()
	require.NoError(t, f.state.Agents.SetWorktreeBranch(ctx, a.ID, a.Worktrees[0].Repo, a.Worktrees[0].Branch, "slop-bot/t3/work"))
	require.NoError(t, f.state.Agents.AddWorktree(ctx, a.ID, &state.Worktree{
		Repo: "other", Path: a.Worktrees[0].Path + "-other", Branch: "slop-bot/t1/other",
	}))
	f.wts.mu.Lock()
	f.wts.describe = func(wt *worktree.Worktree) (*worktree.Description, error) {
		if wt.Repo == "other" {
			return &worktree.Description{Branch: "slop-bot/t1/other", Base: "origin/main"}, nil
		}
		return &worktree.Description{Branch: "slop-bot/t2/part3b", Base: "origin/main"}, nil
	}
	f.wts.mu.Unlock()
	f.mgr.ReconcilePass(ctx)

	kept, err := f.state.Agents.WithWorktrees(ctx)
	require.NoError(t, err)
	require.Len(t, kept, 1)
	require.Len(t, kept[0].Worktrees, 2)
	assert.Equal(t, a.ID, kept[0].ID)
	assert.Equal(t, "slop-bot/t2/part3b", kept[0].Worktrees[0].Branch)
	assert.Equal(t, "slop-bot/t1/other", kept[0].Worktrees[1].Branch, "the other repo is untouched")

	// An error reading a worktree leaves its recorded branch alone.
	f.wts.mu.Lock()
	f.wts.describe = func(*worktree.Worktree) (*worktree.Description, error) {
		return nil, errors.New("worktree gone")
	}
	f.wts.mu.Unlock()
	f.mgr.ReconcilePass(ctx)
	kept, err = f.state.Agents.WithWorktrees(ctx)
	require.NoError(t, err)
	require.Len(t, kept[0].Worktrees, 2)
	assert.Equal(t, "slop-bot/t2/part3b", kept[0].Worktrees[0].Branch)

	// A worktree on no branch (detached, or mid-rebase) keeps its record.
	f.wts.mu.Lock()
	f.wts.describe = func(wt *worktree.Worktree) (*worktree.Description, error) {
		if wt.Repo == "other" {
			return &worktree.Description{Branch: "slop-bot/t1/other", Base: "origin/main"}, nil
		}
		return &worktree.Description{Base: "origin/main"}, nil
	}
	f.wts.mu.Unlock()
	f.mgr.ReconcilePass(ctx)
	kept, err = f.state.Agents.WithWorktrees(ctx)
	require.NoError(t, err)
	require.Len(t, kept[0].Worktrees, 2)
	assert.Equal(t, "slop-bot/t2/part3b", kept[0].Worktrees[0].Branch)
	assert.Equal(t, "slop-bot/t1/other", kept[0].Worktrees[1].Branch)
}

// A real worktree stopped mid-rebase has a detached HEAD and no current
// branch; the periodic pass must leave its recorded branch alone.
func TestMidRebaseWorktreeKeepsItsRecordedBranch(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.file("t", func(nt *tickets.NewTicket) { nt.Assignee = "" })
	ctx := context.Background()
	repo := filepath.Join(filepath.Dir(f.wts.dir), "repo")
	path := filepath.Join(f.cfg.WorkspaceDir, "t"+string(tk.ID)+"-app")
	require.NoError(t, os.MkdirAll(repo, 0o700))
	g := gitxtest.New(t)
	run := func(dir string, args ...string) string {
		t.Helper()
		out, err := g.Run(ctx, dir, args...)
		require.NoError(t, err, strings.Join(args, " "))
		return strings.TrimSpace(out)
	}
	run(repo, "init", "-q", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "file.txt"), []byte("base\n"), 0o600))
	run(repo, "add", "-A")
	run(repo, "commit", "-q", "-m", "base")
	run(repo, "worktree", "add", "-q", "-b", "slop-bot/t2/part3b", path)
	require.NoError(t, os.WriteFile(filepath.Join(path, "file.txt"), []byte("branch side\n"), 0o600))
	run(path, "add", "-A")
	run(path, "commit", "-q", "-m", "branch side")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "file.txt"), []byte("main side\n"), 0o600))
	run(repo, "add", "-A")
	run(repo, "commit", "-q", "-m", "main side")
	out, err := g.Run(ctx, path, "rebase", "main")
	require.Error(t, err, "the rebase stops on the conflict")
	_ = out
	assert.Empty(t, run(path, "branch", "--show-current"), "a worktree mid-rebase has no current branch")
	assert.DirExists(t, filepath.Join(repo, ".git", "worktrees", filepath.Base(path), "rebase-merge"),
		"the worktree is really stopped mid-rebase")

	_, err = f.state.Agents.Create(ctx, &state.NewAgent{
		ID: "t3-rebasing", Ticket: tk.ID, Harness: "claude-code", Driver: "rpc", Pool: state.PoolNormal,
		State: state.StateWorking, TokenHash: control.HashToken("token-t3-rebasing"),
		Worktrees: []state.Worktree{{Repo: "app", Path: path, Branch: "slop-bot/t2/part3b", Primary: true}},
	})
	require.NoError(t, err)
	_, err = f.state.Agents.SetState(ctx, &state.Transition{Agent: "t3-rebasing", To: state.StateDone})
	require.NoError(t, err)
	f.wts.mu.Lock()
	f.wts.describe = func(wt *worktree.Worktree) (*worktree.Description, error) {
		out, err := g.Run(ctx, wt.Path, "branch", "--show-current")
		return &worktree.Description{Branch: strings.TrimSpace(out), Base: "origin/main"}, err
	}
	f.wts.mu.Unlock()
	f.mgr.ReconcilePass(ctx)

	kept, err := f.state.Agents.WithWorktrees(ctx)
	require.NoError(t, err)
	require.Len(t, kept, 1)
	require.Len(t, kept[0].Worktrees, 1)
	assert.Equal(t, "slop-bot/t2/part3b", kept[0].Worktrees[0].Branch)
}
