package worktree

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx"
)

// Reviews looks branches' reviews up on their repo's forge
// (reviews.Service).
type Reviews interface {
	// BranchReviews is the review of each of repo's branches that has one,
	// by branch. It errors when any of them couldn't be looked up, or the
	// repo has no forge to ask.
	BranchReviews(ctx context.Context, repo string, branches []string) (map[string]*forge.Review, error)
	// HasForge reports whether repo resolves to a forge at all, using the
	// same resolver as BranchReviews (an unknown host has none).
	HasForge(ctx context.Context, repo string) (bool, error)
}

// Landing is work whose commits are on no remote, but which has landed on
// the default branch all the same: squashed or rebased on the way, so not as
// those commits.
type Landing struct {
	// Commit is the work's tip. Once its branch is deleted, this is the way
	// back to it, for as long as git keeps it.
	Commit string
	// Detail says what landed and how that is known, for the user.
	Detail string
}

// Findings is what Check found in a worktree.
type Findings struct {
	// Reasons Cleanup would keep it; none when nothing in it is at risk.
	Reasons []Reason
	// Landed is the work in it that only looks unsaved.
	Landed []Landing
}

// tip is a commit that removing a worktree would leave on no ref.
type tip struct {
	oid string
	// branch is its branch's short name; "" for a detached HEAD.
	branch string
	what   string
}

// landings judges tips of one repo: landed on its default branch, or work
// that would be lost. The forge is asked once, about all of branches, since
// a branch can have landed through another's review (a backup of it, or an
// earlier step).
type landings struct {
	m        *Manager
	repoPath string
	// into is the default branch's ref, and intoOID where it was when the
	// check began: a fetch part way must not change what is compared.
	into, intoOID string
	reviews       map[string]*forge.Review
	// reviewsErr is why reviews couldn't be looked up. Nothing counts as
	// landed then: a review still open would go unseen.
	reviewsErr error
}

func (m *Manager) landings(ctx context.Context, repo, repoPath, into string, branches []string) (*landings, error) {
	out, err := m.git.Run(ctx, repoPath, "rev-parse", "--verify", into+"^{commit}")
	if err != nil {
		return nil, err
	}
	l := &landings{m: m, repoPath: repoPath, into: into, intoOID: strings.TrimSpace(out)}
	if l.reviews, l.reviewsErr = m.reviews.BranchReviews(ctx, repo, branches); l.reviewsErr != nil {
		m.logger.Warn("worktree: looking its branches' reviews up", "repo", repo, "branches", branches, "err", l.reviewsErr)
	}
	return l, nil
}

// judge is how t landed, or, when it didn't or that can't be told, why its n
// unsaved commits are kept.
func (l *landings) judge(ctx context.Context, t *tip, n int) (*Landing, *Reason, error) {
	own := l.reviews[t.branch]
	if l.reviewsErr == nil && (own == nil || own.State != forge.StateOpen) {
		how, err := l.landed(ctx, t)
		if err != nil {
			return nil, l.keep(ctx, t, n, "couldn't compare it with "+shortRef(l.into)+": "+err.Error()), nil
		}
		if how != "" {
			return &Landing{Commit: t.oid, Detail: t.what + ": " + how}, nil, nil
		}
	}
	why, err := l.unlanded(ctx, t, own)
	if err != nil {
		return nil, nil, err
	}
	return nil, l.keep(ctx, t, n, why), nil
}

// landed says how t's work is on the default branch, "" when it isn't.
func (l *landings) landed(ctx context.Context, t *tip) (string, error) {
	for _, branch := range slices.Sorted(maps.Keys(l.reviews)) {
		rv := l.reviews[branch]
		if rv.State != forge.StateMerged || rv.Base != shortBranch(l.into) {
			continue
		}
		if in, _, err := l.inHead(ctx, t.oid, rv.Head); err != nil {
			return "", err
		} else if in {
			return fmt.Sprintf("merged by PR #%d (%s)", rv.Number, rv.URL), nil
		}
	}
	in, err := l.changesNothing(ctx, t.oid, "")
	if err != nil || !in {
		return "", err
	}
	return "everything in it is already in " + shortRef(l.into), nil
}

// inHead reports whether oid is head or an ancestor of it. known is false
// when the repo doesn't have head, so only equality could be told: the
// review's branch was pushed to from elsewhere.
func (l *landings) inHead(ctx context.Context, oid, head string) (in, known bool, err error) {
	if head == oid {
		return true, true, nil
	}
	// It is the forge's word, about to be an argument.
	if head == "" || strings.Trim(head, "0123456789abcdef") != "" {
		return false, false, nil
	}
	_, err = l.m.git.Run(ctx, l.repoPath, "rev-parse", "--verify", "--quiet", head+"^{commit}")
	if gitx.IsExit(err, 1) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	_, err = l.m.git.Run(ctx, l.repoPath, "merge-base", "--is-ancestor", oid, head)
	if gitx.IsExit(err, 1) {
		return false, true, nil
	}
	return err == nil, true, err
}

// changesNothing reports whether merging oid into the default branch would
// leave its files as they are. With base, only the changes since base are
// merged. A conflict is a no. The merge touches no ref, index or checkout; it
// leaves loose objects, which git prunes.
func (l *landings) changesNothing(ctx context.Context, oid, base string) (bool, error) {
	ours, theirs := l.intoOID, oid
	if base != "" {
		var err error
		if ours, theirs, err = l.onBase(ctx, base, oid); err != nil {
			return false, err
		}
	}
	args, err := l.plainMerge(ctx)
	if err != nil {
		return false, err
	}
	args = append(args, "merge-tree", "--write-tree", "--no-messages", ours, theirs)
	out, err := l.m.git.Run(ctx, l.repoPath, args...)
	if gitx.IsExit(err, 1) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	tree, err := l.m.git.Run(ctx, l.repoPath, "rev-parse", "--verify", l.intoOID+"^{tree}")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) == strings.TrimSpace(tree), nil
}

// onBase is two commits whose only common ancestor has base's files: one with
// the default branch's, one with oid's. Merged, they apply what base..oid
// changed to the default branch. `merge-tree --merge-base` would say it
// directly, but needs git 2.40; these are dangling commits, which git prunes.
func (l *landings) onBase(ctx context.Context, base, oid string) (ours, theirs string, err error) {
	root, err := l.commitTree(ctx, base, "")
	if err == nil {
		ours, err = l.commitTree(ctx, l.intoOID, root)
	}
	if err == nil {
		theirs, err = l.commitTree(ctx, oid, root)
	}
	return ours, theirs, err
}

// commitTree is a new commit with commit's files, on parent if not "".
func (l *landings) commitTree(ctx context.Context, commit, parent string) (string, error) {
	// A fixed identity: the user's may be unset, and these are never seen.
	args := []string{"-c", "user.name=slop-bot", "-c", "user.email=slop-bot@localhost",
		"commit-tree", "-m", "slop-bot: landed check", commit + "^{tree}"}
	if parent != "" {
		args = append(args, "-p", parent)
	}
	out, err := l.m.git.Run(ctx, l.repoPath, args...)
	return strings.TrimSpace(out), err
}

// plainMerge is the git options that keep the user's merge config from
// making a merge look like it changes nothing: a custom merge driver can
// settle a file by keeping ours (the usual `merge=ours` recipe), whatever the
// branch did to it. Each is made to report a conflict instead.
func (l *landings) plainMerge(ctx context.Context) ([]string, error) {
	args := []string{"-c", "merge.renormalize=false"}
	out, err := l.m.git.Run(ctx, l.repoPath, "config", "-z", "--name-only", "--get-regexp", `^merge\..*\.driver$`)
	if gitx.IsExit(err, 1) {
		return args, nil
	}
	if err != nil {
		return nil, err
	}
	for _, key := range strings.Split(strings.Trim(out, "\x00"), "\x00") {
		if strings.Contains(key, "=") {
			return nil, fmt.Errorf("worktree: can't override the merge driver %q", key)
		}
		args = append(args, "-c", key+"=false")
	}
	return args, nil
}

// unlanded is why t doesn't count as landed, as its review tells it.
func (l *landings) unlanded(ctx context.Context, t *tip, own *forge.Review) (string, error) {
	into := shortRef(l.into)
	switch {
	case l.reviewsErr != nil:
		return fmt.Sprintf("not in %s, and whether a PR merged it couldn't be checked (%v)", into, l.reviewsErr), nil
	case own == nil:
		return "not in " + into + ", and no merged PR", nil
	case own.State == forge.StateOpen:
		return fmt.Sprintf("not in %s: its PR #%d is still open (%s)", into, own.Number, own.URL), nil
	case own.State != forge.StateMerged:
		return fmt.Sprintf("not in %s: its PR #%d was closed, not merged (%s)", into, own.Number, own.URL), nil
	case own.Base != shortBranch(l.into):
		return fmt.Sprintf("not in %s: its PR #%d was merged into %s (%s)", into, own.Number, own.Base, own.URL), nil
	}
	_, known, err := l.inHead(ctx, t.oid, own.Head)
	if err != nil {
		return "", err
	}
	if !known {
		return fmt.Sprintf("not in %s: its merged PR #%d ends at %s, a commit this repo doesn't have, so they couldn't be compared (%s)",
			into, own.Number, own.Head, own.URL), nil
	}
	extra, err := l.m.unsaved(ctx, l.repoPath, t.oid, own.Head, l.intoOID)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("not in %s, %d of them not in its merged PR #%d either (%s)", into, extra, own.Number, own.URL), nil
}

// keep is the reason t's n commits are kept, with what git can say of them:
// evidence for the user, not grounds to discard them.
func (l *landings) keep(ctx context.Context, t *tip, n int, why string) *Reason {
	detail := fmt.Sprintf("%s has %s on no remote, %s", t.what, plural(n, "commit"), why)
	if in, err := l.newestIn(ctx, t.oid); err != nil {
		l.m.logger.Debug("worktree: looking for a commit's changes in the default branch", "head", t.oid, "err", err)
	} else if in {
		detail += "; its newest commit's changes are already in " + shortRef(l.into)
	}
	return &Reason{Kind: Unpushed, Detail: detail}
}

// newestIn reports whether what the commit oid changed is in the default
// branch already. Only the newest is asked about: an older commit's lines may
// have been changed again by the ones after it.
func (l *landings) newestIn(ctx context.Context, oid string) (bool, error) {
	parent, err := l.m.git.Run(ctx, l.repoPath, "rev-parse", "--verify", "--quiet", oid+"^1")
	if gitx.IsExit(err, 1) {
		return false, nil // a root commit
	}
	if err != nil {
		return false, err
	}
	return l.changesNothing(ctx, oid, strings.TrimSpace(parent))
}

// shortRef is ref as the user writes it: origin/main, or main.
func shortRef(ref string) string {
	return strings.TrimPrefix(strings.TrimPrefix(ref, "refs/heads/"), "refs/remotes/")
}

// shortBranch is the name of the branch ref is, or tracks, on its forge.
func shortBranch(ref string) string {
	return strings.TrimPrefix(strings.TrimPrefix(ref, "refs/heads/"), "refs/remotes/"+remote+"/")
}
