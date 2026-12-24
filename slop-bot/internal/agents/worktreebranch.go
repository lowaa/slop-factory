package agents

import (
	"context"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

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
	for _, a := range kept {
		m.reconcileAgentWorktrees(ctx, a)
	}
}

func (m *Manager) reconcileAgentWorktrees(ctx context.Context, a *state.Agent) {
	for i, wt := range m.worktreesOf(a) {
		branch, err := m.opts.Worktrees.CurrentBranch(ctx, wt)
		if err != nil {
			if ctx.Err() == nil {
				m.opts.Logger.Debug("agents: reading the branch a worktree is on", "agent", a.ID, "repo", wt.Repo, "err", err)
			}
			continue
		}
		// A worktree mid-rebase (or detached) is on no branch: keep the
		// last recorded branch rather than clearing it.
		if branch == "" || branch == a.Worktrees[i].Branch {
			continue
		}
		if err := m.opts.State.Agents.SetWorktreeBranch(ctx, a.ID, wt.Repo, a.Worktrees[i].Branch, branch); err != nil {
			if ctx.Err() == nil {
				m.opts.Logger.Warn("agents: recording the branch a worktree is on", "agent", a.ID, "repo", wt.Repo, "branch", branch, "err", err)
			}
		}
	}
}
