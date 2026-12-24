package agents

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// branchReadTimeout bounds one worktree's current-branch git read, so a
// missing or hung mount cannot stall Start or the scheduler for minutes.
const branchReadTimeout = 5 * time.Second

// reconcileWorktreeBranches brings each recorded worktree's branch up to
// date with the branch git shows it on. An agent can switch branch itself, so
// the recorded branch goes stale until something looks again.
func (m *Manager) reconcileWorktreeBranches(ctx context.Context) {
	kept, err := m.opts.State.Agents.WithWorktrees(ctx)
	if err != nil {
		if ctx.Err() == nil {
			m.opts.Logger.Warn("agents: listing recorded worktrees to check their branches", "err", err)
		}
		return
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, worktreeChecks)
	for _, a := range kept {
		for i, wt := range m.worktreesOf(a) {
			if _, err := os.Stat(wt.Path); err != nil {
				continue
			}
			slots <- struct{}{}
			rec := a.Worktrees[i]
			wg.Go(func() {
				defer func() { <-slots }()
				m.reconcileWorktreeBranch(ctx, a.ID, rec, wt)
			})
		}
	}
	wg.Wait()
}

func (m *Manager) reconcileWorktreeBranch(ctx context.Context, id ident.AgentID, rec state.Worktree, wt *worktree.Worktree) {
	rctx, cancel := context.WithTimeout(ctx, branchReadTimeout)
	defer cancel()
	branch, err := m.opts.Worktrees.CurrentBranch(rctx, wt)
	if err != nil {
		if ctx.Err() == nil {
			m.opts.Logger.Debug("agents: reading the branch a worktree is on", "agent", id, "repo", rec.Repo, "err", err)
		}
		return
	}
	// A worktree mid-rebase (or detached) is on no branch: keep the last
	// recorded branch rather than clearing it.
	if branch == "" || branch == rec.Branch {
		return
	}
	if err := m.opts.State.Agents.SetWorktreeBranch(ctx, id, rec.Repo, rec.Branch, branch); err != nil {
		if ctx.Err() == nil {
			m.opts.Logger.Warn("agents: recording the branch a worktree is on", "agent", id, "repo", rec.Repo, "branch", branch, "err", err)
		}
	}
}
