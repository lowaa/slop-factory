package reviews_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/reviews"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
)

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// fakeForge answers from what the test gives it, and records the branches
// and URLs it was asked about.
type fakeForge struct {
	mu       sync.Mutex
	byBranch map[string]*forge.Review
	byURL    map[string]*forge.Review
	viewErrs map[string]error
	viewNil  map[string]bool
	findErr  error
	viewErr  error
	found    []string
	viewed   []string
	// gate, when set, holds each FindReview until it is closed; entered
	// is sent to as one starts.
	gate    chan struct{}
	entered chan string
	// gateFirst holds only the first FindReview at the gate.
	gateFirst bool
	// seq, when set, is what each FindReview returns, in turn.
	seq []*forge.Review
}

func (f *fakeForge) Name() string                                { return "fake" }
func (f *fakeForge) Detect(*forge.Remote) (*forge.Project, bool) { return nil, false }
func (f *fakeForge) calls() (found, viewed []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.found, f.viewed
}
func (f *fakeForge) record(to *[]string, s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	*to = append(*to, s)
}
func (f *fakeForge) project(p *forge.Project, path string) bool { return p.Path == path }

func (f *fakeForge) FindReview(ctx context.Context, _ *forge.Project, branch string) (*forge.Review, error) {
	f.record(&f.found, branch)
	f.mu.Lock()
	n := len(f.found)
	f.mu.Unlock()
	if f.entered != nil {
		f.entered <- branch
	}
	if f.gate != nil && (!f.gateFirst || n == 1) {
		select {
		case <-f.gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if f.findErr != nil {
		return nil, f.findErr
	}
	if f.seq != nil {
		return f.seq[n-1], nil
	}
	return f.byBranch[branch], nil
}

func (f *fakeForge) Review(_ context.Context, p *forge.Project, url string) (*forge.Review, error) {
	r, ok := f.byURL[url]
	if !ok || !f.project(p, projectOf[url]) {
		return nil, forge.ErrNotThisProject
	}
	f.record(&f.viewed, url)
	if f.viewNil[url] {
		return nil, nil
	}
	if err := f.viewErrs[url]; err != nil {
		return nil, err
	}
	if f.viewErr != nil {
		return nil, f.viewErr
	}
	if r == nil {
		return nil, forge.ErrNotFound
	}
	return r, nil
}

// projectOf is the project each test URL belongs to.
var projectOf = map[string]string{
	appPR: "o/app", appGone: "o/app", appOther: "o/app", appFork: "o/app", appOld: "o/app", app297: "o/app", app297Files: "o/app", app300: "o/app", libPR: "o/lib",
}

const (
	appPR       = "https://forge.example/o/app/pull/34"
	appGone     = "https://forge.example/o/app/pull/99"
	appOther    = "https://forge.example/o/app/pull/40"
	appFork     = "https://forge.example/o/app/pull/41"
	appOld      = "https://forge.example/o/app/pull/97"
	app297      = "https://forge.example/o/app/pull/297"
	app297Files = app297 + "/files"
	app300      = "https://forge.example/o/app/pull/300"
	libPR       = "https://forge.example/o/lib/pull/2"
)

// fakeForges resolves a remote to the fake forge and the project after
// the host, and refuses a repo without one.
type fakeForges struct{ f *fakeForge }

func (ff fakeForges) Resolve(remote string, s *forge.Setting) (forge.Forge, *forge.Project, error) {
	if remote == "" || s.Forge == forge.None {
		return nil, nil, errors.New("no forge")
	}
	r, err := forge.ParseRemote(remote)
	if err != nil {
		return nil, nil, err
	}
	return ff.f, &forge.Project{Host: r.Host, Path: r.Path}, nil
}

// fakeGit answers the two git calls the service makes from the test's
// maps, by directory.
type fakeGit struct {
	remotes map[string]string
	heads   map[string]string
	commits map[string]string
}

func (g *fakeGit) Run(_ context.Context, dir string, args ...string) (string, error) {
	switch args[0] {
	case "remote":
		if r, ok := g.remotes[dir]; ok {
			return r + "\n", nil
		}
	case "symbolic-ref":
		if h, ok := g.heads[dir]; ok {
			return h + "\n", nil
		}
	case "rev-parse":
		if c, ok := g.commits[dir]; ok {
			return c + "\n", nil
		}
	}
	return "", errors.New("git: exit status 1")
}

type fakeAgents struct{ a *state.Agent }

func (f fakeAgents) LatestForTicket(context.Context, ident.TicketID) (*state.Agent, error) {
	if f.a == nil {
		return nil, state.ErrNotFound
	}
	return f.a, nil
}

type fakeRepos map[string]*config.Repo

func (r fakeRepos) Repo(name string) (*config.Repo, bool) { c, ok := r[name]; return c, ok }

type fixture struct {
	svc              *reviews.Service
	forge            *fakeForge
	git              *fakeGit
	store            *state.Reviews
	workflows        *state.WorkflowTickets
	workflow         *fixtureWorkflow
	workflowDisabled *bool
	clock            *clock.Fake
}

type fixtureWorkflow struct {
	store *state.WorkflowTickets
	err   error
}

func (w *fixtureWorkflow) Find(ctx context.Context, ticket ident.TicketID) (*state.Workflow, error) {
	if w.err != nil {
		return nil, w.err
	}
	return w.store.Find(ctx, ticket)
}

// newFixture is ticket 7, whose agent has worktrees of app and lib (each
// with an origin on forge.example) and of scratch (with none).
func newFixture(t *testing.T, ff *fakeForge) *fixture {
	t.Helper()
	return newFixtureOf(t, ff, "app", "lib", "scratch")
}

// newFixtureOf is newFixture with only the named repos' worktrees.
func newFixtureOf(t *testing.T, ff *fakeForge, repos ...string) *fixture {
	t.Helper()
	return newFixtureFor(t, ff, "7", repos...)
}

// newFixtureFor is newFixtureOf for another ticket, whose stored branch is
// slop-bot/<ticket>/work.
func newFixtureFor(t *testing.T, ff *fakeForge, ticket ident.TicketID, repos ...string) *fixture {
	t.Helper()
	clk := clock.NewFake(t0)
	st := state.New(sqlitextest.Open(t, state.Migrations()), clk)
	t.Cleanup(func() { _ = st.Close() })
	git := &fakeGit{
		remotes: map[string]string{"/src/app": "git@forge.example:o/app.git", "/src/lib": "https://forge.example/o/lib"},
		heads:   map[string]string{},
		commits: map[string]string{},
	}
	agent := &state.Agent{ID: ident.AgentID("t" + string(ticket) + "-a"), Ticket: ticket}
	for _, r := range repos {
		agent.Worktrees = append(agent.Worktrees, state.Worktree{Repo: r, Path: "/wt/" + r, Branch: "slop-bot/t" + string(ticket) + "/work"})
	}
	workflowDisabled := false
	wf := &fixtureWorkflow{store: st.Workflow}
	svc := reviews.New(&reviews.Options{
		Store: st.Reviews, Agents: fakeAgents{agent}, Workflow: wf,
		WorkflowEnabled: func() bool { return !workflowDisabled }, Git: git, Forges: fakeForges{ff},
		Repos: fakeRepos{
			"app": {Name: "app", Path: "/src/app"}, "lib": {Name: "lib", Path: "/src/lib"},
			"scratch": {Name: "scratch", Path: "/src/scratch"},
		},
		Logger: slog.New(slog.DiscardHandler), Clock: clk,
	})
	t.Cleanup(svc.Close)
	return &fixture{svc: svc, forge: ff, git: git, store: st.Reviews, workflows: st.Workflow, workflow: wf, workflowDisabled: &workflowDisabled, clock: clk}
}

func open(n int, url, branch string) *forge.Review {
	return &forge.Review{URL: url, Number: n, State: forge.StateOpen, Branch: branch}
}

func urls(rs []state.Review) map[string]string {
	out := map[string]string{}
	for _, r := range rs {
		out[r.Repo] = r.URL
	}
	return out
}

func TestRefreshStoresEachRepoReviewOfTheTicketBranch(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &fakeForge{byBranch: map[string]*forge.Review{"slop-bot/t7/work": open(34, appPR, "slop-bot/t7/work")}})
	got := f.svc.Refresh(t.Context(), "7")
	require.Len(t, got, 2, "app and lib both answer for the branch; scratch has no forge")
	assert.Equal(t, state.Review{
		Ticket: "7", Repo: "app", URL: appPR, Number: 34, State: "open", Branch: "slop-bot/t7/work", CheckedAt: t0,
	}, got[0])
	found, _ := f.forge.calls()
	assert.Equal(t, []string{"slop-bot/t7/work", "slop-bot/t7/work"}, found, "scratch's forge isn't asked")

	stored, err := f.svc.Reviews(t.Context(), "7")
	require.NoError(t, err)
	assert.Equal(t, got, stored)
}

// The agent cuts more of the ticket's branches in its worktree: the one it
// has checked out is looked up, not the one the worktree was made on. A
// branch that isn't the ticket's (main, checked out to look at) isn't.
func TestRefreshLooksTheCheckedOutTicketBranchUp(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byBranch: map[string]*forge.Review{}}
	f := newFixture(t, ff)
	f.git.heads["/wt/app"] = "slop-bot/t7/second"
	f.git.heads["/wt/lib"] = "main"
	f.svc.Refresh(t.Context(), "7")
	found, _ := ff.calls()
	assert.Equal(t, []string{"slop-bot/t7/second", "slop-bot/t7/work"}, found)
}

// A branch with no review leaves what an earlier one had: a branch just
// cut doesn't undo the ticket's merged review. One found replaces it.
func TestRefreshKeepsTheStoredReviewWhenTheBranchHasNone(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byBranch: map[string]*forge.Review{"slop-bot/t7/work": open(34, appPR, "slop-bot/t7/work")}}
	f := newFixture(t, ff)
	f.svc.Refresh(t.Context(), "7")

	f.git.heads["/wt/app"] = "slop-bot/t7/next"
	f.git.heads["/wt/lib"] = "slop-bot/t7/next"
	got := f.svc.Refresh(t.Context(), "7")
	assert.Equal(t, map[string]string{"app": appPR, "lib": appPR}, urls(got))

	ff.mu.Lock()
	ff.byBranch["slop-bot/t7/next"] = open(40, appOther, "slop-bot/t7/next")
	ff.mu.Unlock()
	got = f.svc.Refresh(t.Context(), "7")
	assert.Equal(t, map[string]string{"app": appOther, "lib": appOther}, urls(got))
}

// A forge that fails is logged, and changes nothing stored.
func TestRefreshWithAFailingForgeKeepsWhatWasStored(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byBranch: map[string]*forge.Review{"slop-bot/t7/work": open(34, appPR, "slop-bot/t7/work")}}
	f := newFixture(t, ff)
	f.svc.Refresh(t.Context(), "7")
	ff.mu.Lock()
	ff.findErr = errors.New("gh: not signed in")
	ff.mu.Unlock()
	assert.Len(t, f.svc.Refresh(t.Context(), "7"), 2)
}

func TestATicketWithoutAForgeHasNoReviews(t *testing.T) {
	t.Parallel()
	for name, setup := range map[string]func(f *fixture){
		"no remotes":  func(f *fixture) { f.git.remotes = map[string]string{} },
		"local paths": func(f *fixture) { f.git.remotes = map[string]string{"/src/app": "/srv/app.git", "/src/lib": "../lib"} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ff := &fakeForge{}
			f := newFixture(t, ff)
			setup(f)
			assert.Empty(t, f.svc.Refresh(t.Context(), "7"))
			r, err := f.svc.Check(t.Context(), "7", appPR)
			require.NoError(t, err, "with no forge to tell, the URL is taken as given")
			assert.Nil(t, r)
			found, viewed := ff.calls()
			assert.Empty(t, found)
			assert.Empty(t, viewed)
		})
	}
}

func TestATicketWithNoAgentHasNoReviews(t *testing.T) {
	t.Parallel()
	clk := clock.NewFake(t0)
	st := state.New(sqlitextest.Open(t, state.Migrations()), clk)
	t.Cleanup(func() { _ = st.Close() })
	svc := reviews.New(&reviews.Options{
		Store: st.Reviews, Agents: fakeAgents{}, Git: &fakeGit{}, Forges: fakeForges{&fakeForge{}}, Repos: fakeRepos{},
		Logger: slog.New(slog.DiscardHandler), Clock: clk,
	})
	t.Cleanup(svc.Close)
	assert.Empty(t, svc.Refresh(t.Context(), "7"))
	r, err := svc.Check(t.Context(), "7", appPR)
	require.NoError(t, err, "with no repo to check against, the URL is taken as given")
	assert.Nil(t, r)
}

func TestCheck(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		url      string
		viewErr  error
		want     string // the stored review's repo, "" for none
		mismatch string // the refusal's text, "" for none
	}{
		{name: "the ticket's review", url: appPR, want: "app"},
		{name: "in another of its repos", url: libPR, want: "lib"},
		{name: "another project", url: "https://forge.example/x/y/pull/1", mismatch: "isn't a review of ticket 7's repos (forge.example/o/app, forge.example/o/lib)"},
		{name: "another branch", url: appOther, mismatch: "merges slop-bot/t8/work, not one of ticket 7's branches (slop-bot/t7/...)"},
		{name: "a fork's branch of the same name", url: appFork, mismatch: "merges someone:slop-bot/t7/work"},
		{name: "no such review", url: appGone, mismatch: "names no review in forge.example/o/app"},
		{name: "the forge failing", url: appPR, viewErr: errors.New("gh: rate limited")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ff := &fakeForge{viewErr: tc.viewErr, byURL: map[string]*forge.Review{
				appPR:    open(34, appPR, "slop-bot/t7/work"),
				libPR:    open(2, libPR, "slop-bot/t7/lib-fix"),
				appOther: open(40, appOther, "slop-bot/t8/work"),
				appFork:  open(41, appFork, "someone:slop-bot/t7/work"),
				appGone:  nil,
			}}
			f := newFixtureOf(t, ff, "app", "lib")
			r, err := f.svc.Check(t.Context(), "7", tc.url)
			if tc.mismatch != "" {
				require.ErrorIs(t, err, reviews.ErrMismatch)
				assert.ErrorContains(t, err, tc.mismatch)
				assert.Nil(t, r)
			} else {
				require.NoError(t, err)
			}
			stored, serr := f.svc.Reviews(t.Context(), "7")
			require.NoError(t, serr)
			if tc.want == "" {
				assert.Empty(t, stored, "nothing is stored for a URL that isn't checked as the ticket's")
				return
			}
			require.NotNil(t, r)
			assert.Equal(t, tc.url, r.URL)
			assert.Equal(t, map[string]string{tc.want: tc.url}, urls(stored))
		})
	}
}

// failingStore refuses every write and read, as a state.db that has gone
// away would.
type failingStore struct{}

func (failingStore) Put(context.Context, *state.Review) error { return errors.New("disk I/O error") }
func (failingStore) ForTicket(context.Context, ident.TicketID) ([]state.Review, error) {
	return nil, errors.New("disk I/O error")
}

// A store that fails is logged: the check still answers with the review it
// checked, and a refresh with none.
func TestAFailingStoreFailsNothing(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{
		byBranch: map[string]*forge.Review{"slop-bot/t7/work": open(34, appPR, "slop-bot/t7/work")},
		byURL:    map[string]*forge.Review{appPR: open(34, appPR, "slop-bot/t7/work")},
	}
	f := newFixtureOf(t, ff, "app")
	svc := reviews.New(&reviews.Options{
		Store: failingStore{}, Agents: fakeAgents{&state.Agent{ID: "t7-a", Ticket: "7", Worktrees: []state.Worktree{{Repo: "app", Path: "/wt/app", Branch: "slop-bot/t7/work"}}}},
		Git: f.git, Forges: fakeForges{ff}, Repos: fakeRepos{"app": {Name: "app", Path: "/src/app"}},
		Logger: slog.New(slog.DiscardHandler), Clock: f.clock,
	})
	t.Cleanup(svc.Close)
	assert.Empty(t, svc.Refresh(t.Context(), "7"))
	r, err := svc.Check(t.Context(), "7", appPR)
	require.NoError(t, err)
	require.NotNil(t, r)
	assert.Equal(t, appPR, r.URL)
}

// One of the ticket's repos has no forge to check against: a URL on none
// of the others may be its review, and is taken as given. One on another
// is still checked.
func TestCheckWithARepoWithoutAForge(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byURL: map[string]*forge.Review{appOther: open(40, appOther, "slop-bot/t8/work")}}
	f := newFixture(t, ff)
	r, err := f.svc.Check(t.Context(), "7", "https://git.internal/o/scratch/merge_requests/3")
	require.NoError(t, err)
	assert.Nil(t, r)
	_, err = f.svc.Check(t.Context(), "7", appOther)
	require.ErrorIs(t, err, reviews.ErrMismatch)
}

// Background refreshes are coalesced while one runs, and rate limited
// after: an agent sets its note often.
func TestRefreshSoonRunsOneLookupAtATimeAndAtMostSoOften(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{
		byBranch: map[string]*forge.Review{"slop-bot/t7/work": open(34, appPR, "slop-bot/t7/work")},
		gate:     make(chan struct{}), entered: make(chan string, 8),
	}
	f := newFixture(t, ff)
	f.svc.RefreshSoon("7")
	<-ff.entered // the first repo's lookup is running, held at the gate
	f.svc.RefreshSoon("7")
	f.clock.Advance(reviews.DefaultMinInterval)
	f.svc.RefreshSoon("7") // past the interval, but one is still running
	close(ff.gate)
	<-ff.entered // the second repo's
	f.svc.Close()
	found, _ := ff.calls()
	assert.Len(t, found, 2, "one lookup of the two repos")
}

func TestRefreshSoonWaitsOutTheIntervalSinceTheLastLookup(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byBranch: map[string]*forge.Review{}}
	f := newFixture(t, ff)
	f.svc.Refresh(t.Context(), "7")
	f.svc.RefreshSoon("7")
	f.clock.Advance(reviews.DefaultMinInterval - time.Second)
	f.svc.RefreshSoon("7")
	f.svc.Close() // waits for any it started
	found, _ := ff.calls()
	assert.Len(t, found, 2, "only Refresh's own lookup")
}

func TestRefreshSoonLooksUpAgainOnceTheIntervalHasPassed(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byBranch: map[string]*forge.Review{}, entered: make(chan string, 8)}
	f := newFixture(t, ff)
	f.svc.Refresh(t.Context(), "7")
	<-ff.entered
	<-ff.entered
	f.clock.Advance(reviews.DefaultMinInterval)
	f.svc.RefreshSoon("7")
	<-ff.entered // the background lookup's two repos
	<-ff.entered
	f.svc.Close()
	found, _ := ff.calls()
	assert.Len(t, found, 4)
}

// A background lookup that started first, on a slow forge, stores what it
// found before a later lookup does, so the later, newer find is what is
// kept.
func TestALaterLookupIsNotOverwrittenByAnEarlierOne(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{
		gate: make(chan struct{}), gateFirst: true, entered: make(chan string, 8),
		seq: []*forge.Review{open(34, appPR, "slop-bot/t7/work"), {URL: appPR, Number: 34, State: forge.StateMerged, Branch: "slop-bot/t7/work"}},
	}
	f := newFixtureOf(t, ff, "app")
	f.svc.RefreshSoon("7")
	<-ff.entered // held at the gate with the older answer
	done := make(chan []state.Review)
	go func() { done <- f.svc.Refresh(context.Background(), "7") }()
	for f.svc.LookupWaiters("7") < 2 {
		runtime.Gosched() // until Refresh is queued behind the background lookup
	}
	close(ff.gate)
	got := <-done
	require.Len(t, got, 1)
	assert.Equal(t, "merged", got[0].State)
	f.svc.Close()
	stored, err := f.svc.Reviews(t.Context(), "7")
	require.NoError(t, err)
	assert.Equal(t, "merged", stored[0].State)
}

// A caller that gives up while another lookup of the ticket runs gets what
// it would from a forge that didn't answer: the stored reviews, and its URL
// unchecked.
func TestACallerThatGivesUpWaitingForTheLookup(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{gate: make(chan struct{}), entered: make(chan string, 8), byURL: map[string]*forge.Review{appPR: open(34, appPR, "slop-bot/t7/work")}}
	f := newFixtureOf(t, ff, "app")
	f.svc.RefreshSoon("7")
	<-ff.entered
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	assert.Empty(t, f.svc.Refresh(gone, "7"))
	r, err := f.svc.Check(gone, "7", appPR)
	require.NoError(t, err)
	assert.Nil(t, r)
	_, viewed := ff.calls()
	assert.Empty(t, viewed, "the check never reached the forge")
	close(ff.gate)
}

// Close cancels a lookup in flight rather than wait on a hung forge, and
// starts none after.
func TestCloseCancelsALookupAndStartsNoMore(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{gate: make(chan struct{}), entered: make(chan string, 8)}
	f := newFixture(t, ff)
	f.svc.RefreshSoon("7")
	<-ff.entered
	f.svc.Close()
	before, _ := ff.calls()
	f.clock.Advance(time.Hour)
	f.svc.RefreshSoon("7")
	f.svc.Close() // waits for one it wrongly started
	after, _ := ff.calls()
	assert.Equal(t, before, after, "nothing started after Close")
}

func TestBranchReviewsAsksAboutEachBranchAndStoresNothing(t *testing.T) {
	t.Parallel()
	work := open(34, appPR, "slop-bot/t7/work")
	f := newFixture(t, &fakeForge{byBranch: map[string]*forge.Review{"slop-bot/t7/work": work}})
	got, err := f.svc.BranchReviews(t.Context(), "app", []string{"slop-bot/t7/work", "slop-bot/t7/backup"})
	require.NoError(t, err)
	assert.Equal(t, map[string]*forge.Review{"slop-bot/t7/work": work}, got, "a branch with no review isn't in it")
	found, _ := f.forge.calls()
	assert.Equal(t, []string{"slop-bot/t7/work", "slop-bot/t7/backup"}, found)
	stored, err := f.svc.Reviews(t.Context(), "7")
	require.NoError(t, err)
	assert.Empty(t, stored)
}

// "Has no review" lets a branch be deleted, so anything short of the forge
// saying so is an error.
func TestBranchReviewsErrsWhenAForgeCantBeAsked(t *testing.T) {
	t.Parallel()
	down := errors.New("gh: not signed in")
	tests := []struct {
		name, repo, want string
		forge            *fakeForge
	}{
		{"the forge fails", "app", "not signed in", &fakeForge{findErr: down}},
		{"no forge", "scratch", "no forge", &fakeForge{}},
		{"no such repo", "gone", "gone isn't in the config's repos", &fakeForge{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := newFixture(t, tc.forge).svc.BranchReviews(t.Context(), tc.repo, []string{"slop-bot/t7/work"})
			require.ErrorContains(t, err, tc.want)
			assert.Nil(t, got)
		})
	}
}

type failingAgents struct{}

func (failingAgents) LatestForTicket(context.Context, ident.TicketID) (*state.Agent, error) {
	return nil, errors.New("database is locked")
}

// Not knowing which repos a ticket is in is logged, and nobody is told that
// it has a review.
func TestATicketWhoseAgentCantBeReadHasNoReviews(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byBranch: map[string]*forge.Review{"slop-bot/t7/work": open(34, appPR, "slop-bot/t7/work")}}
	f := newFixtureOf(t, ff, "app")
	var logs bytes.Buffer
	svc := reviews.New(&reviews.Options{
		Store: failingStore{}, Agents: failingAgents{}, Git: f.git, Forges: fakeForges{ff},
		Repos:  fakeRepos{"app": {Name: "app", Path: "/src/app"}},
		Logger: slog.New(slog.NewTextHandler(&logs, nil)), Clock: f.clock,
	})
	t.Cleanup(svc.Close)
	assert.Empty(t, svc.Refresh(t.Context(), "7"))
	assert.Contains(t, logs.String(), "database is locked")
	found, _ := ff.calls()
	assert.Empty(t, found)
}

// Ticket 3's worktree was recreated on the stale slop-bot/t3/work branch,
// which still has old merged PR #97; its current open PR #297 is on
// slop-bot/t2/part3b. Refresh keeps #297 and Check rejects #97.
func TestRefreshKeepsTheCurrentReviewRatherThanAStaleBranchsMergedPR(t *testing.T) {
	t.Parallel()
	oldPR := &forge.Review{URL: appOld, Number: 97, State: forge.StateMerged, Branch: "slop-bot/t3/work", Head: "old"}
	ff := &fakeForge{
		byBranch: map[string]*forge.Review{"slop-bot/t3/work": oldPR},
		byURL: map[string]*forge.Review{
			app297: open(297, app297, "slop-bot/t2/part3b"),
			appOld: oldPR,
		},
	}
	f := newFixtureFor(t, ff, "3", "app")
	f.git.heads["/wt/app"] = "slop-bot/t3/work"
	f.git.commits["/wt/app"] = "new-head"
	require.NoError(t, f.store.Put(t.Context(), &state.Review{
		Ticket: "3", Repo: "app", URL: app297, Number: 297, State: "open", Branch: "slop-bot/t2/part3b",
	}))

	got := f.svc.Refresh(t.Context(), "3")
	require.Len(t, got, 1)
	assert.Equal(t, app297, got[0].URL)
	assert.Equal(t, "open", got[0].State)
	assert.Equal(t, "slop-bot/t2/part3b", got[0].Branch)

	_, err := f.svc.Check(t.Context(), "3", appOld)
	require.ErrorIs(t, err, reviews.ErrMismatch)
	r, err := f.svc.Check(t.Context(), "3", app297)
	require.NoError(t, err)
	require.NotNil(t, r)
	assert.Equal(t, app297, r.URL)
}

// The workflow's recorded PR is the ticket's current work, even when it is
// on a branch outside the ticket's own prefix (ticket 3 on t2/part3b).
func TestRefreshUsesTheWorkflowPROverAStaleBranchsMergedPR(t *testing.T) {
	t.Parallel()
	oldPR := &forge.Review{URL: appOld, Number: 97, State: forge.StateMerged, Branch: "slop-bot/t3/work", Head: "old"}
	ff := &fakeForge{
		byBranch: map[string]*forge.Review{"slop-bot/t3/work": oldPR},
		byURL: map[string]*forge.Review{
			app297: open(297, app297, "slop-bot/t2/part3b"),
			appOld: oldPR,
		},
	}
	f := newFixtureFor(t, ff, "3", "app")
	f.git.heads["/wt/app"] = "slop-bot/t3/work"
	f.git.commits["/wt/app"] = "new-head"
	require.NoError(t, f.workflows.Upsert(t.Context(), &state.Workflow{TicketID: "3", PR: app297}))

	got := f.svc.Refresh(t.Context(), "3")
	require.Len(t, got, 1)
	assert.Equal(t, app297, got[0].URL)

	r, err := f.svc.Check(t.Context(), "3", app297)
	require.NoError(t, err)
	require.NotNil(t, r)
	assert.Equal(t, app297, r.URL)
	_, err = f.svc.Check(t.Context(), "3", appOld)
	require.ErrorIs(t, err, reviews.ErrMismatch)
}

// A stale branch's merged PR is not presented as the ticket's review when
// nothing recorded says it is current work.
func TestRefreshDoesNotStoreAStaleBranchsMergedPR(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byBranch: map[string]*forge.Review{
		"slop-bot/t3/work": {URL: appOld, Number: 97, State: forge.StateMerged, Branch: "slop-bot/t3/work", Head: "old"},
	}}
	f := newFixtureFor(t, ff, "3", "app")
	f.git.heads["/wt/app"] = "slop-bot/t3/work"
	f.git.commits["/wt/app"] = "new-head"
	assert.Empty(t, f.svc.Refresh(t.Context(), "3"))
}

// A branch under the ticket's prefix but not the one the worktree is on is
// stale: Check must not accept its PR.
func TestCheckRejectsAStaleBranchUnderTheTicketPrefix(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byURL: map[string]*forge.Review{appPR: open(34, appPR, "slop-bot/t7/work")}}
	f := newFixtureOf(t, ff, "app")
	f.git.heads["/wt/app"] = "slop-bot/t7/next"
	_, err := f.svc.Check(t.Context(), "7", appPR)
	require.ErrorIs(t, err, reviews.ErrMismatch)
	assert.ErrorContains(t, err, "slop-bot/t7/next")
}

func TestCheckRejectsAReviewWhoseHeadIsNotTheWorktrees(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byURL: map[string]*forge.Review{appPR: {
		URL: appPR, Number: 34, State: forge.StateOpen, Branch: "slop-bot/t7/work", Head: "old-head",
	}}}
	f := newFixtureOf(t, ff, "app")
	f.git.heads["/wt/app"] = "slop-bot/t7/work"
	f.git.commits["/wt/app"] = "new-head"
	_, err := f.svc.Check(t.Context(), "7", appPR)
	require.ErrorIs(t, err, reviews.ErrMismatch)
	assert.ErrorContains(t, err, "commit")
}

// A merged review is retained for closed work until a new open PR is on the
// branch the worktree has switched to.
func TestRefreshKeepsAMergedReviewUntilANewBranchHasAnOpenPR(t *testing.T) {
	t.Parallel()
	merged := &forge.Review{URL: appPR, Number: 34, State: forge.StateMerged, Branch: "slop-bot/t7/work"}
	ff := &fakeForge{
		byBranch: map[string]*forge.Review{"slop-bot/t7/work": merged},
		byURL:    map[string]*forge.Review{appPR: merged, appOther: open(40, appOther, "slop-bot/t7/next")},
	}
	f := newFixtureOf(t, ff, "app")
	require.NoError(t, f.store.Put(t.Context(), &state.Review{
		Ticket: "7", Repo: "app", URL: appPR, Number: 34, State: "merged", Branch: "slop-bot/t7/work",
	}))
	got := f.svc.Refresh(t.Context(), "7")
	require.Len(t, got, 1)
	assert.Equal(t, "merged", got[0].State)

	f.git.heads["/wt/app"] = "slop-bot/t7/next"
	ff.mu.Lock()
	ff.byBranch["slop-bot/t7/next"] = open(40, appOther, "slop-bot/t7/next")
	ff.mu.Unlock()
	got = f.svc.Refresh(t.Context(), "7")
	require.Len(t, got, 1)
	assert.Equal(t, appOther, got[0].URL)
}

// Workflow.PR is stored verbatim, so an equivalent non-canonical URL must
// still match the forge's canonical review.
func TestCheckMatchesAWorkflowPRWithANonCanonicalURL(t *testing.T) {
	t.Parallel()
	currentPR := open(297, app297, "slop-bot/t2/part3b")
	ff := &fakeForge{byURL: map[string]*forge.Review{
		app297:      currentPR,
		app297Files: currentPR,
		appOld:      {URL: appOld, Number: 97, State: forge.StateMerged, Branch: "slop-bot/t3/work"},
	}}
	f := newFixtureFor(t, ff, "3", "app")
	require.NoError(t, f.workflows.Upsert(t.Context(), &state.Workflow{TicketID: "3", PR: app297Files}))

	r, err := f.svc.Check(t.Context(), "3", app297)
	require.NoError(t, err)
	require.NotNil(t, r)
	assert.Equal(t, app297, r.URL)
	_, err = f.svc.Check(t.Context(), "3", appOld)
	require.ErrorIs(t, err, reviews.ErrMismatch)
}

// A closed workflow PR must not replace the ticket's open recorded review.
func TestRefreshKeepsTheOpenRecordedReviewOverAClosedWorkflowPR(t *testing.T) {
	t.Parallel()
	oldPR := &forge.Review{URL: appOld, Number: 97, State: forge.StateMerged, Branch: "slop-bot/t3/work", Head: "old"}
	ff := &fakeForge{
		byBranch: map[string]*forge.Review{"slop-bot/t3/work": oldPR},
		byURL: map[string]*forge.Review{
			app297: open(297, app297, "slop-bot/t2/part3b"),
			appOld: oldPR,
		},
	}
	f := newFixtureFor(t, ff, "3", "app")
	f.git.heads["/wt/app"] = "slop-bot/t3/work"
	f.git.commits["/wt/app"] = "new-head"
	require.NoError(t, f.store.Put(t.Context(), &state.Review{
		Ticket: "3", Repo: "app", URL: app297, Number: 297, State: "open", Branch: "slop-bot/t2/part3b",
	}))
	require.NoError(t, f.workflows.Upsert(t.Context(), &state.Workflow{TicketID: "3", PR: appOld}))

	got := f.svc.Refresh(t.Context(), "3")
	require.Len(t, got, 1)
	assert.Equal(t, app297, got[0].URL)
	r, err := f.svc.Check(t.Context(), "3", app297)
	require.NoError(t, err)
	require.NotNil(t, r)
	_, err = f.svc.Check(t.Context(), "3", appOld)
	require.ErrorIs(t, err, reviews.ErrMismatch)
}

// While the workflow is off its retained rows say nothing current.
func TestRefreshIgnoresTheWorkflowWhenDisabled(t *testing.T) {
	t.Parallel()
	oldPR := &forge.Review{URL: appOld, Number: 97, State: forge.StateMerged, Branch: "slop-bot/t3/work", Head: "old"}
	ff := &fakeForge{
		byBranch: map[string]*forge.Review{"slop-bot/t3/work": oldPR},
		byURL: map[string]*forge.Review{
			app297: open(297, app297, "slop-bot/t2/part3b"),
			appOld: oldPR,
		},
	}
	f := newFixtureFor(t, ff, "3", "app")
	f.git.heads["/wt/app"] = "slop-bot/t3/work"
	f.git.commits["/wt/app"] = "new-head"
	require.NoError(t, f.workflows.Upsert(t.Context(), &state.Workflow{TicketID: "3", PR: app297}))
	*f.workflowDisabled = true

	assert.Empty(t, f.svc.Refresh(t.Context(), "3"))
}

func TestCheckIsUncheckedWhenTheWorkflowLookupFails(t *testing.T) {
	t.Parallel()
	current := open(297, app297, "slop-bot/t2/part3b")
	ff := &fakeForge{
		byURL:    map[string]*forge.Review{app297: current, app297Files: current, appOld: current},
		viewErrs: map[string]error{app297Files: errors.New("rate limited")},
	}
	f := newFixtureFor(t, ff, "3", "app")
	require.NoError(t, f.workflows.Upsert(t.Context(), &state.Workflow{TicketID: "3", PR: app297Files}))

	r, err := f.svc.Check(t.Context(), "3", app297)
	require.NoError(t, err)
	assert.Nil(t, r)
}

// A legitimate branch switch from a recorded open PR on another ticket's
// branch to a new open PR on a ticket branch updates the review and Check.
func TestRefreshAndCheckSwitchFromACrossTicketRecordedBranch(t *testing.T) {
	t.Parallel()
	next := &forge.Review{URL: app300, Number: 300, State: forge.StateOpen, Branch: "slop-bot/t3/next", Head: "new-head"}
	ff := &fakeForge{
		byBranch: map[string]*forge.Review{"slop-bot/t3/next": next},
		byURL: map[string]*forge.Review{
			app297: open(297, app297, "slop-bot/t2/part3b"),
			app300: next,
		},
	}
	f := newFixtureFor(t, ff, "3", "app")
	f.git.heads["/wt/app"] = "slop-bot/t3/next"
	f.git.commits["/wt/app"] = "new-head"
	require.NoError(t, f.store.Put(t.Context(), &state.Review{
		Ticket: "3", Repo: "app", URL: app297, Number: 297, State: "open", Branch: "slop-bot/t2/part3b",
	}))

	r, err := f.svc.Check(t.Context(), "3", app300)
	require.NoError(t, err)
	require.NotNil(t, r)
	got := f.svc.Refresh(t.Context(), "3")
	require.Len(t, got, 1)
	assert.Equal(t, app300, got[0].URL)
}

// An open stale workflow PR whose branch the worktree is not on does not
// replace the recorded open review, and Check still accepts the recorded one.
func TestRefreshKeepsStoredOpenOverConflictingOpenWorkflowPR(t *testing.T) {
	t.Parallel()
	oldPR := &forge.Review{URL: appOld, Number: 97, State: forge.StateOpen, Branch: "slop-bot/t3/work", Head: "old"}
	ff := &fakeForge{
		byBranch: map[string]*forge.Review{"slop-bot/t3/work": oldPR},
		byURL: map[string]*forge.Review{
			app297: open(297, app297, "slop-bot/t2/part3b"),
			appOld: oldPR,
		},
	}
	f := newFixtureFor(t, ff, "3", "app")
	f.git.heads["/wt/app"] = "slop-bot/t2/part3b"
	f.git.commits["/wt/app"] = "new-head"
	require.NoError(t, f.store.Put(t.Context(), &state.Review{
		Ticket: "3", Repo: "app", URL: app297, Number: 297, State: "open", Branch: "slop-bot/t2/part3b",
	}))
	require.NoError(t, f.workflows.Upsert(t.Context(), &state.Workflow{TicketID: "3", PR: appOld}))

	got := f.svc.Refresh(t.Context(), "3")
	require.Len(t, got, 1)
	assert.Equal(t, app297, got[0].URL)
	r, err := f.svc.Check(t.Context(), "3", app297)
	require.NoError(t, err)
	require.NotNil(t, r)
	_, err = f.svc.Check(t.Context(), "3", appOld)
	require.ErrorIs(t, err, reviews.ErrMismatch)
}

// A stale open workflow PR does not stop Check accepting the new PR on the
// branch the worktree actually switched to.
func TestCheckAllowsASwitchOverAStaleOpenWorkflowPR(t *testing.T) {
	t.Parallel()
	oldPR := &forge.Review{URL: appOld, Number: 97, State: forge.StateOpen, Branch: "slop-bot/t3/work", Head: "old"}
	next := &forge.Review{URL: app300, Number: 300, State: forge.StateOpen, Branch: "slop-bot/t3/next", Head: "new-head"}
	ff := &fakeForge{byURL: map[string]*forge.Review{
		app297: open(297, app297, "slop-bot/t2/part3b"),
		appOld: oldPR,
		app300: next,
	}}
	f := newFixtureFor(t, ff, "3", "app")
	f.git.heads["/wt/app"] = "slop-bot/t3/next"
	f.git.commits["/wt/app"] = "new-head"
	require.NoError(t, f.store.Put(t.Context(), &state.Review{
		Ticket: "3", Repo: "app", URL: app297, Number: 297, State: "open", Branch: "slop-bot/t2/part3b",
	}))
	require.NoError(t, f.workflows.Upsert(t.Context(), &state.Workflow{TicketID: "3", PR: appOld}))

	r, err := f.svc.Check(t.Context(), "3", app300)
	require.NoError(t, err)
	require.NotNil(t, r)
	assert.Equal(t, app300, r.URL)
}

func TestRefreshLetsASupportedWorkflowPRSupersedeTheRecordedOne(t *testing.T) {
	t.Parallel()
	next := &forge.Review{URL: app300, Number: 300, State: forge.StateOpen, Branch: "slop-bot/t3/next", Head: "new-head"}
	ff := &fakeForge{byURL: map[string]*forge.Review{
		app297: open(297, app297, "slop-bot/t2/part3b"),
		app300: next,
	}}
	f := newFixtureFor(t, ff, "3", "app")
	f.git.heads["/wt/app"] = "slop-bot/t3/next"
	f.git.commits["/wt/app"] = "new-head"
	require.NoError(t, f.store.Put(t.Context(), &state.Review{
		Ticket: "3", Repo: "app", URL: app297, Number: 297, State: "open", Branch: "slop-bot/t2/part3b",
	}))
	require.NoError(t, f.workflows.Upsert(t.Context(), &state.Workflow{TicketID: "3", PR: app300}))

	r, err := f.svc.Check(t.Context(), "3", app300)
	require.NoError(t, err)
	require.NotNil(t, r)
	assert.Equal(t, app300, r.URL)
	got := f.svc.Refresh(t.Context(), "3")
	require.Len(t, got, 1)
	assert.Equal(t, app300, got[0].URL)
}

func TestRefreshAndCheckKeepTheWorkflowPROnItsOwnRepo(t *testing.T) {
	t.Parallel()
	libReview := open(2, libPR, "slop-bot/t7/work")
	ff := &fakeForge{
		byBranch: map[string]*forge.Review{"slop-bot/t7/work": libReview},
		byURL: map[string]*forge.Review{
			appPR: open(34, appPR, "slop-bot/t7/work"),
			libPR: libReview,
		},
	}
	f := newFixtureOf(t, ff, "app", "lib")
	require.NoError(t, f.workflows.Upsert(t.Context(), &state.Workflow{TicketID: "7", PR: appPR}))

	checked, err := f.svc.Check(t.Context(), "7", libPR)
	require.NoError(t, err)
	require.NotNil(t, checked)
	got := f.svc.Refresh(t.Context(), "7")
	require.Len(t, got, 2)
	byRepo := map[string]string{}
	for _, r := range got {
		byRepo[r.Repo] = r.URL
	}
	assert.Equal(t, appPR, byRepo["app"])
	assert.Equal(t, libPR, byRepo["lib"])
	r, err := f.svc.Check(t.Context(), "7", libPR)
	require.NoError(t, err)
	require.NotNil(t, r)
	assert.Equal(t, libPR, r.URL)
}

func TestRefreshKeepsStoredReviewWhenWorkflowLookupFails(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{
		byURL:    map[string]*forge.Review{app297: open(297, app297, "slop-bot/t2/part3b"), appOld: open(97, appOld, "slop-bot/t3/work")},
		viewErrs: map[string]error{appOld: errors.New("rate limited")},
	}
	f := newFixtureFor(t, ff, "3", "app")
	require.NoError(t, f.store.Put(t.Context(), &state.Review{
		Ticket: "3", Repo: "app", URL: app297, Number: 297, State: "open", Branch: "slop-bot/t2/part3b",
	}))
	require.NoError(t, f.workflows.Upsert(t.Context(), &state.Workflow{TicketID: "3", PR: appOld}))

	got := f.svc.Refresh(t.Context(), "3")
	require.Len(t, got, 1)
	assert.Equal(t, app297, got[0].URL)
}

// A closed stale PR must not pass Check just because the worktree sits at
// its old commit while the workflow records an open current PR.
func TestCheckRejectsAClosedPRMatchingTheStaleWorktreeWhenWorkflowIsOpen(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byURL: map[string]*forge.Review{
		app297: open(297, app297, "slop-bot/t2/part3b"),
		appOld: {URL: appOld, Number: 97, State: forge.StateMerged, Branch: "slop-bot/t3/work", Head: "old"},
	}}
	f := newFixtureFor(t, ff, "3", "app")
	f.git.heads["/wt/app"] = "slop-bot/t3/work"
	f.git.commits["/wt/app"] = "old"
	require.NoError(t, f.workflows.Upsert(t.Context(), &state.Workflow{TicketID: "3", PR: app297}))

	_, err := f.svc.Check(t.Context(), "3", appOld)
	require.ErrorIs(t, err, reviews.ErrMismatch)
}

// On a detached HEAD, Check validates the branch against the recorded one
// rather than accepting any branch under the ticket prefix.
func TestCheckRejectsAStaleBranchOnADetachedHEAD(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byURL: map[string]*forge.Review{
		appOther: {URL: appOther, Number: 40, State: forge.StateOpen, Branch: "slop-bot/t7/other", Head: "head-1"},
	}}
	f := newFixtureOf(t, ff, "app")
	f.git.commits["/wt/app"] = "head-1"
	_, err := f.svc.Check(t.Context(), "7", appOther)
	require.ErrorIs(t, err, reviews.ErrMismatch)
}

// A worktree checked out on main still has the recorded ticket branch as
// its work branch; its main commit is not evidence against the PR's head.
func TestRefreshAndCheckWorkOnMainWithATicketBranchPR(t *testing.T) {
	t.Parallel()
	pr := &forge.Review{URL: appPR, Number: 34, State: forge.StateOpen, Branch: "slop-bot/t7/work", Head: "pr-head"}
	ff := &fakeForge{
		byBranch: map[string]*forge.Review{"slop-bot/t7/work": pr},
		byURL:    map[string]*forge.Review{appPR: pr},
	}
	f := newFixtureOf(t, ff, "app")
	f.git.heads["/wt/app"] = "main"
	f.git.commits["/wt/app"] = "main-head"
	got := f.svc.Refresh(t.Context(), "7")
	require.Len(t, got, 1)
	assert.Equal(t, appPR, got[0].URL)
	r, err := f.svc.Check(t.Context(), "7", appPR)
	require.NoError(t, err)
	require.NotNil(t, r)
	assert.Equal(t, appPR, r.URL)
}

// A workflow PR whose URL has gone missing is ignored, so the stored review
// is still refreshed from the forge.
func TestRefreshRefreshesStoredReviewWhenWorkflowPRIsMissing(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byURL: map[string]*forge.Review{
		app297:  {URL: app297, Number: 297, State: forge.StateMerged, Branch: "slop-bot/t2/part3b"},
		appGone: nil,
	}}
	f := newFixtureFor(t, ff, "3", "app")
	require.NoError(t, f.store.Put(t.Context(), &state.Review{
		Ticket: "3", Repo: "app", URL: app297, Number: 297, State: "open", Branch: "slop-bot/t2/part3b",
	}))
	require.NoError(t, f.workflows.Upsert(t.Context(), &state.Workflow{TicketID: "3", PR: appGone}))

	got := f.svc.Refresh(t.Context(), "3")
	require.Len(t, got, 1)
	assert.Equal(t, "merged", got[0].State)
}

// A merged PR found only by branch is stored when the worktree is at its
// head, but not when the worktree is merely on main.
func TestRefreshStoresAClosedPRMatchingTheWorktreeHead(t *testing.T) {
	t.Parallel()
	merged := &forge.Review{URL: appPR, Number: 34, State: forge.StateMerged, Branch: "slop-bot/t7/work", Head: "head-1"}
	ff := &fakeForge{
		byBranch: map[string]*forge.Review{"slop-bot/t7/work": merged},
		byURL:    map[string]*forge.Review{appPR: merged},
	}
	f := newFixtureOf(t, ff, "app")
	f.git.heads["/wt/app"] = "slop-bot/t7/work"
	f.git.commits["/wt/app"] = "head-1"
	got := f.svc.Refresh(t.Context(), "7")
	require.Len(t, got, 1)
	assert.Equal(t, "merged", got[0].State)

	other := newFixtureOf(t, ff, "app")
	other.git.heads["/wt/app"] = "main"
	other.git.commits["/wt/app"] = "main-head"
	assert.Empty(t, other.svc.Refresh(t.Context(), "7"))
}

// Ticket 3's worktree actually checked out on slop-bot/t2/part3b is enough
// evidence to find and check its open PR without a stored review or workflow.
func TestRefreshAndCheckFindATicket3PRFromTheCheckedOutOtherBranch(t *testing.T) {
	t.Parallel()
	pr := &forge.Review{URL: app297, Number: 297, State: forge.StateOpen, Branch: "slop-bot/t2/part3b", Head: "new-head"}
	ff := &fakeForge{
		byBranch: map[string]*forge.Review{"slop-bot/t2/part3b": pr},
		byURL:    map[string]*forge.Review{app297: pr},
	}
	f := newFixtureFor(t, ff, "3", "app")
	f.git.heads["/wt/app"] = "slop-bot/t2/part3b"
	f.git.commits["/wt/app"] = "new-head"

	got := f.svc.Refresh(t.Context(), "3")
	require.Len(t, got, 1)
	assert.Equal(t, app297, got[0].URL)
	r, err := f.svc.Check(t.Context(), "3", app297)
	require.NoError(t, err)
	require.NotNil(t, r)
	assert.Equal(t, app297, r.URL)
}

// A stale open workflow PR must not overwrite a merged recorded review when
// the worktree still points at the recorded PR's branch.
func TestRefreshAndCheckKeepMergedRecordedReviewOverStaleOpenWorkflow(t *testing.T) {
	t.Parallel()
	current := &forge.Review{URL: app297, Number: 297, State: forge.StateMerged, Branch: "slop-bot/t2/part3b", Head: "new-head"}
	oldPR := &forge.Review{URL: appOld, Number: 97, State: forge.StateOpen, Branch: "slop-bot/t3/work", Head: "old"}
	ff := &fakeForge{byURL: map[string]*forge.Review{app297: current, appOld: oldPR}}
	f := newFixtureFor(t, ff, "3", "app")
	f.git.heads["/wt/app"] = "slop-bot/t2/part3b"
	f.git.commits["/wt/app"] = "new-head"
	require.NoError(t, f.store.Put(t.Context(), &state.Review{
		Ticket: "3", Repo: "app", URL: app297, Number: 297, State: "merged", Branch: "slop-bot/t2/part3b",
	}))
	require.NoError(t, f.workflows.Upsert(t.Context(), &state.Workflow{TicketID: "3", PR: appOld}))

	got := f.svc.Refresh(t.Context(), "3")
	require.Len(t, got, 1)
	assert.Equal(t, app297, got[0].URL)
	assert.Equal(t, "merged", got[0].State)
	_, err := f.svc.Check(t.Context(), "3", appOld)
	require.ErrorIs(t, err, reviews.ErrMismatch)
	r, err := f.svc.Check(t.Context(), "3", app297)
	require.NoError(t, err)
	require.NotNil(t, r)
}

// When the stored open PR has become merged at the forge, a stale merged
// workflow PR must not replace it on the next refresh.
func TestRefreshKeepsRecordedReviewWhenItBecomesMergedOverStaleWorkflow(t *testing.T) {
	t.Parallel()
	oldPR := &forge.Review{URL: appOld, Number: 97, State: forge.StateMerged, Branch: "slop-bot/t3/work", Head: "old"}
	ff := &fakeForge{
		byBranch: map[string]*forge.Review{"slop-bot/t3/work": oldPR},
		byURL: map[string]*forge.Review{
			app297: {URL: app297, Number: 297, State: forge.StateMerged, Branch: "slop-bot/t2/part3b", Head: "new-head"},
			appOld: oldPR,
		},
	}
	f := newFixtureFor(t, ff, "3", "app")
	f.git.heads["/wt/app"] = "slop-bot/t3/work"
	f.git.commits["/wt/app"] = "new-head"
	require.NoError(t, f.store.Put(t.Context(), &state.Review{
		Ticket: "3", Repo: "app", URL: app297, Number: 297, State: "open", Branch: "slop-bot/t2/part3b",
	}))
	require.NoError(t, f.workflows.Upsert(t.Context(), &state.Workflow{TicketID: "3", PR: appOld}))

	got := f.svc.Refresh(t.Context(), "3")
	require.Len(t, got, 1)
	assert.Equal(t, app297, got[0].URL)
	assert.Equal(t, "merged", got[0].State)
	_, err := f.svc.Check(t.Context(), "3", appOld)
	require.ErrorIs(t, err, reviews.ErrMismatch)
}

func TestCheckRejectsAClosedPRFoundOnlyByBranch(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byURL: map[string]*forge.Review{
		appPR: {URL: appPR, Number: 34, State: forge.StateMerged, Branch: "slop-bot/t7/work", Head: "pr-head"},
	}}
	f := newFixtureOf(t, ff, "app")
	f.git.heads["/wt/app"] = "main"
	f.git.commits["/wt/app"] = "main-head"
	_, err := f.svc.Check(t.Context(), "7", appPR)
	require.ErrorIs(t, err, reviews.ErrMismatch)
	assert.ErrorContains(t, err, "not the ticket's current work")
}

func TestRefreshStoresAMergedWorkflowPRWithNoBranchReview(t *testing.T) {
	t.Parallel()
	merged := &forge.Review{URL: appPR, Number: 34, State: forge.StateMerged, Branch: "slop-bot/t7/work"}
	ff := &fakeForge{byURL: map[string]*forge.Review{appPR: merged}}
	f := newFixtureOf(t, ff, "app")
	require.NoError(t, f.workflows.Upsert(t.Context(), &state.Workflow{TicketID: "7", PR: appPR}))

	got := f.svc.Refresh(t.Context(), "7")
	require.Len(t, got, 1)
	assert.Equal(t, "merged", got[0].State)
}

func TestRefreshHandlesWorkflowLookupErrors(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{
		byBranch: map[string]*forge.Review{"slop-bot/t7/work": open(34, appPR, "slop-bot/t7/work")},
		byURL:    map[string]*forge.Review{appPR: open(34, appPR, "slop-bot/t7/work")},
	}
	f := newFixtureOf(t, ff, "app")
	f.workflow.err = errors.New("database is locked")
	got := f.svc.Refresh(t.Context(), "7")
	require.Len(t, got, 1)
	assert.Equal(t, appPR, got[0].URL)

	f.workflow.err = state.ErrNotFound
	got = f.svc.Refresh(t.Context(), "7")
	require.Len(t, got, 1)
	assert.Equal(t, appPR, got[0].URL)
}

func TestRefreshKeepsStoredReviewWhenItsForgeLookupFails(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{
		byURL:    map[string]*forge.Review{appPR: open(34, appPR, "slop-bot/t7/work")},
		viewErrs: map[string]error{appPR: errors.New("rate limited")},
	}
	f := newFixtureOf(t, ff, "app")
	require.NoError(t, f.store.Put(t.Context(), &state.Review{
		Ticket: "7", Repo: "app", URL: appPR, Number: 34, State: "open", Branch: "slop-bot/t7/work",
	}))
	got := f.svc.Refresh(t.Context(), "7")
	require.Len(t, got, 1)
	assert.Equal(t, appPR, got[0].URL)
}

func TestRefreshSkipsAReviewWithNoBranch(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byBranch: map[string]*forge.Review{
		"slop-bot/t7/work": {URL: appPR, Number: 34, State: forge.StateOpen},
	}}
	f := newFixtureOf(t, ff, "app")
	assert.Empty(t, f.svc.Refresh(t.Context(), "7"))
}

func TestRefreshStopsWhenTheWorkflowReviewIsNil(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{
		byURL:   map[string]*forge.Review{appPR: nil},
		viewNil: map[string]bool{appPR: true},
	}
	f := newFixtureOf(t, ff, "app")
	require.NoError(t, f.workflows.Upsert(t.Context(), &state.Workflow{TicketID: "7", PR: appPR}))
	assert.Empty(t, f.svc.Refresh(t.Context(), "7"))
}

func TestRefreshUpdatesStoredReviewWhenWorkflowNamesTheSamePR(t *testing.T) {
	t.Parallel()
	merged := &forge.Review{URL: app297, Number: 297, State: forge.StateMerged, Branch: "slop-bot/t2/part3b"}
	ff := &fakeForge{byURL: map[string]*forge.Review{app297: merged}}
	f := newFixtureFor(t, ff, "3", "app")
	require.NoError(t, f.store.Put(t.Context(), &state.Review{
		Ticket: "3", Repo: "app", URL: app297, Number: 297, State: "open", Branch: "slop-bot/t2/part3b",
	}))
	require.NoError(t, f.workflows.Upsert(t.Context(), &state.Workflow{TicketID: "3", PR: app297}))

	got := f.svc.Refresh(t.Context(), "3")
	require.Len(t, got, 1)
	assert.Equal(t, "merged", got[0].State)
}
