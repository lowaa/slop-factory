package worktree

import (
	"context"
	"fmt"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx"
)

// checkAttach refuses to attach a worktree to an existing branch that is
// stale or that we cannot show is this ticket's current work. recorded says
// the branch is the one a previous worktree for this ticket was on: that is
// enough when the branch has no PR yet, but an open PR still has to agree
// with the branch's tip so a branch left behind at an old head is not
// checked out. Without recorded, only an open PR at the branch's own head
// (or an ancestor of it, for unpushed commits on top) shows ownership;
// anything else is refused rather than guessed.
func (m *Manager) checkAttach(ctx context.Context, wt *Worktree, branch string, recorded bool) error {
	reviews, err := m.reviews.BranchReviews(ctx, wt.Repo, []string{branch})
	if err != nil {
		return fmt.Errorf("%w: branch %s already exists and whether its PR is stale couldn't be checked: %v; "+
			"remove the branch if it is stale, or cut a new branch with NewBranch", ErrBroken, branch, err)
	}
	rv := reviews[branch]
	if rv == nil {
		if recorded {
			return nil
		}
		return fmt.Errorf("%w: branch %s already exists and has no PR to show it is ticket %s's current work; "+
			"remove it if it is stale, or cut a new branch with NewBranch", ErrBroken, branch, wt.Ticket)
	}
	if rv.State != forge.StateOpen {
		return fmt.Errorf("%w: branch %s belongs to %s PR #%d (%s), not this ticket's current work; "+
			"remove it if it is stale, or cut a new branch with NewBranch", ErrBroken, branch, rv.State, rv.Number, rv.URL)
	}
	return m.checkAtReviewHead(ctx, wt.RepoPath, branch, rv)
}

// checkAtReviewHead checks the local branch still holds the head of its open
// PR, allowing local commits on top of it, and refusing a branch behind or
// diverged from the forge's head.
func (m *Manager) checkAtReviewHead(ctx context.Context, repoPath, branch string, rv *forge.Review) error {
	out, err := m.git.Run(ctx, repoPath, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch+"^{commit}")
	if err != nil {
		return fmt.Errorf("worktree: reading branch %s: %w", branch, err)
	}
	tip := strings.TrimSpace(out)
	head := rv.Head
	if head == "" || strings.Trim(head, "0123456789abcdef") != "" {
		return fmt.Errorf("%w: branch %s has open PR #%d but its head %q can't be compared with the branch; "+
			"refusing to check out a branch that may be stale", ErrBroken, branch, rv.Number, head)
	}
	if tip == head {
		return nil
	}
	_, err = m.git.Run(ctx, repoPath, "rev-parse", "--verify", "--quiet", head+"^{commit}")
	if gitx.IsExit(err, 1) {
		return fmt.Errorf("%w: branch %s has open PR #%d at head %s, which this repo doesn't have; "+
			"fetch it before recovering the worktree", ErrBroken, branch, rv.Number, head)
	}
	if err != nil {
		return fmt.Errorf("worktree: checking PR #%d head %s: %w", rv.Number, head, err)
	}
	_, err = m.git.Run(ctx, repoPath, "merge-base", "--is-ancestor", head, tip)
	switch {
	case err == nil:
		return nil
	case gitx.IsExit(err, 1):
		return fmt.Errorf("%w: branch %s is behind or has diverged from open PR #%d head %s; "+
			"delete the branch to start it again, or cut a new branch with NewBranch", ErrBroken, branch, rv.Number, head)
	default:
		return fmt.Errorf("worktree: comparing branch %s with PR #%d head %s: %w", branch, rv.Number, head, err)
	}
}
