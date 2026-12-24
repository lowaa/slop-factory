// Package reviews finds each ticket's reviews (pull requests, merge
// requests) on its repos' forges, by the branches its agent works on, and
// keeps them in state.db, so a status read never calls a forge. A repo with
// no forge (no remote, an unknown host, the forge's CLI failing) has no
// review, and nothing an agent does fails for it.
package reviews

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketlock"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// ErrMismatch is a review URL given for a ticket that isn't one of its
// reviews: on none of its repos' projects, or merging another branch.
var ErrMismatch = errors.New("the review isn't this ticket's")

// errUnchecked is a Check that couldn't finish asking a forge; it is not a
// mismatch.
var errUnchecked = errors.New("reviews: unchecked")

const (
	// DefaultTimeout bounds one ticket's lookups, every repo's together.
	DefaultTimeout = 30 * time.Second
	// DefaultMinInterval is how soon a background refresh of a ticket may
	// follow its last lookup: agents set their notes often.
	DefaultMinInterval = time.Minute
)

// Store keeps the reviews (state.Reviews).
type Store interface {
	Put(ctx context.Context, r *state.Review) error
	ForTicket(ctx context.Context, ticket ident.TicketID) ([]state.Review, error)
}

// Agents finds the agent whose worktrees a ticket's branches are in
// (state.Agents).
type Agents interface {
	LatestForTicket(ctx context.Context, ticket ident.TicketID) (*state.Agent, error)
}

// Workflow reads the ticket's workflow row (state.WorkflowTickets), whose PR
// is the review the ticket is currently working on. Optional.
type Workflow interface {
	Find(ctx context.Context, ticket ident.TicketID) (*state.Workflow, error)
}

// Repos is the repo lookup (config.Config).
type Repos interface {
	Repo(name string) (*config.Repo, bool)
}

// Git runs git (gitx.Git).
type Git interface {
	Run(ctx context.Context, dir string, args ...string) (string, error)
}

// Forges resolves a repo's forge (forge.Set).
type Forges interface {
	Resolve(remote string, s *forge.Setting) (forge.Forge, *forge.Project, error)
}

// Options are a Service's inputs.
type Options struct {
	Store    Store
	Agents   Agents
	Workflow Workflow
	// WorkflowEnabled reports whether workflow rows are current; nil means
	// they always are. When false, stale rows are ignored.
	WorkflowEnabled func() bool
	Repos           Repos
	Git             Git
	Forges          Forges
	Logger          *slog.Logger
	Clock           clock.Clock
	// Timeout is DefaultTimeout when zero.
	Timeout time.Duration
	// MinInterval is DefaultMinInterval when zero.
	MinInterval time.Duration
}

// Service finds and keeps tickets' reviews. Close it when done.
type Service struct {
	o *Options

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	// lookups is held for each lookup of a ticket's reviews, so one that
	// started earlier (a background refresh on a slow forge) can't store
	// what it found over a later one's newer find.
	lookups ticketlock.Locks

	mu sync.Mutex
	// busy is the tickets a background refresh is running for.
	busy map[ident.TicketID]bool
	// last is when each ticket was last looked up.
	last   map[ident.TicketID]time.Time
	closed bool
}

// New makes a Service.
func New(o *Options) *Service {
	if o.Timeout == 0 {
		o.Timeout = DefaultTimeout
	}
	if o.MinInterval == 0 {
		o.MinInterval = DefaultMinInterval
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{o: o, ctx: ctx, cancel: cancel, busy: map[ident.TicketID]bool{}, last: map[ident.TicketID]time.Time{}}
}

// Close stops the background refreshes and waits for them.
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.cancel()
	s.wg.Wait()
}

// Reviews is ticket's stored reviews.
func (s *Service) Reviews(ctx context.Context, ticket ident.TicketID) ([]state.Review, error) {
	return s.o.Store.ForTicket(ctx, ticket)
}

// Refresh looks ticket's reviews up now and stores what it finds, and
// returns them as stored, the ones it couldn't look up as they were.
func (s *Service) Refresh(ctx context.Context, ticket ident.TicketID) []state.Review {
	s.mu.Lock()
	s.last[ticket] = s.o.Clock.Now()
	s.mu.Unlock()
	s.refresh(ctx, ticket)
	out, err := s.o.Store.ForTicket(ctx, ticket)
	if err != nil {
		s.o.Logger.Warn("reviews: reading a ticket's reviews", "ticket", ticket, "err", err)
	}
	return out
}

// RefreshSoon looks ticket's reviews up in the background, unless they
// were looked up within MinInterval or a lookup is running.
func (s *Service) RefreshSoon(ticket ident.TicketID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.o.Clock.Now()
	if s.closed || s.busy[ticket] || now.Sub(s.last[ticket]) < s.o.MinInterval {
		return
	}
	for t, at := range s.last {
		if now.Sub(at) >= s.o.MinInterval {
			delete(s.last, t)
		}
	}
	s.busy[ticket], s.last[ticket] = true, now
	s.wg.Go(func() {
		defer func() {
			s.mu.Lock()
			delete(s.busy, ticket)
			s.mu.Unlock()
		}()
		s.refresh(s.ctx, ticket)
	})
}

// Check is the review url names, when it is one of ticket's: on one of its
// repos' projects, and for the ticket's current work rather than a stale
// branch. It is stored as that repo's review. ErrMismatch when it isn't the
// ticket's. Nil, with no error, when it can't be told: none of the ticket's
// repos has a forge, or a forge couldn't be asked (which is logged).
func (s *Service) Check(ctx context.Context, ticket ident.TicketID, url string) (*state.Review, error) {
	unlock, err := s.lookups.Lock(ctx, ticket)
	if err != nil {
		return nil, nil // the caller gave up: unchecked, as a forge that didn't answer
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(ctx, s.o.Timeout)
	defer cancel()
	repos, forgeless := s.repos(ctx, ticket)
	// A repo whose forge isn't known can't be checked: a URL that isn't on
	// the others may be its review.
	unchecked := forgeless > 0
	stored := s.stored(ctx, ticket)
	wfPR := s.workflowPR(ctx, ticket)
	var projects []string
	for _, r := range repos {
		projects = append(projects, r.project.String())
		rv, err := r.forge.Review(ctx, r.project, url)
		switch {
		case errors.Is(err, forge.ErrNotThisProject):
			continue
		case errors.Is(err, forge.ErrNotFound):
			return nil, fmt.Errorf("%w: %s names no review in %s", ErrMismatch, url, r.project)
		case err != nil:
			s.o.Logger.Warn("reviews: checking a review URL", "ticket", ticket, "repo", r.name, "url", url, "err", err)
			unchecked = true
			continue
		}
		existing, hasExisting := stored[r.name]
		scope := checkScope{ticket: ticket, repo: r, workflowPR: wfPR, existing: existing, hasExisting: hasExisting}
		if err := s.checkCurrent(ctx, scope, rv); err != nil {
			if errors.Is(err, errUnchecked) {
				return nil, nil
			}
			return nil, err
		}
		return s.put(ctx, ticket, r.name, rv), nil
	}
	if len(projects) == 0 || unchecked {
		return nil, nil
	}
	return nil, fmt.Errorf("%w: %s isn't a review of ticket %s's repos (%s)", ErrMismatch, url, ticket, strings.Join(projects, ", "))
}

// checkScope is what Check knows about the ticket and repo besides rv.
type checkScope struct {
	ticket      ident.TicketID
	repo        repo
	workflowPR  string
	existing    state.Review
	hasExisting bool
}

// checkCurrent refuses a review that is for a stale or wrong branch, or an
// older PR, instead of the ticket's current work.
func (s *Service) checkCurrent(ctx context.Context, scope checkScope, rv *forge.Review) error {
	if scope.hasExisting && matchesStored(scope.existing, rv) {
		return nil
	}
	// A closed checked URL does not supersede the ticket's current open
	// recorded review.
	superseded := scope.hasExisting && scope.existing.State == "open" &&
		rv.State != forge.StateOpen
	if scope.workflowPR != "" && !superseded {
		matched, wfRV, unchecked := s.workflowMatch(ctx, scope, rv)
		if unchecked {
			return errUnchecked
		}
		if matched && workflowMatchAllowed(scope, rv) {
			return nil
		}
		if !matched && wfRV != nil && wfRV.State == forge.StateOpen &&
			(rv.State != forge.StateOpen || !worktreeSupports(scope.repo, rv)) {
			return fmt.Errorf("%w: %s is not ticket %s's workflow PR %s", ErrMismatch, rv.URL, scope.ticket, wfRV.URL)
		}
	}
	return checkUnrecorded(scope, rv)
}

// workflowMatch reports whether rv is the workflow's recorded PR (directly
// or canonically through the forge), and whether that lookup couldn't be
// made.
func (s *Service) workflowMatch(ctx context.Context, scope checkScope, rv *forge.Review) (matched bool, wfRV *forge.Review, unchecked bool) {
	if matchesRef(scope.workflowPR, rv) {
		return true, nil, false
	}
	wfRV, err := scope.repo.forge.Review(ctx, scope.repo.project, scope.workflowPR)
	switch {
	case err == nil && wfRV != nil:
		return samePR(wfRV, rv), wfRV, false
	case errors.Is(err, forge.ErrNotThisProject), errors.Is(err, forge.ErrNotFound):
		return false, nil, false
	default:
		s.o.Logger.Warn("reviews: checking the workflow's review", "ticket", scope.ticket, "repo", scope.repo.name, "url", scope.workflowPR, "err", err)
		return false, nil, true
	}
}

func workflowMatchAllowed(scope checkScope, rv *forge.Review) bool {
	return !(scope.hasExisting && !matchesStored(scope.existing, rv)) ||
		worktreeSupports(scope.repo, rv)
}

func checkUnrecorded(scope checkScope, rv *forge.Review) error {
	if err := checkBranchAndHead(scope.ticket, scope.repo, rv); err != nil {
		return err
	}
	if scope.hasExisting {
		// A different PR from the recorded one is only the ticket's new work
		// when it is open on the branch the worktree has actually switched to.
		if rv.State != forge.StateOpen || !onCurrentBranch(scope.repo, rv) || !headMatches(scope.repo, rv) {
			return fmt.Errorf("%w: %s is not ticket %s's recorded review %s", ErrMismatch, rv.URL, scope.ticket, scope.existing.URL)
		}
		return nil
	}
	if rv.State != forge.StateOpen && !closedHeadMatches(scope.repo, rv) {
		return fmt.Errorf("%w: %s is %s, not the ticket's current work", ErrMismatch, rv.URL, rv.State)
	}
	return nil
}

func checkBranchAndHead(ticket ident.TicketID, r repo, rv *forge.Review) error {
	prefix := worktree.TicketBranches(ticket)
	if !strings.HasPrefix(rv.Branch, prefix) && !onCurrentBranch(r, rv) {
		return fmt.Errorf("%w: %s merges %s, not one of ticket %s's branches (%s...)", ErrMismatch, rv.URL, rv.Branch, ticket, prefix)
	}
	if !branchIsCurrent(r, rv, false) {
		return fmt.Errorf("%w: %s merges %s, but the worktree is on %s", ErrMismatch, rv.URL, rv.Branch, currentBranch(r))
	}
	if !headMatches(r, rv) {
		return fmt.Errorf("%w: %s is at commit %s, not the worktree's %s", ErrMismatch, rv.URL, rv.Head, r.head)
	}
	return nil
}

// BranchReviews is the review of each of branches in the repo named name that
// has one, by branch, looked up now and not stored: what a branch's review is
// said to be here decides whether its commits are deleted (worktree.Reviews),
// so what can't be looked up is an error, never a missing review.
func (s *Service) BranchReviews(ctx context.Context, name string, branches []string) (map[string]*forge.Review, error) {
	ctx, cancel := context.WithTimeout(ctx, s.o.Timeout)
	defer cancel()
	f, p, err := s.forge(ctx, name)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*forge.Review, len(branches))
	for _, b := range branches {
		rv, err := f.FindReview(ctx, p, b)
		if err != nil {
			return nil, err
		}
		if rv != nil {
			out[b] = rv
		}
	}
	return out, nil
}

func (s *Service) refresh(ctx context.Context, ticket ident.TicketID) {
	unlock, err := s.lookups.Lock(ctx, ticket)
	if err != nil {
		return
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(ctx, s.o.Timeout)
	defer cancel()
	repos, _ := s.repos(ctx, ticket)
	stored := s.stored(ctx, ticket)
	wfPR := s.workflowPR(ctx, ticket)
	for _, r := range repos {
		existing, hasExisting := stored[r.name]
		s.refreshRepo(ctx, ticket, r, wfPR, existing, hasExisting)
	}
}

// refreshRepo reconciles one repo's review with the ticket's current work:
// the workflow's recorded PR when there is one, otherwise the recorded
// review and the branch and commit the worktree actually has.
func (s *Service) refreshRepo(ctx context.Context, ticket ident.TicketID, r repo, wfPR string, existing state.Review, hasExisting bool) {
	workflowRV, done := s.openWorkflowReview(ctx, ticket, r, wfPR, existing, hasExisting)
	if done {
		return
	}
	recorded, refreshed := s.recordedReview(ctx, ticket, r, workflowRV, existing, hasExisting)
	branchRV, err := r.forge.FindReview(ctx, r.project, r.branch)
	if err != nil {
		s.o.Logger.Warn("reviews: looking a branch's review up", "ticket", ticket, "repo", r.name, "branch", r.branch, "err", err)
		s.keepReview(ctx, ticket, r.name, workflowRV, recorded, refreshed)
		return
	}
	// None for this branch keeps what an earlier branch had: a branch just
	// cut doesn't undo the ticket's merged review.
	if branchRV == nil {
		s.keepReview(ctx, ticket, r.name, workflowRV, recorded, refreshed)
		return
	}
	if recorded != nil && !samePR(recorded, branchRV) {
		if !branchMayReplace(r, recorded, branchRV) {
			s.keepReview(ctx, ticket, r.name, workflowRV, recorded, refreshed)
			return
		}
	} else if recorded == nil {
		if !branchIsCurrent(r, branchRV, true) || !headMatches(r, branchRV) {
			return
		}
		if branchRV.State != forge.StateOpen && !closedHeadMatches(r, branchRV) {
			return
		}
	}
	s.put(ctx, ticket, r.name, branchRV)
}

// openWorkflowReview resolves the workflow's recorded PR: done true means
// this repo's review is settled (either stored here or kept as it was).
func (s *Service) openWorkflowReview(ctx context.Context, ticket ident.TicketID, r repo, wfPR string, existing state.Review, hasExisting bool) (*forge.Review, bool) {
	if wfPR == "" {
		return nil, false
	}
	rv, err := r.forge.Review(ctx, r.project, wfPR)
	switch {
	case err == nil && rv != nil:
		if rv.State == forge.StateOpen {
			// A different stored review is only superseded when the
			// worktree supports the workflow's PR.
			if hasExisting && !matchesStored(existing, rv) && !worktreeSupports(r, rv) {
				return rv, false
			}
			s.put(ctx, ticket, r.name, rv)
			return nil, true
		}
		return rv, false
	case err == nil:
		return nil, true
	case errors.Is(err, forge.ErrNotThisProject):
		// The workflow PR is on another repo of the ticket.
		return nil, false
	case errors.Is(err, forge.ErrNotFound):
		// The recorded PR is gone; reconcile from the stored review and
		// worktree evidence instead.
		return nil, false
	default:
		s.o.Logger.Warn("reviews: reading the workflow's review", "ticket", ticket, "repo", r.name, "url", wfPR, "err", err)
		return nil, true
	}
}

// recordedReview is the review already recorded for the repo (workflow or
// stored), refreshed from the forge when possible. An open stored review is
// kept over a different closed workflow PR.
func (s *Service) recordedReview(ctx context.Context, ticket ident.TicketID, r repo, workflowRV *forge.Review, existing state.Review, hasExisting bool) (*forge.Review, bool) {
	if !hasExisting || existing.URL == "" {
		return workflowRV, false
	}
	recorded, refreshed := s.refreshStored(ctx, ticket, r, existing)
	if workflowRV != nil && samePR(workflowRV, recorded) {
		return workflowRV, false
	}
	// A different workflow PR never replaces the stored review; branch and
	// worktree evidence decides whether a new PR has taken over.
	return recorded, refreshed
}

// refreshStored reads the stored review's current state from the forge, or
// keeps what is stored when it can't be read.
func (s *Service) refreshStored(ctx context.Context, ticket ident.TicketID, r repo, existing state.Review) (*forge.Review, bool) {
	rv, err := r.forge.Review(ctx, r.project, existing.URL)
	switch {
	case err == nil && rv != nil:
		return rv, true
	case err == nil, errors.Is(err, forge.ErrNotFound), errors.Is(err, forge.ErrNotThisProject):
	default:
		s.o.Logger.Warn("reviews: refreshing the recorded review", "ticket", ticket, "repo", r.name, "url", existing.URL, "err", err)
	}
	return &forge.Review{URL: existing.URL, Number: existing.Number, State: forge.State(existing.State), Branch: existing.Branch}, false
}

func (s *Service) keepReview(ctx context.Context, ticket ident.TicketID, repo string, workflowRV, recorded *forge.Review, refreshed bool) {
	if recorded == nil {
		return
	}
	if !samePR(recorded, workflowRV) {
		if refreshed {
			s.put(ctx, ticket, repo, recorded)
		}
		return
	}
	s.put(ctx, ticket, repo, recorded)
}

// branchMayReplace reports whether a review found by branch may replace the
// ticket's recorded one: only a new open PR on the branch the worktree has
// actually switched to can.
func branchMayReplace(r repo, recorded, found *forge.Review) bool {
	if !branchIsCurrent(r, found, true) || !headMatches(r, found) {
		return false
	}
	return found.State == forge.StateOpen && onCurrentBranch(r, found)
}

// stored is ticket's reviews by repo.
func (s *Service) stored(ctx context.Context, ticket ident.TicketID) map[string]state.Review {
	list, err := s.o.Store.ForTicket(ctx, ticket)
	if err != nil {
		s.o.Logger.Warn("reviews: reading a ticket's reviews", "ticket", ticket, "err", err)
		return map[string]state.Review{}
	}
	out := make(map[string]state.Review, len(list))
	for _, r := range list {
		out[r.Repo] = r
	}
	return out
}

// workflowPR is the ticket's recorded workflow PR, "" when there is none.
func (s *Service) workflowPR(ctx context.Context, ticket ident.TicketID) string {
	if s.o.Workflow == nil || (s.o.WorkflowEnabled != nil && !s.o.WorkflowEnabled()) {
		return ""
	}
	wf, err := s.o.Workflow.Find(ctx, ticket)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			s.o.Logger.Warn("reviews: reading a ticket's workflow", "ticket", ticket, "err", err)
		}
		return ""
	}
	if wf == nil {
		return ""
	}
	return strings.TrimSpace(wf.PR)
}

func samePR(a, b *forge.Review) bool {
	if a == nil || b == nil {
		return false
	}
	return a.URL == b.URL || (a.Number != 0 && b.Number != 0 && a.Number == b.Number)
}

func matchesStored(r state.Review, rv *forge.Review) bool {
	return rv != nil && (r.URL == rv.URL || (r.Number != 0 && rv.Number != 0 && r.Number == rv.Number))
}

// matchesRef reports whether ref names rv as a review URL.
func matchesRef(ref string, rv *forge.Review) bool {
	ref = strings.TrimSpace(ref)
	return rv != nil && ref != "" && ref == rv.URL
}

func branchIsCurrent(r repo, rv *forge.Review, strict bool) bool {
	if rv == nil || rv.Branch == "" {
		return false
	}
	if r.actualBranch != "" {
		if rv.Branch == r.actualBranch {
			return true
		}
		// A worktree on any slop-bot branch is on that branch's work, not
		// the stored or stale one.
		if strings.HasPrefix(r.actualBranch, worktree.BranchPrefix) {
			return false
		}
		return r.branch != "" && rv.Branch == r.branch
	}
	if r.head != "" || strict {
		// Detached at a known commit (or strict Refresh lookup): only the
		// recorded branch is known work.
		return r.branch != "" && rv.Branch == r.branch
	}
	return true
}

func onCurrentBranch(r repo, rv *forge.Review) bool {
	return rv != nil && r.actualBranch != "" && rv.Branch == r.actualBranch
}

func worktreeSupports(r repo, rv *forge.Review) bool {
	return branchIsCurrent(r, rv, true) && onCurrentBranch(r, rv) && headMatches(r, rv)
}

// headComparable reports whether rv is the branch the worktree's HEAD
// belongs to; a worktree on main (or another non-ticket branch) is only
// evidence for its recorded ticket branch, not for its commit.
func headComparable(r repo, rv *forge.Review) bool {
	if r.head == "" || rv == nil || rv.Head == "" {
		return false
	}
	return r.actualBranch == "" || rv.Branch == r.actualBranch
}

func headMatches(r repo, rv *forge.Review) bool {
	return !headComparable(r, rv) || r.head == rv.Head
}

func closedHeadMatches(r repo, rv *forge.Review) bool {
	return headComparable(r, rv) && r.head == rv.Head
}

func currentBranch(r repo) string {
	if r.actualBranch != "" {
		return r.actualBranch
	}
	return r.branch
}

func (s *Service) put(ctx context.Context, ticket ident.TicketID, repo string, rv *forge.Review) *state.Review {
	out := &state.Review{Ticket: ticket, Repo: repo, URL: rv.URL, Number: rv.Number, State: string(rv.State), Branch: rv.Branch}
	if err := s.o.Store.Put(ctx, out); err != nil {
		s.o.Logger.Warn("reviews: storing a review", "ticket", ticket, "repo", repo, "err", err)
	}
	return out
}

// repo is one of a ticket's repos that has a forge, and the branches and
// commit its worktree actually has.
type repo struct {
	name string
	// branch is the branch looked up: the checked out ticket branch, else
	// the branch recorded on the worktree.
	branch string
	// actualBranch is what HEAD points at, "" when detached or unknown.
	actualBranch string
	// head is HEAD's commit id, "" when unknown.
	head    string
	forge   forge.Forge
	project *forge.Project
}

// repos are the ticket's repos with a forge, from its latest agent's
// worktrees, and how many of its repos have none.
func (s *Service) repos(ctx context.Context, ticket ident.TicketID) (out []repo, forgeless int) {
	a, err := s.o.Agents.LatestForTicket(ctx, ticket)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			s.o.Logger.Warn("reviews: reading a ticket's agent", "ticket", ticket, "err", err)
		}
		return nil, 0
	}
	for _, w := range a.Worktrees {
		f, p, err := s.forge(ctx, w.Repo)
		if err != nil {
			s.o.Logger.Debug("reviews: the repo has no forge", "repo", w.Repo, "err", err)
			forgeless++
			continue
		}
		actual := s.actualBranch(ctx, &w)
		branch := s.branch(ctx, ticket, &w, actual)
		out = append(out, repo{
			name: w.Repo, branch: branch, actualBranch: actual,
			head: s.head(ctx, &w), forge: f, project: p,
		})
	}
	return out, forgeless
}

// forge is the forge and project of the repo named name.
func (s *Service) forge(ctx context.Context, name string) (forge.Forge, *forge.Project, error) {
	cfg, ok := s.o.Repos.Repo(name)
	if !ok {
		return nil, nil, fmt.Errorf("reviews: %s isn't in the config's repos", name)
	}
	return s.o.Forges.Resolve(s.remote(ctx, cfg), cfg.ForgeSetting())
}

// remote is the repo's origin URL, "" when it has none.
func (s *Service) remote(ctx context.Context, cfg *config.Repo) string {
	out, err := s.o.Git.Run(ctx, cfg.Path, "remote", "get-url", "origin")
	if err != nil {
		s.o.Logger.Debug("reviews: reading the repo's origin", "repo", cfg.Name, "err", err)
		return ""
	}
	return strings.TrimSpace(out)
}

// actualBranch is the branch w has checked out, "" when it is detached or
// git can't say.
func (s *Service) actualBranch(ctx context.Context, w *state.Worktree) string {
	out, err := s.o.Git.Run(ctx, w.Path, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// branch is the ticket's branch w has checked out, which the agent may
// have cut since the worktree was made; the one it was made on when it has
// none of the ticket's checked out.
func (s *Service) branch(ctx context.Context, ticket ident.TicketID, w *state.Worktree, actual string) string {
	if strings.HasPrefix(actual, worktree.TicketBranches(ticket)) ||
		strings.HasPrefix(actual, worktree.BranchPrefix) {
		return actual
	}
	return w.Branch
}

// head is w's HEAD commit id, "" when git can't say.
func (s *Service) head(ctx context.Context, w *state.Worktree) string {
	out, err := s.o.Git.Run(ctx, w.Path, "rev-parse", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}
