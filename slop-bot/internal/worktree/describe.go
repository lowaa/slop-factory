package worktree

import (
	"context"
	"strings"
)

// describeLimit caps each list a Description holds: a handover brief
// points the agent at its worktree, it doesn't replace `git log`.
const describeLimit = 20

// Description is where a worktree's work stands, for the agent that takes
// it over from another.
type Description struct {
	// Branch is what HEAD is on; "" when detached.
	Branch string
	// Head is HEAD's commit, the head of the branch.
	Head string
	// Base is what Ahead is counted from: origin's default branch, or
	// "" when the repo has none, and Ahead is then empty.
	Base string
	// BaseErr is why Base couldn't be read, though the repo may have one:
	// Ahead is then unknown, not empty.
	BaseErr error
	// Ahead are the commits on HEAD not on Base, newest first, one line
	// each (`git log --oneline`), at most describeLimit.
	Ahead []string
	// AheadCount is how many there are in all.
	AheadCount int
	// Changes are `git status --short`'s lines, at most describeLimit, of
	// ChangeCount.
	Changes     []string
	ChangeCount int
}

// CurrentBranch is the branch wt is on, "" when HEAD is detached. It runs
// one git command, for callers that only need the branch.
func (m *Manager) CurrentBranch(ctx context.Context, wt *Worktree) (string, error) {
	out, err := m.git.Run(ctx, wt.Path, "branch", "--show-current")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// Describe reads where wt stands. It changes nothing, and takes no lock: a
// stale read only makes the brief a moment old.
func (m *Manager) Describe(ctx context.Context, wt *Worktree) (*Description, error) {
	d := &Description{}
	var err error
	d.Branch, err = m.CurrentBranch(ctx, wt)
	if err != nil {
		return nil, err
	}
	if head, err := m.git.Run(ctx, wt.Path, "rev-parse", "HEAD"); err == nil {
		d.Head = strings.TrimSpace(head)
	}
	// Asked of the worktree, which shares its repo's remote refs: RepoPath is
	// empty once the repo has left the lookup, and git would then answer for
	// the daemon's own directory.
	base, ok, err := m.originHEAD(ctx, wt.Path)
	if err != nil {
		d.BaseErr = err
	}
	if ok {
		d.Base = strings.TrimPrefix(base, "refs/remotes/")
		out, err := m.git.Run(ctx, wt.Path, "log", "--oneline", "--no-decorate", base+"..HEAD")
		if err != nil {
			return nil, err
		}
		d.Ahead, d.AheadCount = capped(out)
	}
	out, err := m.git.Run(ctx, wt.Path, "status", "--short", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	d.Changes, d.ChangeCount = capped(out)
	return d, nil
}

// capped is out's non-empty lines, the first describeLimit of them, and how
// many there were.
func capped(out string) ([]string, int) {
	var lines []string
	for l := range strings.SplitSeq(strings.TrimRight(out, "\n"), "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	return lines[:min(len(lines), describeLimit)], len(lines)
}
