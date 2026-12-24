package worktree

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx"
)

// checkExistingBranch decides whether add may attach a worktree to branch,
// which exists, when no resume marker says the worktree was on it. One
// the ticket is recorded as having, or one under its store-named prefix,
// which no other store names a branch under, is the ticket's, unless it is
// another ticket's here (Branches.Others). Any other
// (a branch named as before store ids, which another store's ticket of the
// same number may have) must show it is current work (checkUnrecordedBranch).
func (m *Manager) checkExistingBranch(ctx context.Context, wt *Worktree, branch string) error {
	names, err := m.names.Branches(ctx, wt.Ticket, wt.Repo)
	if err != nil {
		return fmt.Errorf("worktree: reading ticket %s's branches: %w", wt.Ticket, err)
	}
	if names.Named && strings.HasPrefix(branch, names.Prefix) {
		return nil
	}
	if names.Others(branch) {
		// Seen on it or not, the ticket doesn't take another ticket's branch,
		// and that ticket's open PR on it isn't this ticket's current work.
		return m.refuseBranch(ctx, wt.RepoPath, branch, fmt.Sprintf("branch %s is another ticket's", branch))
	}
	if slices.Contains(names.Recorded, branch) {
		return nil
	}
	return m.checkUnrecordedBranch(ctx, wt, branch)
}

// checkUnrecordedBranch decides whether add may attach a worktree to an
// existing branch when nothing recorded which branch the ticket was on.
// A branch with no commits beyond the default branch is what a first
// checkout that failed leaves behind, so it is safe to use. Otherwise only
// an open PR on the branch shows it is the ticket's current work; the rest
// are refused, saying whether the branch holds commits not on any remote.
func (m *Manager) checkUnrecordedBranch(ctx context.Context, wt *Worktree, branch string) error {
	base, err := m.defaultBranchCommit(ctx, wt)
	if err != nil {
		return err
	}
	tip, err := m.branchTip(ctx, wt.RepoPath, branch)
	if err != nil {
		return err
	}
	if tip == base {
		m.logger.Info("using the unsuccessful first checkout's branch", "ticket", wt.Ticket, "repo", wt.Repo, "branch", branch)
		return nil
	}
	inDefault, err := m.ancestorOf(ctx, wt.RepoPath, tip, base)
	if err != nil {
		return fmt.Errorf("worktree: comparing branch %s with the default branch: %w", branch, err)
	}
	if !inDefault {
		return m.checkUnrecordedBeyondDefault(ctx, wt, branch)
	}
	return m.checkUnrecordedBehindDefault(ctx, wt, branch)
}

func (m *Manager) defaultBranchCommit(ctx context.Context, wt *Worktree) (string, error) {
	ref, err := m.base(ctx, wt.RepoPath)
	if err != nil {
		return "", err
	}
	out, err := m.git.Run(ctx, wt.RepoPath, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("worktree: resolving the default branch %s: %w", ref, err)
	}
	return strings.TrimSpace(out), nil
}

func (m *Manager) ancestorOf(ctx context.Context, repoPath, tip, base string) (bool, error) {
	_, err := m.git.Run(ctx, repoPath, "merge-base", "--is-ancestor", tip, base)
	if err == nil {
		return true, nil
	}
	if gitx.IsExit(err, 1) {
		return false, nil
	}
	return false, err
}

func (m *Manager) checkUnrecordedBeyondDefault(ctx context.Context, wt *Worktree, branch string) error {
	reviews, err := m.reviews.BranchReviews(ctx, wt.Repo, []string{branch})
	if err != nil {
		return m.refuseBranch(ctx, wt.RepoPath, branch,
			fmt.Sprintf("branch %s already exists with commits beyond the default branch and its PR couldn't be checked: %v", branch, err))
	}
	rv := reviews[branch]
	if rv == nil {
		return m.refuseBranch(ctx, wt.RepoPath, branch,
			fmt.Sprintf("branch %s already exists with commits beyond the default branch and has no open PR showing it is ticket %s's current work", branch, wt.Ticket))
	}
	if rv.State != forge.StateOpen {
		return m.refuseBranch(ctx, wt.RepoPath, branch,
			fmt.Sprintf("branch %s already exists with commits beyond the default branch and belongs to %s PR #%d (%s), not ticket %s's current work",
				branch, rv.State, rv.Number, rv.URL, wt.Ticket))
	}
	m.logger.Info("using the existing branch's open PR", "ticket", wt.Ticket, "repo", wt.Repo, "branch", branch, "pr", rv.Number)
	return nil
}

// checkUnrecordedBehindDefault covers a branch with no commits beyond the
// default branch whose tip is older than it: either a failed first checkout
// before default moved, or an old branch whose PR landed. A merged/closed PR
// means the latter, but a repo with no forge can have no PR to have landed.
func (m *Manager) checkUnrecordedBehindDefault(ctx context.Context, wt *Worktree, branch string) error {
	hasForge, err := m.hasForge(ctx, wt)
	if err != nil {
		return err
	}
	if !hasForge {
		m.logger.Info("using a branch with no commits beyond the default branch; the repo has no forge",
			"ticket", wt.Ticket, "repo", wt.Repo, "branch", branch)
		return nil
	}
	reviews, err := m.reviews.BranchReviews(ctx, wt.Repo, []string{branch})
	if err != nil {
		return m.refuseBranch(ctx, wt.RepoPath, branch,
			fmt.Sprintf("branch %s is behind the default branch and whether it has a merged or closed PR couldn't be checked: %v", branch, err))
	}
	if rv := reviews[branch]; rv != nil && rv.State != forge.StateOpen {
		return m.refuseBranch(ctx, wt.RepoPath, branch,
			fmt.Sprintf("branch %s is behind the default branch and belongs to %s PR #%d (%s), not ticket %s's current work",
				branch, rv.State, rv.Number, rv.URL, wt.Ticket))
	}
	m.logger.Info("using a branch with no commits beyond the default branch", "ticket", wt.Ticket, "repo", wt.Repo, "branch", branch)
	return nil
}

func (m *Manager) hasForge(ctx context.Context, wt *Worktree) (bool, error) {
	if repo, ok := m.repos.Repo(wt.Repo); ok && repo.Forge == forge.None {
		return false, nil
	}
	out, err := m.git.Run(ctx, wt.RepoPath, "config", "--get", "remote.origin.url")
	if err != nil {
		if gitx.IsExit(err, 1) {
			return false, nil
		}
		return false, fmt.Errorf("worktree: reading origin remote: %w", err)
	}
	raw := strings.TrimSpace(out)
	if raw == "" {
		return false, nil
	}
	if _, err := forge.ParseRemote(raw); err != nil {
		return false, nil
	}
	return m.reviews.HasForge(ctx, wt.Repo), nil
}

func (m *Manager) branchTip(ctx context.Context, repoPath, branch string) (string, error) {
	out, err := m.git.Run(ctx, repoPath, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("worktree: reading branch %s: %w", branch, err)
	}
	return strings.TrimSpace(out), nil
}

// refuseBranch builds a refusal that says whether the branch holds commits
// that are not on any remote, so nobody deletes the only copy of the work.
func (m *Manager) refuseBranch(ctx context.Context, repoPath, branch, reason string) error {
	tip, err := m.branchTip(ctx, repoPath, branch)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrBranchRefused, reason)
	}
	n, err := m.unsaved(ctx, repoPath, tip)
	if err != nil {
		return fmt.Errorf("%w: %s; couldn't check whether %s has commits not on any remote: %v",
			ErrBranchRefused, reason, branch, err)
	}
	if n > 0 {
		return fmt.Errorf("%w: %s; branch %s has %d commit(s) not on any remote: check whether that work has landed, or save or push it, before removing the branch",
			ErrBranchRefused, reason, branch, n)
	}
	return fmt.Errorf("%w: %s; branch %s has no commits missing from remotes, so it can be removed if it is no longer needed",
		ErrBranchRefused, reason, branch)
}
