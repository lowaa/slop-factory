// Package worktree manages the git worktrees an agent works in: one per repo
// a ticket touches, flat under the workspace dir as t<ticket>-<repo>, kept for
// the ticket's whole life and removed at its end without throwing work away.
//
// Callers serialise calls for one ticket. Calls for different tickets may run
// at once: Manager serialises its own git worktree operations per repo.
package worktree

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

var (
	// ErrInvalidName is a ticket id, repo or branch name that isn't safe in a
	// path or a ref.
	ErrInvalidName = errors.New("invalid name")
	// ErrUnknownRepo is a repo name the lookup doesn't have.
	ErrUnknownRepo = errors.New("repo not in the repo lookup")
	// ErrRepoMissing is a looked-up repo whose path isn't there.
	ErrRepoMissing = errors.New("repo path missing")
	// ErrCollision is a worktree path already taken by something that isn't
	// this repo's worktree.
	ErrCollision = errors.New("worktree path is taken by something else")
	// ErrNotOurs is a Worktree that doesn't belong to the ticket, or whose
	// path isn't where Manager puts that ticket's worktree: a guard against
	// removing an arbitrary directory on a bad record.
	ErrNotOurs = errors.New("worktree does not belong to this ticket")
	// ErrBroken is a worktree git doesn't see as a working one: its .git
	// link was deleted or points nowhere, its creation was interrupted, or it
	// is locked while its directory is missing. ForceCleanup (`slop-bot worktrees
	// clean --force`) clears all but a
	// .git link pointing nowhere, which it won't delete unseen: that one the
	// user removes by hand.
	ErrBroken = errors.New("worktree isn't a working git worktree")
	// ErrBranchRefused is a branch Create/recover won't attach a worktree to:
	// a recorded branch that is gone, or an unrecorded existing branch that
	// isn't demonstrably the ticket's current work. Distinct from ErrBroken
	// so the recovery hint for a broken worktree isn't given for a branch.
	ErrBranchRefused = errors.New("worktree branch refused")
	// ErrNoDefaultBranch is an origin/HEAD that points at a ref that's gone.
	ErrNoDefaultBranch = errors.New("default branch not found")
	// ErrUnsavedWork is an operation that would leave commits on no branch.
	ErrUnsavedWork = errors.New("commits would be left on no branch")
	// ErrLeftover is a removal git half-finished: the worktree is
	// unregistered but files it couldn't delete remain.
	ErrLeftover = errors.New("worktree directory left behind")
)

// Repos is the repo lookup; *config.Config satisfies it.
type Repos interface {
	Repo(name string) (*config.Repo, bool)
}

// Worktree is one ticket's checkout of one repo. state.db records these.
type Worktree struct {
	Ticket ident.TicketID
	Repo   string
	// RepoPath is the repo's main checkout, the one the worktree hangs off.
	RepoPath string
	Path     string
	// Branch is the branch checked out, as a short name; empty when detached.
	Branch string
	// Primary marks the harness's cwd.
	Primary bool
}

// Options configures a Manager.
type Options struct {
	WorkspaceDir string
	Repos        Repos
	Git          *gitx.Git
	// Reviews tells work that landed squashed or rebased from work that
	// would be lost.
	Reviews Reviews
	// Names says what a ticket's branches are called, and which it has.
	Names  Names
	Logger *slog.Logger
}

// Manager creates, branches and cleans up ticket worktrees.
type Manager struct {
	workspace string
	repos     Repos
	git       *gitx.Git
	reviews   Reviews
	names     Names
	logger    *slog.Logger
	// locks holds a repoLock per repo, keyed on its common git dir.
	locks sync.Map
	// beforeRecheck, set only by tests, runs between Cleanup's unlocked
	// checks and its re-check under the lock.
	beforeRecheck func()
}

// NewManager makes the workspace dir if need be.
func NewManager(opts *Options) (*Manager, error) {
	if !filepath.IsAbs(opts.WorkspaceDir) {
		return nil, fmt.Errorf("worktree: workspace dir %q isn't absolute", opts.WorkspaceDir)
	}
	if opts.Repos == nil || opts.Git == nil || opts.Reviews == nil || opts.Names == nil || opts.Logger == nil {
		return nil, errors.New("worktree: Repos, Git, Reviews, Names and Logger are required")
	}
	if err := os.MkdirAll(opts.WorkspaceDir, 0o750); err != nil {
		return nil, fmt.Errorf("worktree: workspace dir: %w", err)
	}
	// git records worktree paths with symlinks resolved; resolving ours once
	// lets the two be compared as strings.
	ws, err := filepath.EvalSymlinks(opts.WorkspaceDir)
	if err != nil {
		return nil, fmt.Errorf("worktree: workspace dir: %w", err)
	}
	return &Manager{workspace: ws, repos: opts.Repos, git: opts.Git, reviews: opts.Reviews, names: opts.Names, logger: opts.Logger}, nil
}

type repoRef struct {
	name string
	path string
}

// Create gives ticket a worktree in each of repos, primary among them, at
// <workspace>/t<ticket>-<repo>. A new worktree is on a new branch,
// <the ticket's prefix>work (Names.Prefix), cut from the repo's default branch as origin/HEAD
// names it, or from the commit the main checkout is on when there's no
// origin/HEAD. Nothing is fetched: the agent brings its branch up to date
// itself.
//
// It is idempotent: a worktree already there for this ticket and repo is
// reused as it stands, whatever branch it is on, since one ticket makes
// several PRs from the same worktree. One whose directory was deleted is
// re-added on the branch it was on (a detached HEAD's commits are first
// saved to a ticket branch). It never guesses a branch: a missing worktree
// whose recorded branch is gone, or an existing branch that isn't current
// work, is refused with ErrBranchRefused. On error, the worktrees made so far are returned
// with it, so the caller can record them, including the one that failed if
// git got as far as making it (a post-checkout hook can fail after that).
func (m *Manager) Create(ctx context.Context, ticket ident.TicketID, repos []string, primary string) ([]*Worktree, error) {
	refs, err := m.resolve(ctx, ticket, repos, primary)
	if err != nil {
		return nil, err
	}
	out := make([]*Worktree, 0, len(refs))
	for _, r := range refs {
		wt, made, err := m.ensure(ctx, ticket, r)
		if err != nil {
			if made != nil {
				made.Primary = r.name == primary
				out = append(out, made)
			}
			return out, fmt.Errorf("worktree: ticket %s, repo %s: %w", ticket, r.name, err)
		}
		wt.Primary = r.name == primary
		out = append(out, wt)
	}
	return out, nil
}

// resolve checks every name and repo before anything is made, so a config
// mistake doesn't leave half a ticket's worktrees behind.
func (m *Manager) resolve(ctx context.Context, ticket ident.TicketID, repos []string, primary string) ([]repoRef, error) {
	if err := validTicket(ticket); err != nil {
		return nil, fmt.Errorf("worktree: %w", err)
	}
	if len(repos) == 0 {
		return nil, errors.New("worktree: no repos given")
	}
	seen := map[string]bool{}
	refs := make([]repoRef, 0, len(repos))
	for _, name := range repos {
		if seen[name] {
			return nil, fmt.Errorf("worktree: repo %q listed twice", name)
		}
		seen[name] = true
		p, err := m.repoPath(ctx, name)
		if err != nil {
			return nil, err
		}
		refs = append(refs, repoRef{name: name, path: p})
	}
	if !seen[primary] {
		return nil, fmt.Errorf("worktree: primary repo %q isn't among the ticket's repos", primary)
	}
	return refs, nil
}

func (m *Manager) repoPath(ctx context.Context, name string) (string, error) {
	if err := validRepo(name); err != nil {
		return "", fmt.Errorf("worktree: %w", err)
	}
	r, ok := m.repos.Repo(name)
	if !ok {
		return "", fmt.Errorf("worktree: %w: %q", ErrUnknownRepo, name)
	}
	if err := m.checkRepo(ctx, r.Path); err != nil {
		return "", fmt.Errorf("worktree: repo %q: %w", name, err)
	}
	return r.Path, nil
}

func (m *Manager) path(ticket ident.TicketID, repo string) string {
	return filepath.Join(m.workspace, DirName(ticket, repo))
}

// probeTimeout bounds the git calls that find out what a failed operation
// left behind. They run detached from the caller's context, because a
// cancelled or expired one is often why the operation failed.
const probeTimeout = 10 * time.Second

func probeContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), probeTimeout)
}

// ensure makes or reuses the ticket's worktree of r. When it fails, it
// also returns the worktree git made anyway, if any: a post-checkout hook
// can fail, or the context expire, once the checkout is done.
func (m *Manager) ensure(ctx context.Context, ticket ident.TicketID, r repoRef) (*Worktree, *Worktree, error) {
	op, err := m.op(ctx, r.path)
	if err != nil {
		return nil, nil, err
	}
	wt := &Worktree{Ticket: ticket, Repo: r.name, RepoPath: r.path, Path: m.path(ticket, r.name)}
	reg, err := op.registration(ctx, wt.Path)
	if err != nil {
		return nil, nil, err
	}
	present, err := exists(wt.Path)
	if err != nil {
		return nil, nil, err
	}
	switch classify(reg, present) {
	case initializing:
		return nil, nil, fmt.Errorf("%w: %s: an earlier `git worktree add` was interrupted; "+
			"remove it by hand: `git -C %s worktree unlock %s && git -C %s worktree remove --force --force %s`",
			ErrBroken, wt.Path, r.path, wt.Path, r.path, wt.Path)
	case populating:
		// An earlier Create stopped between the add and the end of its
		// checkout; it never returned the worktree, so nobody has used it.
		return m.finishPopulating(ctx, op, wt, reg)
	case working:
		if err := op.checkWorktree(ctx, wt.Path); err != nil {
			return nil, nil, err
		}
		wt.Branch = reg.branch
		m.logger.Info("reusing worktree", "ticket", ticket, "repo", r.name, "path", wt.Path, "branch", wt.Branch)
		return wt, nil, nil
	case lockedMissing:
		return nil, nil, fmt.Errorf("%w: %s is locked (%s) but missing; remount it, or drop its registration by hand: "+
			"`git -C %s worktree unlock %s && git -C %s worktree prune`",
			ErrBroken, wt.Path, reg.lockReason, r.path, wt.Path, r.path)
	case missing:
		return m.recover(ctx, op, wt, reg)
	case foreign:
		return nil, nil, fmt.Errorf("%w: %s exists but isn't a worktree of %s", ErrCollision, wt.Path, r.path)
	}
	if res, err := m.readResume(ticket, r.name); err != nil {
		return nil, nil, err
	} else if res != nil {
		// An earlier recover dropped the registration but never re-added it.
		return m.reAdd(ctx, op, wt, res)
	}
	first, err := m.branchName(ctx, ticket, FirstBranch)
	if err != nil {
		return nil, nil, err
	}
	return m.add(ctx, op, wt, first, false)
}

// Prefix is what ticket's new branches are named under (Names.Prefix).
func (m *Manager) Prefix(ctx context.Context, ticket ident.TicketID) (string, error) {
	return m.names.Prefix(ctx, ticket)
}

// branchName is the branch called leaf among ticket's.
func (m *Manager) branchName(ctx context.Context, ticket ident.TicketID, leaf string) (string, error) {
	prefix, err := m.names.Prefix(ctx, ticket)
	if err != nil {
		return "", fmt.Errorf("worktree: naming ticket %s's branch: %w", ticket, err)
	}
	return prefix + leaf, nil
}

// finishPopulating completes a worktree left locked by an interrupted add.
// A branch attach records the branch in a resume marker before the detached
// add, so a crash before HEAD is pointed at the branch still finishes on it.
func (m *Manager) finishPopulating(ctx context.Context, op *repoOp, wt *Worktree, reg *registration) (*Worktree, *Worktree, error) {
	wt.Branch = reg.branch
	if reg.branch == "" {
		res, err := m.readResume(wt.Ticket, wt.Repo)
		if err != nil {
			return nil, nil, err
		}
		if res != nil && res.Branch != "" {
			if err := m.attachPopulating(ctx, op, wt, res.Branch); err != nil {
				return nil, nil, err
			}
			wt.Branch = res.Branch
		}
	}
	got, made, err := m.finishAdd(ctx, op, wt)
	if got != nil || made != nil {
		m.dropResume(wt.Ticket, wt.Repo)
	}
	return got, made, err
}

func (m *Manager) attachPopulating(ctx context.Context, op *repoOp, wt *Worktree, branch string) error {
	ok, err := m.branchExists(ctx, wt.RepoPath, branch)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: the interrupted checkout's recorded branch %s no longer exists; "+
			"remove %s to start fresh", ErrBranchRefused, branch, wt.Path)
	}
	regs, err := op.registrations(ctx)
	if err != nil {
		return err
	}
	if err := m.refuseCheckedOutBranch(regs, wt, branch); err != nil {
		return err
	}
	_, err = m.git.Run(ctx, wt.Path, "symbolic-ref", "HEAD", "refs/heads/"+branch)
	return err
}

// recover re-adds a worktree whose directory was deleted, on the branch it
// was on, so the agent carries on with the PR it was working on. git must
// drop the stale registration first, and with it the only record of that
// branch, so the branch (or detached HEAD) goes into a resume file before:
// a failed or interrupted add is then retried on the same branch.
func (m *Manager) recover(ctx context.Context, op *repoOp, wt *Worktree, reg *registration) (*Worktree, *Worktree, error) {
	if err := m.saveAutostashes(ctx, op, wt.Path); err != nil {
		return nil, nil, err
	}
	if !reg.detached && reg.branch != "" {
		ok, err := m.branchExists(ctx, wt.RepoPath, reg.branch)
		if err != nil {
			return nil, nil, err
		}
		if !ok {
			m.dropResume(wt.Ticket, wt.Repo)
			return nil, nil, fmt.Errorf("%w: the deleted worktree's recorded branch %s no longer exists; "+
				"refusing to fall back to another branch and leaving %s's git worktree registration intact "+
				"so its reflog/ORIG_HEAD can still help recover %s; recover %s (e.g. from origin or the reflog), "+
				"or remove only this worktree's registration with `git -C %s worktree remove --force --force %s` to start fresh",
				ErrBranchRefused, reg.branch, wt.Path, reg.branch, reg.branch,
				wt.RepoPath, wt.Path)
		}
	}
	res := &resume{Branch: reg.branch}
	if reg.detached {
		if err := m.rescue(ctx, wt.Repo, wt.RepoPath, wt.Ticket, reg.head); err != nil {
			return nil, nil, err
		}
		res = &resume{Head: reg.head}
	}
	if err := m.writeResume(wt.Ticket, wt.Repo, res); err != nil {
		return nil, nil, err
	}
	if err := op.unregister(ctx, wt.Path); err != nil {
		return nil, nil, err
	}
	return m.reAdd(ctx, op, wt, res)
}

// reAdd adds wt back as res says it was, and drops the resume file once it's
// there.
func (m *Manager) reAdd(ctx context.Context, op *repoOp, wt *Worktree, res *resume) (*Worktree, *Worktree, error) {
	var (
		got, made *Worktree
		err       error
	)
	if res.Head != "" {
		if _, err = op.admin(ctx, addArgs("--detach", wt.Path, res.Head)...); err == nil {
			m.logger.Info("re-added worktree", "ticket", wt.Ticket, "repo", wt.Repo, "path", wt.Path, "head", res.Head)
			got, made, err = m.finishAdd(ctx, op, wt)
		}
	} else {
		if res.Branch == "" {
			return nil, nil, fmt.Errorf("%w: the deleted worktree %s has no recorded branch; "+
				"refusing to guess or fall back to a new branch; remove %s to start fresh",
				ErrBranchRefused, wt.Path, m.resumePath(wt.Ticket, wt.Repo))
		}
		ok, existsErr := m.branchExists(ctx, wt.RepoPath, res.Branch)
		if existsErr != nil {
			return nil, nil, existsErr
		}
		if !ok {
			return nil, nil, fmt.Errorf("%w: the deleted worktree's recorded branch %s no longer exists; "+
				"refusing to fall back to another branch; recover %s (e.g. from origin or the reflog) before trying again, "+
				"or remove %s to start fresh",
				ErrBranchRefused, res.Branch, res.Branch, m.resumePath(wt.Ticket, wt.Repo))
		}
		got, made, err = m.add(ctx, op, wt, res.Branch, true)
	}
	if got != nil || made != nil {
		m.dropResume(wt.Ticket, wt.Repo)
	}
	return got, made, err
}

// addArgs is `git worktree add` with no checkout, the worktree left locked
// for finishAdd: the checkout runs the post-checkout hook, which can take
// as long as it likes, and must not do so under the repo's lock.
func addArgs(rest ...string) []string {
	return append([]string{"worktree", "add", "--quiet", "--no-checkout", "--lock", "--reason", lockPopulating}, rest...)
}

// add makes the worktree on branch, cutting the branch from the default
// branch if it doesn't exist yet.
func (m *Manager) add(ctx context.Context, op *repoOp, wt *Worktree, branch string, recorded bool) (*Worktree, *Worktree, error) {
	ok, err := m.branchExists(ctx, wt.RepoPath, branch)
	if err != nil {
		return nil, nil, err
	}
	if ok && !recorded {
		if err = m.checkExistingBranch(ctx, wt, branch); err != nil {
			return nil, nil, err
		}
	}
	if !ok && recorded {
		return nil, nil, fmt.Errorf("%w: the worktree's recorded branch %s no longer exists; refusing to recreate it; "+
			"recover it or remove %s to start fresh", ErrBranchRefused, branch, m.resumePath(wt.Ticket, wt.Repo))
	}
	if err := m.recordAdded(ctx, wt, branch, ok); err != nil {
		return nil, nil, err
	}
	if ok {
		err = m.attachExisting(ctx, op, wt, branch, recorded)
	} else {
		var base string
		if base, err = m.base(ctx, wt.RepoPath); err != nil {
			return nil, nil, err
		}
		// --no-track: an upstream of origin/main would make the agent's
		// plain `git push` aim at main.
		_, err = op.admin(ctx, addArgs("--no-track", "-b", branch, wt.Path, base)...)
	}
	if err != nil {
		return nil, nil, err
	}
	wt.Branch = branch
	m.logger.Info("added worktree", "ticket", wt.Ticket, "repo", wt.Repo, "path", wt.Path, "branch", branch)
	got, made, err := m.finishAdd(ctx, op, wt)
	if got != nil || made != nil {
		m.dropResume(wt.Ticket, wt.Repo)
	}
	return got, made, err
}

// recordAdded records the branch add puts wt on, before it is made or
// attached: a branch recorded and never made is harmless, one made and never
// recorded would be nobody's. Only a branch add cuts, or one under the
// ticket's own prefix, is recorded as cut for it. An existing one elsewhere
// may be another ticket's that the worktree was lost on, so attaching it
// again records it as seen.
func (m *Manager) recordAdded(ctx context.Context, wt *Worktree, branch string, existed bool) error {
	if !existed {
		return m.names.Record(ctx, wt.Ticket, wt.Repo, branch)
	}
	names, err := m.names.Branches(ctx, wt.Ticket, wt.Repo)
	if err != nil {
		return fmt.Errorf("worktree: reading ticket %s's branches: %w", wt.Ticket, err)
	}
	if names.under(branch) {
		return m.names.Record(ctx, wt.Ticket, wt.Repo, branch)
	}
	return m.names.RecordSeen(ctx, wt.Ticket, wt.Repo, branch)
}

// attachExisting adds a worktree on an existing local branch without giving
// git a chance to guess it from a remote-tracking branch. It makes the
// worktree detached at the branch's commit under the repo lock, re-checks the
// branch still points there, then points HEAD at the local branch; a branch
// that vanished or moved is rolled back and refused.
func (m *Manager) attachExisting(ctx context.Context, op *repoOp, wt *Worktree, branch string, recorded bool) error {
	gone := func() error { return m.attachGoneError(wt, branch, recorded) }
	return op.withLock(ctx, func() error {
		ok, err := m.branchExists(ctx, wt.RepoPath, branch)
		if err != nil {
			return err
		}
		if !ok {
			return gone()
		}
		op.fresh()
		regs, err := op.registrations(ctx)
		if err != nil {
			return err
		}
		if err := m.refuseCheckedOutBranch(regs, wt, branch); err != nil {
			return err
		}
		tip, err := m.branchTip(ctx, wt.RepoPath, branch)
		if err != nil {
			return err
		}
		return m.withAttachMarker(ctx, wt, branch, func() error {
			if _, err := op.admin(ctx, addArgs("--detach", wt.Path, tip)...); err != nil {
				return err
			}
			return m.pointAtAttachedBranch(ctx, op, wt, branch, tip, gone)
		})
	})
}

func (m *Manager) attachGoneError(wt *Worktree, branch string, recorded bool) error {
	if recorded {
		return fmt.Errorf("%w: the worktree's recorded branch %s no longer exists; refusing to recreate it; "+
			"recover it or remove %s to start fresh", ErrBranchRefused, branch, m.resumePath(wt.Ticket, wt.Repo))
	}
	return fmt.Errorf("%w: branch %s no longer exists; refusing to recreate it from a remote-tracking branch",
		ErrBranchRefused, branch)
}

func (m *Manager) withAttachMarker(ctx context.Context, wt *Worktree, branch string, run func() error) error {
	res, err := m.readResume(wt.Ticket, wt.Repo)
	if err != nil {
		return err
	}
	created := false
	if res == nil {
		if err := m.writeResume(wt.Ticket, wt.Repo, &resume{Branch: branch}); err != nil {
			return err
		}
		created = true
	}
	err = run()
	if err != nil && created {
		m.dropResume(wt.Ticket, wt.Repo)
	}
	return err
}

func (m *Manager) refuseCheckedOutBranch(regs []*registration, wt *Worktree, branch string) error {
	for _, reg := range regs {
		if reg.branch == branch && reg.path != wt.Path {
			return fmt.Errorf("%w: branch %s is already checked out in %s", ErrBranchRefused, branch, m.holderDescription(reg.path))
		}
	}
	return nil
}

func (m *Manager) pointAtAttachedBranch(ctx context.Context, op *repoOp, wt *Worktree, branch, tip string, gone func() error) error {
	ok, err := m.branchExists(ctx, wt.RepoPath, branch)
	if err != nil {
		return m.rollBack(ctx, op, wt, err)
	}
	if !ok {
		return m.rollBack(ctx, op, wt, gone())
	}
	now, err := m.branchTip(ctx, wt.RepoPath, branch)
	if err != nil {
		return m.rollBack(ctx, op, wt, err)
	}
	if now != tip {
		return m.rollBack(ctx, op, wt, fmt.Errorf("%w: branch %s moved while attaching it", ErrBranchRefused, branch))
	}
	if _, err := m.git.Run(ctx, wt.Path, "symbolic-ref", "HEAD", "refs/heads/"+branch); err != nil {
		return m.rollBack(ctx, op, wt, err)
	}
	return nil
}

// finishAdd does what `git worktree add` would have done after making the
// admin dir, outside the repo's lock: checks the worktree out (as git
// does, with `reset --hard`), unlocks it, and runs post-checkout with the
// arguments git gives it for a new worktree. A checkout that fails is
// rolled back, so a half-made worktree is never handed out; once it is
// checked out, a failure returns it as made. A worktree that has an index
// is past its checkout, so a second call (after a crash) only finishes.
func (m *Manager) finishAdd(ctx context.Context, op *repoOp, wt *Worktree) (*Worktree, *Worktree, error) {
	out, err := m.git.Run(ctx, wt.Path, "rev-parse", "--path-format=absolute", "--git-path", "index", "HEAD")
	if err != nil {
		return nil, nil, m.rollBack(ctx, op, wt, err)
	}
	index, head, _ := strings.Cut(strings.TrimSpace(out), "\n")
	checkedOut, err := exists(index)
	if err != nil {
		return nil, nil, m.rollBack(ctx, op, wt, err)
	}
	if !checkedOut {
		if _, err := m.git.Run(ctx, wt.Path, "reset", "--hard", "--quiet", "--no-recurse-submodules"); err != nil {
			return nil, nil, m.rollBack(ctx, op, wt, err)
		}
	}
	if _, err := op.admin(ctx, "worktree", "unlock", wt.Path); err != nil {
		return nil, wt, err
	}
	null := strings.Repeat("0", len(head))
	if _, err := m.git.Run(ctx, wt.Path, "hook", "run", "--ignore-missing", "post-checkout", "--", null, head, "1"); err != nil {
		return nil, wt, err
	}
	return wt, nil, nil
}

// rollBack removes a half-made worktree, which nobody has had.
// It runs detached from ctx, which is often why the checkout failed; if it
// fails too, the worktree stays locked as populating, and the next Create
// of it finishes the job.
func (m *Manager) rollBack(ctx context.Context, op *repoOp, wt *Worktree, cause error) error {
	pctx, cancel := probeContext(ctx)
	defer cancel()
	if _, err := op.admin(pctx, "worktree", "remove", "--force", "--force", wt.Path); err != nil {
		return errors.Join(cause, fmt.Errorf("worktree: removing the half-made %s: %w", wt.Path, err))
	}
	return cause
}

// NewBranch cuts a new branch, <the ticket's prefix><name>, in an existing
// worktree for the ticket's next PR. Like Create, it starts from the repo's
// default branch, not from the previous PR's branch, which stays as it is.
// Local changes carry over unless they conflict, in which case git refuses.
// It refuses to leave a detached HEAD's commits on no branch. If git switched
// but then failed (a post-checkout hook), the new Worktree comes back with
// the error, since the branch now exists. It takes no repo lock: a switch
// changes only its own worktree and a ref, which git locks itself.
func (m *Manager) NewBranch(ctx context.Context, wt *Worktree, name string) (*Worktree, error) {
	if err := m.owns(ctx, wt.Ticket, wt); err != nil {
		return nil, err
	}
	if err := validLeaf(name); err != nil {
		return nil, fmt.Errorf("worktree: %w", err)
	}
	op, err := m.op(ctx, wt.RepoPath)
	if err != nil {
		return nil, err
	}
	branch, err := m.branchName(ctx, wt.Ticket, name)
	if err != nil {
		return nil, err
	}
	if _, err := m.git.Run(ctx, wt.RepoPath, "check-ref-format", "--branch", branch); err != nil {
		return nil, fmt.Errorf("worktree: %w: branch name %q: %w", ErrInvalidName, branch, err)
	}
	path := m.path(wt.Ticket, wt.Repo)
	if err := op.checkWorktree(ctx, path); err != nil {
		return nil, fmt.Errorf("worktree: %w", err)
	}
	if err := m.refuseDetachedWork(ctx, path); err != nil {
		return nil, err
	}
	base, err := m.base(ctx, wt.RepoPath)
	if err != nil {
		return nil, fmt.Errorf("worktree: %w", err)
	}
	existed, err := m.branchExists(ctx, wt.RepoPath, branch)
	if err != nil {
		return nil, err
	}
	if existed {
		return nil, fmt.Errorf("worktree: %w: %s", gitx.ErrBranchExists, branch)
	}
	// Recorded before it exists: a branch recorded and never made is
	// harmless, one made and never recorded would be nobody's.
	if err := m.names.Record(ctx, wt.Ticket, wt.Repo, branch); err != nil {
		return nil, err
	}
	next := *wt
	next.Branch = branch
	if _, err := m.git.Run(ctx, path, "switch", "--quiet", "--no-track", "-c", branch, base); err != nil {
		err = fmt.Errorf("worktree: new branch in %s: %w", path, err)
		// The branch didn't exist before, so being on it now means git made
		// it and switched before failing.
		pctx, cancel := probeContext(ctx)
		defer cancel()
		if cur, curErr := m.git.Run(pctx, path, "branch", "--show-current"); curErr == nil && strings.TrimSpace(cur) == branch {
			return &next, err
		}
		return nil, err
	}
	m.logger.Info("new branch", "ticket", wt.Ticket, "repo", wt.Repo, "branch", branch)
	return &next, nil
}

// refuseDetachedWork stops a switch away from a detached HEAD whose commits
// are on no branch or remote: git would only warn, and they'd be left
// reachable from the worktree's reflog alone.
func (m *Manager) refuseDetachedWork(ctx context.Context, path string) error {
	_, err := m.git.Run(ctx, path, "symbolic-ref", "-q", "HEAD")
	if err == nil {
		return nil
	}
	if !gitx.IsExit(err, 1) {
		return err
	}
	n, err := m.unsaved(ctx, path, "HEAD", "--branches")
	if err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("worktree: %w: %s has a detached HEAD with %s on no branch; put them on a branch first",
			ErrUnsavedWork, path, plural(n, "commit"))
	}
	return nil
}

// owns checks wt is ticket's, sits exactly where Manager would have put it,
// and hangs off a real repo.
func (m *Manager) owns(ctx context.Context, ticket ident.TicketID, wt *Worktree) error {
	if err := validTicket(ticket); err != nil {
		return fmt.Errorf("worktree: %w", err)
	}
	if err := validRepo(wt.Repo); err != nil {
		return fmt.Errorf("worktree: %w", err)
	}
	want := m.path(ticket, wt.Repo)
	if wt.Ticket != ticket || canon(wt.Path) != want {
		return fmt.Errorf("worktree: %w: %s (ticket %s) isn't %s", ErrNotOurs, wt.Path, wt.Ticket, want)
	}
	if err := m.checkRepo(ctx, wt.RepoPath); err != nil {
		return fmt.Errorf("worktree: repo %q: %w", wt.Repo, err)
	}
	return nil
}

// exists reports whether anything, a symlink included, is at p.
func exists(p string) (bool, error) {
	_, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
