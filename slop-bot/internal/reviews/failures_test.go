package reviews_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	clock "github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/reviews"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var errBroken = errors.New("it broke")

// brokenNames can't say which branches are a ticket's.
type brokenNames struct{}

func (brokenNames) Branches(context.Context, ident.TicketID, string) (*worktree.Branches, error) {
	return nil, errBroken
}

// flakyForge is the fake forge, except that it can't be asked about one URL.
type flakyForge struct {
	*fakeForge
	failOn string
}

func (f flakyForge) Review(ctx context.Context, p *forge.Project, url string) (*forge.Review, error) {
	if url == f.failOn {
		return nil, errBroken
	}
	return f.fakeForge.Review(ctx, p, url)
}

type flakyForges struct{ f flakyForge }

func (ff flakyForges) Resolve(remote string, s *forge.Setting) (forge.Forge, *forge.Project, error) {
	_, p, err := fakeForges{ff.f.fakeForge}.Resolve(remote, s)
	return ff.f, p, err
}

// rowWithoutAPR is a workflow row its ticket hasn't named a PR in.
type rowWithoutAPR struct{}

func (rowWithoutAPR) GetWorkflow(_ context.Context, ticket ident.TicketID) (*tickets.Workflow, error) {
	return &tickets.Workflow{Ticket: ticket, Ctx: tickets.WorkflowCtx{PRs: []tickets.PullRequest{{ID: "  "}}}}, nil
}

// gitFailing runs git as the wrapped one does, except for the commands it
// is told to fail.
type gitFailing struct {
	reviews.Git
	command string
}

func (g gitFailing) Run(ctx context.Context, dir string, args ...string) (string, error) {
	if args[0] == g.command {
		return "", errBroken
	}
	return g.Git.Run(ctx, dir, args...)
}

// serviceOver is a service on f's clone and a fresh store, with opts
// adjusted by mutate.
func (f *evidenceFixture) serviceOver(t *testing.T, ff reviews.Forges, mutate func(o *reviews.Options)) *reviews.Service {
	t.Helper()
	agent := &state.Agent{ID: "t5-a", Ticket: "5", Worktrees: []state.Worktree{{Repo: "app", Path: f.clone.path, Branch: "slop-bot/t5/work"}}}
	o := &reviews.Options{
		Store: f.store, Agents: fakeAgents{agent}, Names: legacyNames, Git: f.clone.git, Forges: ff,
		Repos: fakeRepos{"app": {Name: "app", Path: f.clone.path}}, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0),
	}
	mutate(o)
	svc := reviews.New(o)
	t.Cleanup(svc.Close)
	return svc
}

func TestCheckCannotTellWhenTheTicketsBranchesCantBeRead(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byURL: map[string]*forge.Review{}}
	f := newEvidenceFixture(t, ff)
	ff.byURL[appPR] = headed(34, appPR, "slop-bot/t5/work", f.clone.own)
	svc := f.serviceOver(t, fakeForges{ff}, func(o *reviews.Options) { o.Names = brokenNames{} })

	r, err := svc.Check(t.Context(), "5", appPR)
	require.NoError(t, err, "an unreadable name store refuses nothing")
	assert.Nil(t, r)
	stored, err := f.store.ForTicket(t.Context(), "5")
	require.NoError(t, err)
	assert.Empty(t, stored)
}

// Rebased and not pushed, the PR's head is in the branch's reflog only. When
// the reflog can't be read the head can't be matched to the branch, so
// nothing is linked on a guess.
func TestCheckLinksNothingOnARebasedHeadWhenTheReflogCantBeRead(t *testing.T) {
	t.Parallel()
	for _, reflogReadable := range []bool{true, false} {
		ff := &fakeForge{byURL: map[string]*forge.Review{}}
		f := newEvidenceFixture(t, ff)
		old := f.clone.own
		c := f.clone
		c.run(c.path, "checkout", "-q", "slop-bot/t5/work")
		c.run(c.path, "commit", "-q", "--amend", "-m", "ticket 5's work, reworded")
		c.run(c.path, "checkout", "-q", "main")
		ff.byURL[appPR] = headed(34, appPR, "slop-bot/t5/work", old)
		svc := f.serviceOver(t, fakeForges{ff}, func(o *reviews.Options) {
			if !reflogReadable {
				o.Git = gitFailing{Git: o.Git, command: "reflog"}
			}
		})

		r, err := svc.Check(t.Context(), "5", appPR)
		require.NoError(t, err)
		assert.Equal(t, reflogReadable, r != nil, "reflog readable: %v", reflogReadable)
	}
}

// A workflow row with no PR in it names nothing, so the branch decides.
func TestAWorkflowRowWithoutAPRDoesNotNameAReview(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byURL: map[string]*forge.Review{}}
	f := newEvidenceFixtureWith(t, ff, rowWithoutAPR{})
	ff.byURL[otherPR] = headed(51, otherPR, "slop-bot/t6/work", f.clone.own)

	_, err := f.svc.Check(t.Context(), "5", otherPR)
	require.ErrorIs(t, err, reviews.ErrMismatch)
}

// The row names another PR, which the forge can't be asked about: whether
// the row names this one is unknown, so a review of another branch isn't
// called a mismatch.
func TestCheckCannotTellWhenTheWorkflowsPRCantBeAskedAbout(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byURL: map[string]*forge.Review{}}
	f := newEvidenceFixture(t, ff)
	ff.byURL[otherPR] = headed(51, otherPR, "slop-bot/t6/work", f.clone.own)
	ff.byURL[ownPR] = headed(50, ownPR, "slop-bot/t5/work", f.clone.own)
	svc := f.serviceOver(t, flakyForges{flakyForge{ff, ownPR}}, func(o *reviews.Options) { o.Workflow = fakeWorkflow{pr: ownPR} })

	r, err := svc.Check(t.Context(), "5", otherPR)
	require.NoError(t, err)
	assert.Nil(t, r)

	svc = f.serviceOver(t, fakeForges{ff}, func(o *reviews.Options) { o.Workflow = fakeWorkflow{pr: ownPR} })
	_, err = svc.Check(t.Context(), "5", otherPR)
	require.ErrorIs(t, err, reviews.ErrMismatch, "with the row's PR answered, the branch decides")
}

// unprovenUnreadable is a store whose unproven links can't be read.
type unprovenUnreadable struct{ reviews.Store }

func (unprovenUnreadable) Unproven(context.Context, ident.TicketID) (map[string]bool, error) {
	return nil, errBroken
}

// Whether the row's word counts can't be told when the ticket's unproven
// links can't be read, so a review of another branch isn't called a
// mismatch, nor linked.
func TestCheckCannotTellWhenTheUnprovenLinksCantBeRead(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byURL: map[string]*forge.Review{}}
	f := newEvidenceFixture(t, ff)
	ff.byURL[otherPR] = headed(51, otherPR, "slop-bot/t6/work", f.clone.own)
	svc := f.serviceOver(t, fakeForges{ff}, func(o *reviews.Options) {
		o.Workflow = fakeWorkflow{pr: otherPR}
		o.Store = unprovenUnreadable{f.store}
	})

	r, err := svc.Check(t.Context(), "5", otherPR)
	require.NoError(t, err)
	assert.Nil(t, r)
	stored, err := f.store.ForTicket(t.Context(), "5")
	require.NoError(t, err)
	assert.Empty(t, stored)
}

// A refresh links only a review shown to be the ticket's.
func TestRefreshDoesNotLinkAReviewOfAnotherTicketsBranch(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byBranch: map[string]*forge.Review{}}
	f := newEvidenceFixture(t, ff)
	ff.byBranch["slop-bot/t5/work"] = headed(51, otherPR, "slop-bot/t6/work", f.clone.own)

	assert.Empty(t, f.svc.Refresh(t.Context(), "5"))
	stored, err := f.store.ForTicket(t.Context(), "5")
	require.NoError(t, err)
	assert.Empty(t, stored)
}

// A worktree on no branch has no review to look up; a forge asked for no
// branch lists every review.
func TestRefreshAsksNothingOfAWorktreeOnNoBranch(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byBranch: map[string]*forge.Review{"": open(1, appPR, "slop-bot/t7/work")}}
	f := newFixtureOf(t, ff, "app")
	svc := f.serviceOn(t, ff, &state.Agent{ID: "t7-a", Ticket: "7", Worktrees: []state.Worktree{{Repo: "app", Path: "/wt/app"}}})

	assert.Empty(t, svc.Refresh(t.Context(), "7"))
	found, _ := ff.calls()
	assert.Empty(t, found)
}

func (f *fixture) serviceOn(t *testing.T, ff *fakeForge, agent *state.Agent) *reviews.Service {
	t.Helper()
	st := state.New(sqlitextest.Open(t, state.Migrations()), f.clock)
	t.Cleanup(func() { _ = st.Close() })
	svc := reviews.New(&reviews.Options{
		Store: st.Reviews, Agents: fakeAgents{agent}, Names: fakeNames{}, Git: f.git, Forges: fakeForges{ff},
		Repos: fakeRepos{"app": {Name: "app", Path: "/src/app"}}, Logger: slog.New(slog.DiscardHandler), Clock: f.clock,
	})
	t.Cleanup(svc.Close)
	return svc
}

func TestBranchReviewsSkipsABlankBranch(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byBranch: map[string]*forge.Review{"slop-bot/t7/work": open(34, appPR, "slop-bot/t7/work"), "": open(1, libPR, "")}}
	f := newFixtureOf(t, ff, "app")

	got, err := f.svc.BranchReviews(t.Context(), "app", []string{"", "slop-bot/t7/work"})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, appPR, got["slop-bot/t7/work"].URL)
	found, _ := ff.calls()
	assert.Equal(t, []string{"slop-bot/t7/work"}, found)
}

// dropper is a state.Reviews whose reads, verifies or drops fail as the
// test says.
type dropper struct {
	reviews.Unproven
	unverified, verify, drop error
}

func (d dropper) Unverified(ctx context.Context) ([]state.Review, error) {
	if d.unverified != nil {
		return nil, d.unverified
	}
	return d.Unproven.Unverified(ctx)
}

func (d dropper) Verify(ctx context.Context, r *state.Review) (bool, error) {
	if d.verify != nil {
		return false, d.verify
	}
	return d.Unproven.Verify(ctx, r)
}

func (d dropper) Drop(ctx context.Context, r *state.Review, why string) (bool, error) {
	if d.drop != nil {
		return false, d.drop
	}
	return d.Unproven.Drop(ctx, r, why)
}

func TestRecheckStopsWhenTheStoreFails(t *testing.T) {
	t.Parallel()
	live := func(ident.TicketID) bool { return true }
	ff := &fakeForge{byURL: map[string]*forge.Review{}}
	f := newEvidenceFixture(t, ff)
	ff.byURL[ownPR] = headed(50, ownPR, "slop-bot/t5/work", f.clone.own)
	ff.byURL[otherPR] = headed(51, otherPR, "slop-bot/t6/work", f.clone.own)
	require.NoError(t, f.store.Put(t.Context(), &state.Review{Ticket: "5", Repo: "app", URL: ownPR, Number: 50, State: "open", Branch: "slop-bot/t5/work"}))

	_, err := f.svc.Recheck(t.Context(), dropper{Unproven: f.store, unverified: errBroken}, live)
	require.ErrorIs(t, err, errBroken, "the unverified links can't be read")

	_, err = f.svc.Recheck(t.Context(), dropper{Unproven: f.store, verify: errBroken}, live)
	require.ErrorIs(t, err, errBroken, "a link shown to be the ticket's can't be marked so")

	require.NoError(t, f.store.Put(t.Context(), &state.Review{Ticket: "5", Repo: "app", URL: otherPR, Number: 51, State: "open", Branch: "slop-bot/t6/work"}))
	_, err = f.svc.Recheck(t.Context(), dropper{Unproven: f.store, drop: errBroken}, live)
	require.ErrorIs(t, err, errBroken, "a link that isn't the ticket's can't be dropped")
}

func TestRecheckKeepsALinkOfARepoWhoseForgeCantBeTold(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byURL: map[string]*forge.Review{}}
	f := newEvidenceFixture(t, ff)
	require.NoError(t, f.store.Put(t.Context(), &state.Review{Ticket: "5", Repo: "removed", URL: ownPR, Number: 50, State: "open", Branch: "slop-bot/t5/work"}))

	done, err := f.svc.Recheck(t.Context(), f.store, func(ident.TicketID) bool { return true })
	require.NoError(t, err)
	require.Len(t, done, 1)
	assert.Equal(t, reviews.OutcomeKept, done[0].Outcome)
}

// staleRead is a state.Reviews whose unverified links are as they were
// read before a refresh replaced one.
type staleRead struct {
	reviews.Unproven
	rows []state.Review
}

func (s staleRead) Unverified(context.Context) ([]state.Review, error) { return s.rows, nil }

// A refresh that links the repo's newer PR while a recheck is asking the
// forge about the old one: the recheck's verdict on the old link mustn't
// write it back over the new one.
func TestRecheckLeavesALinkReplacedMeanwhile(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	ff := &fakeForge{byURL: map[string]*forge.Review{}}
	f := newEvidenceFixture(t, ff)
	ff.byURL[ownPR] = headed(50, ownPR, "slop-bot/t5/work", f.clone.own)
	require.NoError(t, f.store.Put(ctx, &state.Review{Ticket: "5", Repo: "app", URL: ownPR, Number: 50, State: "open", Branch: "slop-bot/t5/work"}))
	read, err := f.store.Unverified(ctx)
	require.NoError(t, err)
	newer := &state.Review{Ticket: "5", Repo: "app", URL: mainPR, Number: 52, State: "open", Branch: "slop-bot/t5/work", Verified: true}
	require.NoError(t, f.store.Put(ctx, newer))

	done, err := f.svc.Recheck(ctx, staleRead{Unproven: f.store, rows: read}, func(ident.TicketID) bool { return true })
	require.NoError(t, err)
	require.Len(t, done, 1)
	assert.Equal(t, reviews.OutcomeKept, done[0].Outcome, "the link judged is no longer there to verify")
	got, err := f.store.ForTicket(ctx, "5")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, mainPR, got[0].URL, "the newer link stands")
}
