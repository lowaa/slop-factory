package worktree

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/gitx"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// ReasonKind is why Cleanup kept a worktree.
type ReasonKind string

const (
	// Uncommitted is a change to a tracked file, staged or not.
	Uncommitted ReasonKind = "uncommitted"
	// Untracked is a file git doesn't track and doesn't ignore. Ignored
	// files (build output, caches) are not kept for.
	Untracked ReasonKind = "untracked"
	// Unpushed is commits on no remote that haven't landed on the default
	// branch, or can't be shown to have.
	Unpushed ReasonKind = "unpushed"
	// Locked is a worktree someone locked (`git worktree lock`), often
	// because it lives on storage that isn't always mounted.
	Locked ReasonKind = "locked"
	// Nested is another worktree inside this one, typically under an
	// ignored path (an agent's own worktrees): git would delete it, files
	// and all, with this one, and `git status` doesn't show it.
	Nested ReasonKind = "nested"
	// InProgress is a rebase, merge, cherry-pick or revert stopped part
	// way; an autostash of uncommitted edits may be held with it.
	InProgress ReasonKind = "in_progress"
)

// Reason is one thing that would be lost if the worktree were removed.
type Reason struct {
	Kind ReasonKind
	// Detail says which branch or how many files, for the user.
	Detail string
}

// CleanupResult is what Cleanup did with one worktree, for the caller to tell
// the user.
type CleanupResult struct {
	Worktree *Worktree
	// Removed is the worktree gone. Its branches may not be, if Err says
	// deleting them failed.
	Removed bool
	// Reasons it was kept; empty when Removed, or when Err stopped it.
	Reasons []Reason
	// Landed is the work in it that didn't count towards keeping it: on no
	// remote, but on the default branch in another form.
	Landed []Landing
	// Err is a check or removal step that failed. Nothing is removed on a
	// check that couldn't be made.
	Err error
}

// Cleanup removes ticket's worktrees and their local branches (Names: those
// recorded as its, and those under its prefix) at the end of the ticket, keeping any that would lose work:
//   - a worktree with uncommitted changes or untracked files;
//   - a ticket branch, the checked-out branch (whatever its name) or a
//     detached HEAD, with commits that are on no remote
//     (any remote-tracking ref) and haven't landed on the default branch;
//   - a locked worktree.
//
// A branch that is pushed but not merged is removed locally: the remote has
// its commits, so nothing is lost, and the PR lives on there. Remote-tracking
// refs are trusted as they stand, without a fetch; a stale one can only make a
// branch look pushed that was, at that point, really on the remote.
//
// Commits have landed when the default branch has them, when a merged review
// of one of the ticket's branches had them (squashed or rebased, they never
// reach it as themselves), or when merging them would change nothing. One
// whose own review is still open hasn't, and nothing is taken to have landed
// when the forge can't be asked (see landings).
//
// A kept worktree keeps its registration and all its ticket's branches in that
// repo. A worktree whose directory was deleted has its detached HEAD, if any,
// saved to a ticket branch first, so the check above covers it; changes it
// had staged but not committed went with the directory and aren't recovered.
//
// Between the checks and the removal, git refuses to remove a worktree that
// became dirty, and each branch is deleted only if it still points where it
// did when checked. A commit made on a detached HEAD in that window isn't
// covered; nothing should be working in a finished ticket's worktree.
//
// A worktree with initialised submodules can't be removed by git, so Cleanup
// reports git's error for it every time; ForceCleanup removes it. Edits to
// files marked skip-worktree or assume-unchanged, and a separate repo under
// an ignored path, are invisible to git's status and are not kept for.
func (m *Manager) Cleanup(ctx context.Context, ticket ident.TicketID, worktrees []*Worktree) []*CleanupResult {
	out := make([]*CleanupResult, 0, len(worktrees))
	for _, wt := range worktrees {
		res := &CleanupResult{Worktree: wt}
		var found *Findings
		found, res.Removed, res.Err = m.cleanupOne(ctx, ticket, wt)
		if found != nil {
			res.Reasons, res.Landed = found.Reasons, found.Landed
		}
		switch {
		case res.Err != nil:
			m.logger.Warn("worktree cleanup failed", "ticket", ticket, "path", wt.Path, "removed", res.Removed, "landed", res.Landed, "err", res.Err)
		case !res.Removed:
			m.logger.Info("worktree kept: it has work", "ticket", ticket, "path", wt.Path, "reasons", res.Reasons, "landed", res.Landed)
		default:
			m.logger.Info("worktree removed", "ticket", ticket, "path", wt.Path, "landed", res.Landed)
		}
		out = append(out, res)
	}
	return out
}

// ErrChanged is a worktree or branch that kept changing while Cleanup
// checked it, so it was left as it is.
var ErrChanged = errors.New("worktree changed while being checked")

// recheckTries bounds Cleanup's checks of a worktree that changes under
// them: something is working in it, which a finished ticket's shouldn't be.
const recheckTries = 3

// cleanupOne is what the check found, nil when it couldn't be made, and
// whether the worktree was removed.
func (m *Manager) cleanupOne(ctx context.Context, ticket ident.TicketID, wt *Worktree) (*Findings, bool, error) {
	op, err := m.ownedOp(ctx, ticket, wt)
	if err != nil {
		return nil, false, err
	}
	for try := 1; ; try++ {
		st, err := m.inspect(ctx, op, ticket, wt, true)
		if err != nil {
			return nil, false, err
		}
		// The checks (status, rev-list, the forge) can take a while and run
		// unlocked; what they judged is checked again under the lock,
		// with the removal.
		found, err := m.atRisk(ctx, op, wt.Repo, st)
		if err != nil || len(found.Reasons) > 0 {
			return found, false, err
		}
		if m.beforeRecheck != nil {
			m.beforeRecheck()
		}
		removed, err := m.removeIfUnchanged(ctx, op, ticket, wt, st)
		if errors.Is(err, ErrChanged) && try < recheckTries {
			continue
		}
		if err != nil || !removed {
			return nil, false, err
		}
		m.dropResume(ticket, wt.Repo)
		return found, true, m.deleteBranches(ctx, op, st.branches)
	}
}

// removeIfUnchanged removes st's worktree, under the repo's lock, only if
// it is as st found it: a commit on a detached HEAD, or a new branch,
// since the checks would be lost. git refuses to remove one that has
// become dirty, and each branch is deleted only where it still points.
func (m *Manager) removeIfUnchanged(ctx context.Context, op *repoOp, ticket ident.TicketID, wt *Worktree, st *state) (bool, error) {
	var removed bool
	err := op.withLock(ctx, func() error {
		op.fresh()
		now, err := m.inspect(ctx, op, ticket, wt, false)
		if err != nil {
			return err
		}
		if !st.same(now) {
			return fmt.Errorf("worktree: %w: %s", ErrChanged, st.path)
		}
		switch classify(st.reg, st.present) {
		case working:
			if err := m.removeWorktree(ctx, op, st.path, false); err != nil {
				return m.afterFailedRemove(ctx, op, st, err)
			}
		case missing, lockedMissing:
			if err := op.unregister(ctx, st.path); err != nil {
				return err
			}
		case absent:
		default:
			// atRisk keeps a locked one, so this is a bug, never a removal.
			return fmt.Errorf("worktree: not removing %s: git has it mid-creation", st.path)
		}
		removed = true
		return nil
	})
	return removed, err
}

// Check reports what Cleanup would keep wt for, changing nothing: no reasons
// means nothing in it is at risk. Cleanup can still fail on it where git
// refuses, as for initialised submodules. A deleted worktree's detached
// HEAD counts as Cleanup sees it once it has saved it to a branch.
func (m *Manager) Check(ctx context.Context, ticket ident.TicketID, wt *Worktree) (*Findings, error) {
	op, err := m.ownedOp(ctx, ticket, wt)
	if err != nil {
		return nil, err
	}
	_, found, err := m.judge(ctx, op, ticket, wt)
	return found, err
}

// ownedOp starts work on wt's repo, once wt is shown to be ticket's.
func (m *Manager) ownedOp(ctx context.Context, ticket ident.TicketID, wt *Worktree) (*repoOp, error) {
	if err := m.owns(ctx, ticket, wt); err != nil {
		return nil, err
	}
	return m.op(ctx, wt.RepoPath)
}

// judge is what wt holds, and what of it removing it would lose.
func (m *Manager) judge(ctx context.Context, op *repoOp, ticket ident.TicketID, wt *Worktree) (*state, *Findings, error) {
	st, err := m.inspect(ctx, op, ticket, wt, false)
	if err != nil {
		return nil, nil, err
	}
	found, err := m.atRisk(ctx, op, wt.Repo, st)
	return st, found, err
}

// nested are the registered worktrees of the repo inside path.
func (m *Manager) nested(ctx context.Context, op *repoOp, path string) ([]string, error) {
	regs, err := op.registrations(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range regs {
		if strings.HasPrefix(r.path, path+string(filepath.Separator)) {
			out = append(out, r.path)
		}
	}
	return out, nil
}

// atRisk is everything removing st, a worktree of the repo named repo, would
// lose.
func (m *Manager) atRisk(ctx context.Context, op *repoOp, repo string, st *state) (*Findings, error) {
	var reasons []Reason
	if st.reg != nil && st.reg.locked {
		reasons = append(reasons, Reason{Kind: Locked, Detail: "locked: " + orNone(st.reg.lockReason)})
	}
	if st.reg != nil {
		dir, err := op.adminDir(st.path)
		if err != nil {
			return nil, err
		}
		if dir == "" {
			// Registered, yet no admin dir claims it: an autostash held there
			// can't be ruled out, and removing the worktree would lose it.
			return nil, fmt.Errorf("worktree: no admin dir found for the registered worktree %s", st.path)
		}
		ops, err := inProgress(dir)
		if err != nil {
			return nil, err
		}
		if len(ops) > 0 {
			reasons = append(reasons, Reason{Kind: InProgress,
				Detail: "an operation is in progress (" + strings.Join(ops, ", ") + "); finish or abort it"})
		}
	}
	nested, err := m.nested(ctx, op, st.path)
	if err != nil {
		return nil, err
	}
	for _, p := range nested {
		detail := "holds the worktree at " + p
		if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
			// Deleted by hand, its registration left: nothing is lost with
			// it, but the parent stays kept until the registration goes.
			detail = fmt.Sprintf("holds a registration for the worktree at %s, which is gone: "+
				"`git -C %s worktree prune` clears it", p, op.repo)
		}
		reasons = append(reasons, Reason{Kind: Nested, Detail: detail})
	}
	if classify(st.reg, st.present) == working {
		dirty, err := m.dirty(ctx, op, st.path)
		if err != nil {
			return nil, err
		}
		reasons = append(reasons, dirty...)
	}
	found, err := m.unpushed(ctx, repo, op.repo, st)
	if err != nil {
		return nil, err
	}
	found.Reasons = append(reasons, found.Reasons...)
	return found, nil
}

// ForceCleanup removes ticket's worktree and its branches whatever they
// hold, for once the user has looked and decided to discard it.
// That includes a locked one, one whose creation was interrupted, and one
// whose .git link is gone. It still refuses a path that isn't this repo's
// worktree, and one holding another worktree, which may not be the ticket's
// to discard.
func (m *Manager) ForceCleanup(ctx context.Context, ticket ident.TicketID, wt *Worktree) error {
	op, err := m.ownedOp(ctx, ticket, wt)
	if err != nil {
		return err
	}
	// No rescue: the ticket's branches are about to go whatever they hold,
	// and a rescue branch someone moved would otherwise block this for good.
	st, err := m.inspect(ctx, op, ticket, wt, false)
	if err != nil {
		return err
	}
	if nested, err := m.nested(ctx, op, st.path); err != nil {
		return err
	} else if len(nested) > 0 {
		return fmt.Errorf("worktree: %w: %s holds the worktrees at %s; remove them first",
			ErrCollision, st.path, strings.Join(nested, ", "))
	}
	switch classify(st.reg, st.present) {
	case working, populating, initializing:
		if err := m.forceRemove(ctx, op, st.path); err != nil {
			return m.afterFailedRemove(ctx, op, st, err)
		}
	case missing, lockedMissing:
		if err := op.unregister(ctx, st.path); err != nil {
			return err
		}
	}
	if err := m.deleteBranches(ctx, op, st.branches); err != nil {
		return err
	}
	m.dropResume(ticket, wt.Repo)
	m.logger.Info("worktree force-removed", "ticket", ticket, "path", st.path, "branches", len(st.branches))
	return nil
}

func (m *Manager) forceRemove(ctx context.Context, op *repoOp, path string) error {
	err := op.checkWorktree(ctx, path)
	switch {
	case err == nil:
		return m.removeWorktree(ctx, op, path, true)
	case errors.Is(err, ErrBroken):
		// git won't remove a worktree it can't validate. Delete it ourselves,
		// but only what is plainly the remains of ours: the path is ours
		// (owns), registered to this repo (inspect), a real directory
		// (checkWorktree), and has no .git at all, so it isn't some other
		// checkout put there since.
		if _, statErr := os.Lstat(filepath.Join(path, ".git")); !errors.Is(statErr, fs.ErrNotExist) {
			return fmt.Errorf("worktree: %w", err)
		}
		if err := os.RemoveAll(path); err != nil {
			return fmt.Errorf("worktree: removing %s: %w", path, err)
		}
		return op.unregister(ctx, path)
	default:
		return fmt.Errorf("worktree: %w", err)
	}
}

// removeWorktree is `git worktree remove`; force twice also takes a locked
// one, for ForceCleanup.
func (m *Manager) removeWorktree(ctx context.Context, op *repoOp, path string, force bool) error {
	// git's own pre-removal check honours status.showUntrackedFiles; with it
	// set to "no" it would remove a worktree holding untracked files.
	args := []string{"-c", "status.showUntrackedFiles=normal", "worktree", "remove"}
	if force {
		args = append(args, "--force", "--force")
	}
	if _, err := op.admin(ctx, append(args, path)...); err != nil {
		return fmt.Errorf("worktree: removing %s: %w", path, err)
	}
	return nil
}

// afterFailedRemove explains a failed removal. git drops the registration
// even when it couldn't delete every file, so a file it can't delete
// (read-only, or owned by root from a container build) leaves a directory
// that is no longer a worktree, and that every later call would take for
// someone else's. Say so now; the branches, which were checked safe to
// delete, go with a registration that went.
func (m *Manager) afterFailedRemove(ctx context.Context, op *repoOp, st *state, removeErr error) error {
	reg, err := op.registration(ctx, st.path)
	if err != nil || reg != nil {
		return errors.Join(removeErr, err)
	}
	if present, err := exists(st.path); err != nil || !present {
		return errors.Join(removeErr, err, m.deleteBranches(ctx, op, st.branches))
	}
	return errors.Join(
		fmt.Errorf("%w: git unregistered %s but couldn't delete all of it; delete what's left by hand: %w",
			ErrLeftover, st.path, removeErr),
		m.deleteBranches(ctx, op, st.branches))
}

// branchRef is a branch and the commit it pointed at when inspected.
type branchRef struct {
	ref string
	oid string
}

func (b branchRef) short() string { return strings.TrimPrefix(b.ref, "refs/heads/") }

// state is what inspect found of one worktree.
type state struct {
	path    string
	reg     *registration
	present bool
	// names is what is known of the ticket's branches in the repo, and
	// branches those of them the clone has.
	names    *Branches
	branches []branchRef
}

// same reports whether b found what s did: the same registration, on disk
// or not, and the same branches at the same commits.
func (s *state) same(b *state) bool {
	if s.present != b.present || (s.reg == nil) != (b.reg == nil) || !slices.Equal(s.branches, b.branches) {
		return false
	}
	return s.reg == nil || *s.reg == *b.reg
}

// inspect finds wt's registration and the ticket's branches. It errors on a
// path that exists but isn't this repo's worktree, which is never touched.
// With rescue, a deleted worktree's detached HEAD is saved to a ticket
// branch, since its registration is all that holds those commits. The
// caller has checked wt with owns.
func (m *Manager) inspect(ctx context.Context, op *repoOp, ticket ident.TicketID, wt *Worktree, rescue bool) (*state, error) {
	st := &state{path: m.path(ticket, wt.Repo)}
	var err error
	if st.reg, err = op.registration(ctx, st.path); err != nil {
		return nil, err
	}
	if st.present, err = exists(st.path); err != nil {
		return nil, err
	}
	if classify(st.reg, st.present) == foreign {
		return nil, fmt.Errorf("worktree: %w: %s isn't a worktree of %s", ErrCollision, st.path, wt.RepoPath)
	}
	if rescue && st.reg != nil && !st.present && st.reg.detached {
		if err := m.rescue(ctx, wt.Repo, wt.RepoPath, ticket, st.reg.head); err != nil {
			return nil, err
		}
	}
	if st.names, err = m.branches(ctx, ticket, wt.Repo, wt.RepoPath); err != nil {
		return nil, err
	}
	if st.branches, err = m.ticketBranches(ctx, wt.RepoPath, st.names); err != nil {
		return nil, err
	}
	return st, nil
}

func (m *Manager) dirty(ctx context.Context, op *repoOp, path string) ([]Reason, error) {
	out, err := op.inWorktree(ctx, path, "status", "--porcelain=v1", "--untracked-files=all")
	if err != nil {
		return nil, fmt.Errorf("worktree: status of %s: %w", path, err)
	}
	var changed, untracked int
	for _, line := range strings.Split(out, "\n") {
		switch {
		case line == "":
		case strings.HasPrefix(line, "??"):
			untracked++
		default:
			changed++
		}
	}
	var reasons []Reason
	if changed > 0 {
		reasons = append(reasons, Reason{Kind: Uncommitted, Detail: plural(changed, "file") + " with uncommitted changes"})
	}
	if untracked > 0 {
		reasons = append(reasons, Reason{Kind: Untracked, Detail: plural(untracked, "untracked file")})
	}
	return reasons, nil
}

// unpushed finds commits removing st would lose: on the ticket's branches,
// and on a detached HEAD, which nothing else holds once the worktree goes;
// and those that look it but have landed.
// Tips are the commits inspect saw, so the check and the deletion agree.
func (m *Manager) unpushed(ctx context.Context, repo, repoPath string, st *state) (*Findings, error) {
	defaults, err := m.defaultRefs(ctx, repoPath)
	if err != nil {
		return nil, err
	}
	tips := make([]*tip, 0, len(st.branches)+1)
	for _, b := range st.branches {
		tips = append(tips, branchTip(b.short(), b.oid))
	}
	if t := checkedOutTip(st); t != nil {
		tips = append(tips, t)
	}
	var branches []string
	for _, t := range tips {
		if t.branch != "" {
			branches = append(branches, t.branch)
		}
	}
	found := &Findings{}
	// Made for the first tip that needs it: most worktrees have none, and it
	// asks the forge.
	var l *landings
	for _, t := range tips {
		n, err := m.unsaved(ctx, repoPath, t.oid, defaults...)
		if err != nil {
			return nil, err
		}
		if n == 0 {
			continue
		}
		if len(defaults) == 0 {
			found.Reasons = append(found.Reasons, Reason{Kind: Unpushed, Detail: fmt.Sprintf(
				"%s has %s on no remote, no default branch known (origin/HEAD is unset)", t.what, plural(n, "commit"))})
			continue
		}
		if l == nil {
			if l, err = m.landings(ctx, repo, repoPath, defaults[0], branches); err != nil {
				return nil, err
			}
		}
		landing, reason, err := l.judge(ctx, t, n)
		switch {
		case err != nil:
			return nil, err
		case landing != nil:
			found.Landed = append(found.Landed, *landing)
		default:
			found.Reasons = append(found.Reasons, *reason)
		}
	}
	return found, nil
}

func branchTip(name, oid string) *tip { return &tip{oid: oid, branch: name, what: "branch " + name} }

// checkedOutTip is what the worktree has checked out, if nothing in
// st.branches already covers it: a detached HEAD, or a branch an agent named
// itself (none of the ticket's, as Names has them), which Cleanup leaves in the repo but
// whose unpushed commits the user should still hear about. A deleted
// worktree's detached HEAD counts until a branch holds it: Cleanup saves it
// to one (rescue), and Check, which changes nothing, counts it as is.
func checkedOutTip(st *state) *tip {
	// An unborn branch (`git switch --orphan`) is listed with an all-zero
	// HEAD: it has no commits to lose.
	if st.reg == nil || st.reg.head == "" || strings.Trim(st.reg.head, "0") == "" {
		return nil
	}
	if !st.present {
		if !st.reg.detached || slices.ContainsFunc(st.branches, func(b branchRef) bool { return b.oid == st.reg.head }) {
			return nil
		}
		return &tip{oid: st.reg.head, what: "the deleted worktree's detached HEAD " + st.reg.head}
	}
	if st.reg.detached {
		return &tip{oid: st.reg.head, what: "detached HEAD " + st.reg.head}
	}
	if st.reg.branch == "" {
		return nil
	}
	for _, b := range st.branches {
		if b.ref == "refs/heads/"+st.reg.branch {
			return nil
		}
	}
	return branchTip(st.reg.branch, st.reg.head)
}

// deleteBranches deletes each branch only if it still points where inspect
// saw it (update-ref's compare-and-swap, which needs no lock of ours), and
// never one in use by some worktree, which would leave that worktree on a
// branch that doesn't exist.
func (m *Manager) deleteBranches(ctx context.Context, op *repoOp, branches []branchRef) error {
	if len(branches) == 0 {
		return nil
	}
	checkedOut, err := m.branchesInUse(ctx, op)
	if err != nil {
		return err
	}
	var errs []error
	for _, b := range branches {
		if at, ok := checkedOut[b.ref]; ok {
			errs = append(errs, fmt.Errorf("worktree: not deleting %s: it is checked out at %s", b.ref, m.holderDescription(at)))
			continue
		}
		if _, err := m.git.Run(ctx, op.repo, "update-ref", "--no-deref", "-d", b.ref, b.oid); err != nil {
			errs = append(errs, fmt.Errorf("worktree: deleting %s: %w", b.ref, err))
			continue
		}
		// update-ref, unlike `branch -D`, leaves branch.<name>.* (the
		// upstream `push -u` set) behind, and a later branch of the same name
		// would inherit it. The repo's config is shared, and git refuses a
		// second writer, so it is written under the repo's lock.
		section := "branch." + b.short()
		if _, err := op.admin(ctx, "config", "--local", "--remove-section", section); err != nil &&
			!errors.Is(err, gitx.ErrNoSuchSection) {
			errs = append(errs, fmt.Errorf("worktree: removing %s config: %w", section, err))
		}
	}
	return errors.Join(errs...)
}

// branchesInUse maps each branch a worktree of the repo is on, or is in the
// middle of rebasing or bisecting from, to that worktree. Mid-rebase and
// mid-bisect, git lists the worktree as detached, but `rebase --continue` or
// `bisect reset` still needs the branch. The rebase and bisect state is read
// from each worktree's admin dir in the common git dir, which is there even
// when the checkout isn't (unmounted storage); anything unreadable is an
// error, not "not in use".
func (m *Manager) branchesInUse(ctx context.Context, op *repoOp) (map[string]string, error) {
	regs, err := op.registrations(ctx)
	if err != nil {
		return nil, err
	}
	inUse := map[string]string{}
	for _, r := range regs {
		if r.branch != "" {
			inUse["refs/heads/"+r.branch] = r.path
		}
	}
	gitDirs := []string{op.common}
	entries, err := os.ReadDir(filepath.Join(op.common, "worktrees"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() {
			gitDirs = append(gitDirs, filepath.Join(op.common, "worktrees", e.Name()))
		}
	}
	for _, d := range gitDirs {
		refs, err := pendingBranches(d)
		if err != nil {
			return nil, err
		}
		for _, ref := range refs {
			inUse[ref] = "the rebase or bisect in " + d
		}
	}
	return inUse, nil
}

// pendingBranches are the branches a rebase or bisect in gitDir will return
// to.
func pendingBranches(gitDir string) ([]string, error) {
	var refs []string
	for _, f := range []string{"rebase-merge/head-name", "rebase-apply/head-name", "BISECT_START"} {
		raw, err := os.ReadFile(filepath.Join(gitDir, f)) // #nosec G304 -- git's own state files in a worktree's git dir
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		ref := strings.TrimSpace(string(raw))
		if !strings.HasPrefix(ref, "refs/") {
			// BISECT_START holds a short branch name, or a commit id when
			// the bisect started detached.
			ref = "refs/heads/" + ref
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

func orNone(s string) string {
	if s == "" {
		return "no reason given"
	}
	return s
}

// ticketBranches are the clone's branches the ticket owns (Branches.Owns):
// those under its prefix, and those cut for it that exist, sorted by ref.
// One its worktree was only seen on may be another ticket's, and isn't
// among them.
func (m *Manager) ticketBranches(ctx context.Context, repoPath string, names *Branches) ([]branchRef, error) {
	args := []string{"for-each-ref", "--format=%(objectname) %(refname) %(symref)"}
	if names.Prefix != "" {
		args = append(args, "refs/heads/"+names.Prefix)
	}
	for _, b := range names.Cut {
		if !names.Owns(b) {
			m.logger.Warn("keeping a branch recorded as cut for this ticket that another ticket has as cut too",
				"repo", repoPath, "branch", b)
			continue
		}
		args = append(args, "refs/heads/"+b)
	}
	if len(args) == 2 {
		// for-each-ref with no pattern lists every ref.
		return nil, nil
	}
	out, err := m.git.Run(ctx, repoPath, args...)
	if err != nil {
		return nil, err
	}
	var refs []branchRef
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		fields := strings.Fields(line)
		switch {
		case len(fields) == 3:
			// A symref among a ticket's branches isn't a branch slop-bot cut,
			// and deleting through it would delete its target.
			m.logger.Warn("ignoring a symbolic ref among a ticket's branches", "ref", fields[1], "target", fields[2])
		case len(fields) == 2 && names.Owns(strings.TrimPrefix(fields[1], "refs/heads/")):
			// for-each-ref matches a pattern by whole path components, so
			// refs/heads/feature lists feature/other too: only the exact
			// branch is the ticket's.
			refs = append(refs, branchRef{ref: fields[1], oid: fields[0]})
		}
	}
	return refs, nil
}
