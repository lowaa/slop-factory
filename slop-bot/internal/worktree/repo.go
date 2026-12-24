package worktree

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/gitx"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// remote is the remote whose HEAD names a repo's default branch.
const remote = "origin"

// lockInitializing is the lock reason git leaves on a worktree whose
// `worktree add` never finished.
const lockInitializing = "initializing"

// lockPopulating is the lock reason slop-bot's add leaves on a worktree
// until its checkout is done (see add).
const lockPopulating = "slop-bot: checking out"

// ErrNotTopLevel is a repo path inside a repo rather than its top level.
var ErrNotTopLevel = errors.New("not a repo of its own")

// Runner runs git in a directory and returns what it printed: *gitx.Git, or
// doctor's probes.
type Runner interface {
	Run(ctx context.Context, dir string, args ...string) (string, error)
}

func (m *Manager) checkRepo(ctx context.Context, p string) error { return CheckRepo(ctx, m.git, p) }

// CheckRepo checks p is a git repo's own top level (or, bare, its git dir),
// as a repo in the lookup must be. A plain directory inside some other repo
// would otherwise have git discover and act on that enclosing repo.
func CheckRepo(ctx context.Context, git Runner, p string) error {
	info, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s", ErrRepoMissing, p)
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: %s isn't a directory", ErrRepoMissing, p)
	}
	bare, err := git.Run(ctx, p, "rev-parse", "--is-bare-repository")
	if err != nil {
		return err
	}
	query := "--show-toplevel"
	if strings.TrimSpace(bare) == "true" {
		query = "--absolute-git-dir"
	}
	top, err := git.Run(ctx, p, "rev-parse", query)
	if err != nil {
		return err
	}
	want, err := filepath.Abs(p)
	if err != nil {
		return err
	}
	if want, err = filepath.EvalSymlinks(want); err != nil {
		return err
	}
	// Both sides resolved: git's answer is whatever path it was given or
	// found, which a symlink in either (macOS's /var, say) can spell
	// differently from the same directory.
	if got := resolve(strings.TrimSpace(top)); got != want {
		return fmt.Errorf("%w: %w: %s is inside the repo at %s", gitx.ErrNotARepo, ErrNotTopLevel, p, got)
	}
	return nil
}

// repoOp is one operation's view of one repo: its common git dir, found
// once, and its worktree list, read once and again only after this
// operation changes it. It belongs to one goroutine.
type repoOp struct {
	m    *Manager
	repo string
	// common is the git dir all the repo's checkouts share, symlinks
	// resolved: the key of the repo's lock.
	common string
	regs   []*registration
	listed bool
	// held is set while withLock holds the repo's lock, so admin doesn't
	// wait for itself.
	held bool
}

func (m *Manager) op(ctx context.Context, repoPath string) (*repoOp, error) {
	out, err := m.git.Run(ctx, repoPath, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	return &repoOp{m: m, repo: repoPath, common: resolve(strings.TrimSpace(out))}, nil
}

// admin runs a git command that reads or changes the repo's worktree admin
// dirs (list, add, remove, unlock) or its shared config, under the repo's
// lock. git reads and writes every worktree's admin dir as it lists, adds
// or removes one, so two tickets on one repo race inside git otherwise.
// Only these hold the lock: a checkout, its hooks, status and rev-list run
// outside it, so one ticket's hung hook can't stall another ticket on the
// repo. git run by anyone else (the user, an agent) can still race; a
// failure from that is returned.
func (o *repoOp) admin(ctx context.Context, args ...string) (string, error) {
	if !o.held {
		unlock, err := o.m.acquire(ctx, o.common)
		if err != nil {
			return "", err
		}
		defer unlock()
	}
	o.listed = false
	return o.m.git.Run(ctx, o.repo, args...)
}

// withLock holds the repo's lock across fn, for a re-check and the change
// it clears to be one step. fn must run only quick git commands that run
// no hooks.
func (o *repoOp) withLock(ctx context.Context, fn func() error) error {
	unlock, err := o.m.acquire(ctx, o.common)
	if err != nil {
		return err
	}
	defer unlock()
	o.held = true
	defer func() { o.held = false }()
	return fn()
}

// registrations is the repo's worktree list.
func (o *repoOp) registrations(ctx context.Context) ([]*registration, error) {
	if o.listed {
		return o.regs, nil
	}
	out, err := o.admin(ctx, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	o.regs, o.listed = parseRegistrations(out), true
	return o.regs, nil
}

// registration is how the worktree list has path, or nil if it isn't
// there.
func (o *repoOp) registration(ctx context.Context, path string) (*registration, error) {
	regs, err := o.registrations(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range regs {
		if r.path == path {
			return r, nil
		}
	}
	return nil, nil
}

// fresh forgets the worktree list, for a re-check that must see what git
// has now.
func (o *repoOp) fresh() { o.listed = false }

// checkWorktree checks path is a real directory (not a symlink) that git sees
// as a worktree's top level, and a worktree of the op's repo. Otherwise a
// command run there could act on the repo enclosing the workspace, on
// wherever a symlink points, or on a different repo cloned over a deleted
// worktree.
func (o *repoOp) checkWorktree(ctx context.Context, path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: %s isn't a directory", ErrCollision, path)
	}
	out, err := o.m.git.Run(ctx, path, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir")
	if errors.Is(err, gitx.ErrNotARepo) {
		return fmt.Errorf("%w: %s: %w", ErrBroken, path, err)
	}
	if err != nil {
		// A timeout or a failed fork says nothing about the worktree; the
		// caller mustn't take it for a broken one (ForceCleanup deletes those).
		return err
	}
	top, common, _ := strings.Cut(strings.TrimSpace(out), "\n")
	if got := canon(top); got != canon(path) {
		return fmt.Errorf("%w: %s (git found the repo at %s)", ErrBroken, path, got)
	}
	if got := resolve(common); got != o.common {
		return fmt.Errorf("%w: %s is a checkout of the repo at %s, not of %s", ErrCollision, path, got, o.repo)
	}
	return nil
}

// inWorktree runs git in the worktree at path, once checkWorktree passes.
func (o *repoOp) inWorktree(ctx context.Context, path string, args ...string) (string, error) {
	if err := o.checkWorktree(ctx, path); err != nil {
		return "", err
	}
	return o.m.git.Run(ctx, path, args...)
}

// base is the commit-ish a new branch starts from: origin's default branch,
// or, when origin/HEAD isn't set, the commit the main checkout is on. The
// latter is resolved to a commit id here, because "HEAD" means something
// else once it's used inside a worktree.
func (m *Manager) base(ctx context.Context, repoPath string) (string, error) {
	ref, ok, err := m.originHEAD(ctx, repoPath)
	if err != nil || ok {
		return ref, err
	}
	out, err := m.git.Run(ctx, repoPath, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		return "", fmt.Errorf("worktree: %s has no commit to start from (seed a commit first): %w", repoPath, err)
	}
	return strings.TrimSpace(out), nil
}

// originHEAD is the ref origin/HEAD points to, if it's set.
func (m *Manager) originHEAD(ctx context.Context, repoPath string) (string, bool, error) {
	out, err := m.git.Run(ctx, repoPath, "symbolic-ref", "-q", "refs/remotes/"+remote+"/HEAD")
	if gitx.IsExit(err, 1) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	ref := strings.TrimSpace(out)
	// A default-branch rename and a `fetch --prune` leave origin/HEAD
	// pointing at nothing.
	ok, err := m.refExists(ctx, repoPath, ref)
	if err != nil {
		return "", false, err
	}
	if !ok {
		return "", false, fmt.Errorf("worktree: %w: %s/HEAD in %s points at %s, which doesn't exist; "+
			"run `git remote set-head %s --auto` there", ErrNoDefaultBranch, remote, repoPath, ref, remote)
	}
	return ref, true, nil
}

// defaultRefs are what "merged into the default branch" is measured against:
// origin's default branch and the local branch of that name. Without
// origin/HEAD, it's the main checkout's branch, but only a named branch that
// isn't slop-bot's: being reachable from a detached HEAD, or from a ticket
// branch the user has checked out, isn't being merged. It may be empty, and
// then only a remote counts.
func (m *Manager) defaultRefs(ctx context.Context, repoPath string) ([]string, error) {
	ref, ok, err := m.originHEAD(ctx, repoPath)
	if err != nil {
		return nil, err
	}
	if !ok {
		out, err := m.git.Run(ctx, repoPath, "symbolic-ref", "-q", "HEAD")
		if gitx.IsExit(err, 1) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		head := strings.TrimSpace(out)
		if strings.HasPrefix(head, "refs/heads/"+BranchPrefix) {
			return nil, nil
		}
		// An unborn branch (`switch --orphan`) has no commits to be merged
		// into.
		if ok, err := m.refExists(ctx, repoPath, head); err != nil || !ok {
			return nil, err
		}
		return []string{head}, nil
	}
	refs := []string{ref}
	local := "refs/heads/" + strings.TrimPrefix(ref, "refs/remotes/"+remote+"/")
	if ok, err := m.refExists(ctx, repoPath, local); err != nil {
		return nil, err
	} else if ok {
		refs = append(refs, local)
	}
	return refs, nil
}

func (m *Manager) branchExists(ctx context.Context, repoPath, branch string) (bool, error) {
	return m.refExists(ctx, repoPath, "refs/heads/"+branch)
}

func (m *Manager) refExists(ctx context.Context, repoPath, ref string) (bool, error) {
	_, err := m.git.Run(ctx, repoPath, "show-ref", "--verify", "--quiet", ref)
	switch {
	case err == nil:
		return true, nil
	case gitx.IsExit(err, 1):
		return false, nil
	default:
		return false, err
	}
}

// unsaved counts the commits reachable from tip that are on no remote and
// not reachable from any of keep.
func (m *Manager) unsaved(ctx context.Context, dir, tip string, keep ...string) (int, error) {
	args := append([]string{"rev-list", "--count", tip, "--not", "--remotes"}, keep...)
	out, err := m.git.Run(ctx, dir, args...)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return 0, fmt.Errorf("worktree: rev-list count %q: %w", out, err)
	}
	return n, nil
}

// rescue puts a detached HEAD's commits on a ticket branch, so they survive
// the worktree registration that alone holds them. Cleanup then treats them
// like any other ticket branch.
func (m *Manager) rescue(ctx context.Context, repo, repoPath string, ticket ident.TicketID, head string) error {
	n, err := m.unsaved(ctx, repoPath, head, "--branches")
	if err != nil || n == 0 {
		return err
	}
	// The full id: no branch holds head (unsaved said so), so a branch of
	// this name that exists has been moved, and must not be taken as saving it.
	branch, err := m.branchName(ctx, ticket, "detached-"+head)
	if err != nil {
		return err
	}
	if ok, err := m.branchExists(ctx, repoPath, branch); err != nil {
		return err
	} else if ok {
		return fmt.Errorf("worktree: %w: %s exists but no longer holds %s; detached commits there are unsaved",
			ErrUnsavedWork, branch, head)
	}
	if err := m.names.Record(ctx, ticket, repo, branch); err != nil {
		return err
	}
	m.logger.Warn("saving a detached HEAD's commits to a branch", "repo", repoPath, "branch", branch, "head", head)
	_, err = m.git.Run(ctx, repoPath, "branch", "--", branch, head)
	return err
}

// registration is one entry of a repo's worktree list.
type registration struct {
	path       string
	head       string
	branch     string
	detached   bool
	locked     bool
	lockReason string
}

func parseRegistrations(out string) []*registration {
	var regs []*registration
	for _, rec := range strings.Split(out, "\x00\x00") {
		reg := &registration{}
		for _, line := range strings.Split(rec, "\x00") {
			key, val, _ := strings.Cut(line, " ")
			switch key {
			case "worktree":
				reg.path = canon(val)
			case "HEAD":
				reg.head = val
			case "branch":
				reg.branch = strings.TrimPrefix(val, "refs/heads/")
			case "detached":
				reg.detached = true
			case "locked":
				reg.locked, reg.lockReason = true, val
			}
		}
		if reg.path != "" {
			regs = append(regs, reg)
		}
	}
	return regs
}

// kind is what is at a ticket's worktree path, as git and the disk see it.
type kind int

const (
	// absent: neither registered nor on disk.
	absent kind = iota
	// working: registered and on disk.
	working
	// missing: registered, its directory deleted.
	missing
	// lockedMissing: registered and locked, its directory missing: git's
	// way of saying "on storage that isn't mounted".
	lockedMissing
	// initializing: a `git worktree add` that never finished.
	initializing
	// populating: slop-bot's add whose checkout never finished (add).
	populating
	// foreign: on disk but no worktree of the repo.
	foreign
)

// classify is the one place reg and present are read for what they mean.
func classify(reg *registration, present bool) kind {
	switch {
	case reg == nil && present:
		return foreign
	case reg == nil:
		return absent
	case reg.locked && reg.lockReason == lockInitializing:
		return initializing
	case reg.locked && reg.lockReason == lockPopulating && present:
		return populating
	case present:
		return working
	case reg.locked && reg.lockReason != lockPopulating:
		return lockedMissing
	default:
		// Our own half-made worktree whose directory went is stale too.
		return missing
	}
}

// unregister drops the registration of a worktree whose directory is gone.
// It touches only that one: `git worktree prune` would also drop every other
// stale registration in the repo, the user's own included, and with them the
// HEAD and index that are all that's left of a worktree on unmounted storage.
// Forced, because git won't otherwise drop a locked one.
func (o *repoOp) unregister(ctx context.Context, path string) error {
	o.m.logger.Info("dropping stale worktree registration", "repo", o.repo, "path", path)
	_, err := o.admin(ctx, "worktree", "remove", "--force", "--force", path)
	return err
}

// resolve is p with every symlink resolved, or p cleaned if it can't be.
func resolve(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// acquire takes the lock keyed key, giving up when ctx is done.
func (m *Manager) acquire(ctx context.Context, key string) (func(), error) {
	l, _ := m.locks.LoadOrStore(key, make(repoLock, 1))
	lock := l.(repoLock)
	select {
	case lock <- struct{}{}:
		return func() { <-lock }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("worktree: waiting for the lock on %s: %w", key, ctx.Err())
	}
}

// repoLock is a one-slot semaphore: full while held.
type repoLock chan struct{}

// canon resolves symlinks in p's parent, as git does when it records a
// worktree, but not in p itself: a symlink at t<ticket>-<repo> must not pass
// for whatever it points at.
func canon(p string) string {
	p = filepath.Clean(p)
	if dir, err := filepath.EvalSymlinks(filepath.Dir(p)); err == nil {
		return filepath.Join(dir, filepath.Base(p))
	}
	return p
}
