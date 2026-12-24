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
	"slices"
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
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// ErrMismatch is a review URL given for a ticket that isn't one of its
// reviews: on none of its repos' projects, or merging another branch.
var ErrMismatch = errors.New("the review isn't this ticket's")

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
	Unproven(ctx context.Context, ticket ident.TicketID) (map[string]bool, error)
}

// Names is which branches are a ticket's (branchnames.Service).
type Names interface {
	Branches(ctx context.Context, ticket ident.TicketID, repo string) (*worktree.Branches, error)
}

// Agents finds the agent whose worktrees a ticket's branches are in
// (state.Agents).
type Agents interface {
	LatestForTicket(ctx context.Context, ticket ident.TicketID) (*state.Agent, error)
}

// Workflow reads a ticket's workflow row (tickets.TicketingSystem), whose
// PRs are ones this store's ticket recorded.
type Workflow interface {
	GetWorkflow(ctx context.Context, id ident.TicketID) (*tickets.Workflow, error)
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
	Store  Store
	Agents Agents
	Names  Names
	// Workflow is optional.
	Workflow Workflow
	Repos    Repos
	Git      Git
	Forges   Forges
	Logger   *slog.Logger
	Clock    clock.Clock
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
// repos' projects, and shown to be the ticket's (judge). It is stored as
// that repo's review. ErrMismatch when it isn't the ticket's. Nil, with no
// error, when it can't be told: none of the ticket's repos has a forge, a
// forge couldn't be asked (which is logged), or the evidence can't say.
func (s *Service) Check(ctx context.Context, ticket ident.TicketID, url string) (*state.Review, error) {
	unlock, err := s.lookups.Lock(ctx, ticket)
	if err != nil {
		return nil, nil // the caller gave up: unchecked, as a forge that didn't answer
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(ctx, s.o.Timeout)
	defer cancel()
	rv, repo, err := s.lookup(ctx, ticket, url)
	if err != nil || rv == nil {
		return nil, err
	}
	return s.put(ctx, ticket, repo, rv), nil
}

// PRRef is a pull request as a merge command names it: by URL, or by
// number or head branch on a forge host's project.
type PRRef struct {
	URL, Host, Project string
	Number             int
	Branch             string
}

// Prove is Check for ref: the pull request is linked to ticket now if the
// evidence shows it is the ticket's own. ErrMismatch when it isn't; nil,
// with no error, when it can't be told (no forge of the ticket's repos is
// on ref's project, or the forge couldn't be asked).
func (s *Service) Prove(ctx context.Context, ticket ident.TicketID, ref *PRRef) (*state.Review, error) {
	url := ref.URL
	if url == "" {
		var err error
		if url, err = s.refURL(ctx, ticket, ref); err != nil || url == "" {
			return nil, err
		}
	}
	return s.Check(ctx, ticket, url)
}

// refURL is the URL of the pull request ref names by number or branch, on
// whichever of ticket's repos is ref's project; "" when none is, or the
// branch has no pull request.
func (s *Service) refURL(ctx context.Context, ticket ident.TicketID, ref *PRRef) (string, error) {
	repos, _ := s.repos(ctx, ticket)
	for _, r := range repos {
		if !strings.EqualFold(r.project.Host, ref.Host) || !strings.EqualFold(r.project.Path, ref.Project) {
			continue
		}
		if ref.Number > 0 {
			return r.forge.ReviewURL(r.project, ref.Number), nil
		}
		rv, err := r.forge.FindReview(ctx, r.project, ref.Branch)
		if err != nil {
			s.o.Logger.Warn("reviews: finding a branch's review", "ticket", ticket, "branch", ref.Branch, "err", err)
			return "", nil
		}
		if rv == nil {
			return "", fmt.Errorf("%w: branch %s has no pull request in %s", ErrMismatch, ref.Branch, r.project)
		}
		return rv.URL, nil
	}
	return "", nil
}

// PullRequest is url's review with its body and closing issues, when it is
// one of ticket's: on one of its repos' projects, merging one of its
// branches. ErrMismatch when it isn't the ticket's. Nil, with no error, when
// it can't be told: none of the ticket's repos has a forge, or a forge
// couldn't be asked (which is logged).
func (s *Service) PullRequest(ctx context.Context, ticket ident.TicketID, url string) (*forge.Review, error) {
	unlock, err := s.lookups.Lock(ctx, ticket)
	if err != nil {
		return nil, nil
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(ctx, s.o.Timeout)
	defer cancel()
	rv, _, err := s.lookup(ctx, ticket, url)
	return rv, err
}

// CheckResults are a review's finished check runs and the checks that must
// pass for it.
type CheckResults struct {
	Runs     []forge.CheckRun
	Required []string
	// RequiredSet is true when a required list was actually set: the forge's
	// own setting, or the repo's configured list. False means no list
	// anywhere, which is different from a set-but-empty list: with no list
	// there is nothing to leave checks out by.
	RequiredSet bool
	// RequiredUnknown is true when the forge could not say which checks are
	// required; Runs are still returned and Required is nil.
	RequiredUnknown bool
	// RequiredErr is why the required list is unknown.
	RequiredErr error
}

// ReviewURL reads url's review from repo's forge now, without storing it or
// checking that it is one of any ticket's. Callers must already have shown
// the review is theirs.
func (s *Service) ReviewURL(ctx context.Context, repo, url string) (*forge.Review, error) {
	ctx, cancel := context.WithTimeout(ctx, s.o.Timeout)
	defer cancel()
	_, f, p, err := s.forge(ctx, repo)
	if err != nil {
		return nil, err
	}
	return f.Review(ctx, p, url)
}

// Checks reads the finished check runs on r's head commit in repo, and the
// check names required for it: the forge's own required-checks setting when
// it has one, otherwise repo's configured list, otherwise none. In-progress
// runs are ignored until they complete. If which checks are required can't be
// read, the runs are returned with RequiredUnknown set.
func (s *Service) Checks(ctx context.Context, repo string, r *forge.Review) (*CheckResults, error) {
	ctx, cancel := context.WithTimeout(ctx, s.o.Timeout)
	defer cancel()
	cfg, f, p, err := s.forge(ctx, repo)
	if err != nil {
		return nil, err
	}
	runs, err := f.Checks(ctx, p, r)
	if err != nil {
		return nil, err
	}
	out := &CheckResults{}
	for _, run := range runs {
		if run.Completed {
			out.Runs = append(out.Runs, run)
		}
	}
	required, set, err := s.requiredChecks(ctx, cfg, f, p, r.Base)
	if err != nil {
		out.RequiredUnknown = true
		out.RequiredErr = err
		return out, nil
	}
	out.Required, out.RequiredSet = required, set
	return out, nil
}

// RequiredChecks is the check names a review into branch in repo must pass:
// the forge's own required-checks setting when it has one, otherwise repo's
// configured list, otherwise none.
func (s *Service) RequiredChecks(ctx context.Context, repo, branch string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, s.o.Timeout)
	defer cancel()
	cfg, f, p, err := s.forge(ctx, repo)
	if err != nil {
		return nil, err
	}
	checks, _, err := s.requiredChecks(ctx, cfg, f, p, branch)
	return checks, err
}

// requiredChecks reads the required list for branch, and whether one was
// set at all: the forge's own setting, or the repo's configured list. A
// set-but-empty list is set; no list anywhere is not.
func (s *Service) requiredChecks(ctx context.Context, cfg *config.Repo, f forge.Forge, p *forge.Project, branch string) ([]string, bool, error) {
	if strings.TrimSpace(branch) != "" {
		checks, configured, err := f.RequiredChecks(ctx, p, branch)
		if err != nil {
			return nil, false, err
		}
		if configured {
			return checks, true, nil
		}
	}
	if cfg.RequiredChecks != nil {
		return slices.Clone(cfg.RequiredChecks), true, nil
	}
	return nil, false, nil
}

func (s *Service) lookup(ctx context.Context, ticket ident.TicketID, url string) (*forge.Review, string, error) {
	var projects []string
	repos, forgeless := s.repos(ctx, ticket)
	// A repo whose forge isn't known can't be checked: a URL that isn't on
	// the others may be its review.
	unchecked := forgeless > 0
	for _, r := range repos {
		projects = append(projects, r.project.String())
		rv, err := r.forge.Review(ctx, r.project, url)
		switch {
		case errors.Is(err, forge.ErrNotThisProject):
			continue
		case errors.Is(err, forge.ErrNotFound):
			return nil, "", fmt.Errorf("%w: %s names no review in %s", ErrMismatch, url, r.project)
		case err != nil:
			s.o.Logger.Warn("reviews: checking a review URL", "ticket", ticket, "repo", r.name, "url", url, "err", err)
			unchecked = true
			continue
		}
		switch j := s.judge(ctx, ticket, &r, rv, s.linked(ctx, ticket), true); j.verdict {
		case notOurs:
			return nil, "", fmt.Errorf("%w: %s: %s", ErrMismatch, url, j.why)
		case untold:
			s.o.Logger.Info("reviews: can't tell whether a review is the ticket's", "ticket", ticket, "url", url, "why", j.why)
			return nil, "", nil
		}
		rv.Project = r.project.Path
		return rv, r.name, nil
	}
	if len(projects) == 0 || unchecked {
		return nil, "", nil
	}
	return nil, "", fmt.Errorf("%w: %s isn't a review of ticket %s's repos (%s)", ErrMismatch, url, ticket, strings.Join(projects, ", "))
}

// HasForge reports whether the repo resolves to a forge, using the same
// resolver as BranchReviews; a config resolution error means no forge.
func (s *Service) HasForge(ctx context.Context, name string) bool {
	_, _, _, err := s.forge(ctx, name)
	return err == nil
}

// BranchReviews is the review of each of branches in the repo named name that
// has one, by branch, looked up now and not stored: what a branch's review is
// said to be here decides whether its commits are deleted (worktree.Reviews),
// so what can't be looked up is an error, never a missing review.
func (s *Service) BranchReviews(ctx context.Context, name string, branches []string) (map[string]*forge.Review, error) {
	ctx, cancel := context.WithTimeout(ctx, s.o.Timeout)
	defer cancel()
	_, f, p, err := s.forge(ctx, name)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*forge.Review, len(branches))
	for _, b := range branches {
		if b == "" {
			continue
		}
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
	if len(repos) == 0 {
		return
	}
	linked := s.linked(ctx, ticket)
	for _, r := range repos {
		if r.branch == "" {
			// A forge asked for no branch's review lists every one.
			continue
		}
		rv, err := r.forge.FindReview(ctx, r.project, r.branch)
		if err != nil {
			s.o.Logger.Warn("reviews: looking a branch's review up", "ticket", ticket, "repo", r.name, "branch", r.branch, "err", err)
			continue
		}
		// None for this branch keeps what an earlier branch had: a branch
		// just cut doesn't undo the ticket's merged review.
		if rv == nil {
			continue
		}
		if j := s.judge(ctx, ticket, &r, rv, linked, true); j.verdict != ours {
			s.o.Logger.Info("reviews: a branch's review isn't shown to be the ticket's, so it isn't linked",
				"ticket", ticket, "repo", r.name, "url", rv.URL, "why", j.why)
			continue
		}
		s.put(ctx, ticket, r.name, rv)
	}
}

// linked is ticket's stored reviews; none when they can't be read, which
// only means none is taken as proven before.
func (s *Service) linked(ctx context.Context, ticket ident.TicketID) []state.Review {
	out, err := s.o.Store.ForTicket(ctx, ticket)
	if err != nil {
		s.o.Logger.Warn("reviews: reading a ticket's reviews", "ticket", ticket, "err", err)
	}
	return out
}

func (s *Service) put(ctx context.Context, ticket ident.TicketID, repo string, rv *forge.Review) *state.Review {
	out := &state.Review{Ticket: ticket, Repo: repo, URL: rv.URL, Number: rv.Number, State: string(rv.State), Branch: rv.Branch, Head: rv.Head, Verified: true}
	if err := s.o.Store.Put(ctx, out); err != nil {
		s.o.Logger.Warn("reviews: storing a review", "ticket", ticket, "repo", repo, "err", err)
	}
	return out
}

// repo is one of a ticket's repos that has a forge, and the branch its
// worktree is on.
type repo struct {
	name string
	// path is the repo's main checkout, whose branches its worktrees share.
	path    string
	branch  string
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
		cfg, f, p, err := s.forge(ctx, w.Repo)
		if err != nil {
			s.o.Logger.Debug("reviews: the repo has no forge", "repo", w.Repo, "err", err)
			forgeless++
			continue
		}
		out = append(out, repo{name: w.Repo, path: cfg.Path, branch: s.branch(ctx, ticket, &w), forge: f, project: p})
	}
	return out, forgeless
}

// forge is the config, forge and project of the repo named name.
func (s *Service) forge(ctx context.Context, name string) (*config.Repo, forge.Forge, *forge.Project, error) {
	cfg, ok := s.o.Repos.Repo(name)
	if !ok {
		return nil, nil, nil, fmt.Errorf("reviews: %s isn't in the config's repos", name)
	}
	f, p, err := s.o.Forges.Resolve(s.remote(ctx, cfg), cfg.ForgeSetting())
	return cfg, f, p, err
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

// branch is the ticket's branch w has checked out, which the agent may
// have cut since the worktree was made; the one recorded for it when it has
// none of the ticket's checked out.
func (s *Service) branch(ctx context.Context, ticket ident.TicketID, w *state.Worktree) string {
	out, err := s.o.Git.Run(ctx, w.Path, "symbolic-ref", "--quiet", "--short", "HEAD")
	if b := strings.TrimSpace(out); err == nil && b != "" {
		if names, err := s.o.Names.Branches(ctx, ticket, w.Repo); err == nil && names.Has(b) && !names.Others(b) {
			return b
		}
	}
	return w.Branch
}
