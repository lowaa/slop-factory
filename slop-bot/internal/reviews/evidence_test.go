package reviews_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	clock "github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx/gitxtest"
	"github.com/lowaa/slop-factory/slop-bot/internal/reviews"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// clone is a real clone of o/app on forge.example: main, origin/HEAD at
// main, and ticket 5's branch slop-bot/t5/work, named as before store ids,
// with one commit of its own; ticket 8's slop-bot/t8/work has none yet.
type clone struct {
	t    *testing.T
	git  *gitx.Git
	path string
	// main is main's tip; own is the ticket branch's own commit.
	main, own string
}

func newClone(t *testing.T) *clone {
	t.Helper()
	c := &clone{t: t, git: gitxtest.New(t), path: filepath.Join(t.TempDir(), "app")}
	c.run(filepath.Dir(c.path), "init", "-q", "-b", "main", c.path)
	c.run(c.path, "remote", "add", "origin", "git@forge.example:o/app.git")
	c.main = c.commit("README", "init")
	c.run(c.path, "update-ref", "refs/remotes/origin/main", c.main)
	c.run(c.path, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	c.run(c.path, "checkout", "-q", "-b", "slop-bot/t5/work")
	c.own = c.commit("work", "ticket 5's work")
	c.run(c.path, "checkout", "-q", "main")
	c.run(c.path, "branch", "slop-bot/t8/work")
	return c
}

func (c *clone) run(dir string, args ...string) string {
	c.t.Helper()
	out, err := c.git.Run(context.Background(), dir, args...)
	require.NoError(c.t, err)
	return strings.TrimSpace(out)
}

func (c *clone) commit(file, msg string) string {
	c.t.Helper()
	require.NoError(c.t, os.WriteFile(filepath.Join(c.path, file), []byte(msg+"\n"), 0o600))
	c.run(c.path, "add", file)
	c.run(c.path, "commit", "-q", "-m", msg)
	return c.run(c.path, "rev-parse", "HEAD")
}

// legacyNames is tickets 5 and 8 on this host from before store ids: the
// prefix isn't evidence, and the one branch each has recorded is.
var legacyNames = fakeNames{
	"5": {Prefix: "slop-bot/t5/", Recorded: []string{"slop-bot/t5/work"}},
	"8": {Prefix: "slop-bot/t8/", Recorded: []string{"slop-bot/t8/work"}},
}

type evidenceFixture struct {
	svc   *reviews.Service
	store *state.Reviews
	clone *clone
}

func newEvidenceFixture(t *testing.T, ff *fakeForge) *evidenceFixture {
	t.Helper()
	return newEvidenceFixtureWith(t, ff, nil)
}

func newEvidenceFixtureWith(t *testing.T, ff *fakeForge, wf reviews.Workflow) *evidenceFixture {
	t.Helper()
	return newEvidenceFixtureOf(t, ff, wf, legacyNames)
}

func newEvidenceFixtureOf(t *testing.T, ff *fakeForge, wf reviews.Workflow, names fakeNames) *evidenceFixture {
	t.Helper()
	c := newClone(t)
	st := state.New(sqlitextest.Open(t, state.Migrations()), clock.NewFake(t0))
	t.Cleanup(func() { _ = st.Close() })
	agent := &state.Agent{ID: "t5-a", Ticket: "5", Worktrees: []state.Worktree{{Repo: "app", Path: c.path, Branch: "slop-bot/t5/work"}}}
	svc := reviews.New(&reviews.Options{
		Store: st.Reviews, Agents: fakeAgents{agent}, Names: names, Workflow: wf, Git: c.git, Forges: fakeForges{ff},
		Repos: fakeRepos{"app": {Name: "app", Path: c.path}}, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(t0),
	})
	t.Cleanup(svc.Close)
	return &evidenceFixture{svc: svc, store: st.Reviews, clone: c}
}

func headed(n int, url, branch, head string) *forge.Review {
	r := open(n, url, branch)
	r.Head = head
	return r
}

// Two stores' ticket 5 both cut slop-bot/t5/work before store ids. Only a
// PR whose head is this clone's own work on it is linked: one at main's tip
// is what the other store's #314 looked like, a branch cut and pushed with
// nothing on it yet, and the same name says nothing.
func TestCheckLinksALegacyBranchsPROnlyOnItsOwnCommits(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		head     func(c *clone) string
		branch   string
		linked   bool
		mismatch string
	}{
		{name: "its head is this clone's work on the branch", head: func(c *clone) string { return c.own }, branch: "slop-bot/t5/work", linked: true},
		{name: "its head is main's tip", head: func(c *clone) string { return c.main }, branch: "slop-bot/t5/work"},
		{name: "its head isn't in this clone", head: func(*clone) string { return strings.Repeat("ab", 20) }, branch: "slop-bot/t5/work"},
		{name: "the forge gave no head", head: func(*clone) string { return "" }, branch: "slop-bot/t5/work"},
		{name: "another of its prefix's names, not in this clone", head: func(c *clone) string { return c.own }, branch: "slop-bot/t5/other"},
		{name: "a branch the ticket doesn't have", head: func(c *clone) string { return c.own }, branch: "slop-bot/t6/work",
			mismatch: "merges slop-bot/t6/work, which isn't one of ticket 5's branches"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ff := &fakeForge{byURL: map[string]*forge.Review{}}
			f := newEvidenceFixture(t, ff)
			ff.byURL[appPR] = headed(34, appPR, tc.branch, tc.head(f.clone))
			r, err := f.svc.Check(t.Context(), "5", appPR)
			stored, serr := f.store.ForTicket(t.Context(), "5")
			require.NoError(t, serr)
			switch {
			case tc.mismatch != "":
				require.ErrorIs(t, err, reviews.ErrMismatch)
				assert.ErrorContains(t, err, tc.mismatch)
			case tc.linked:
				require.NoError(t, err)
				require.NotNil(t, r)
				require.Len(t, stored, 1)
				assert.True(t, stored[0].Verified)
				return
			default:
				require.NoError(t, err)
				assert.Nil(t, r, "what can't be told isn't linked")
			}
			assert.Empty(t, stored)
		})
	}
}

// Ticket 5's agent switched to branches of tickets 3 and 4, so they are
// recorded as ones its worktree was on, and their commits are in this clone.
// A branch under another ticket's prefix, or cut for another ticket, is that
// ticket's: its PR isn't linked to ticket 5. A branch nobody cut, that the
// worktree was on, is still judged by its commits.
func TestAVisitedBranchOfAnotherTicketIsNoEvidence(t *testing.T) {
	t.Parallel()
	names := fakeNames{"5": {
		Prefix:   "slop-bot/t5/",
		Recorded: []string{"slop-bot/t5/work", "slop-bot/t3/work", "feature", "handmade"},
		Foreign:  []string{"feature"},
	}}
	for _, tc := range []struct {
		branch string
		linked bool
	}{
		{branch: "slop-bot/t3/work"},
		{branch: "feature"},
		{branch: "handmade", linked: true},
	} {
		t.Run(tc.branch, func(t *testing.T) {
			t.Parallel()
			ff := &fakeForge{byURL: map[string]*forge.Review{}}
			f := newEvidenceFixtureOf(t, ff, nil, names)
			c := f.clone
			c.run(c.path, "checkout", "-q", "-b", tc.branch, c.main)
			head := c.commit("visited", "work on "+tc.branch)
			c.run(c.path, "checkout", "-q", "main")
			ff.byURL[appPR] = headed(34, appPR, tc.branch, head)

			r, err := f.svc.Check(t.Context(), "5", appPR)
			stored, serr := f.store.ForTicket(t.Context(), "5")
			require.NoError(t, serr)
			if tc.linked {
				require.NoError(t, err)
				require.NotNil(t, r)
				assert.Len(t, stored, 1)
				return
			}
			require.ErrorIs(t, err, reviews.ErrMismatch)
			assert.ErrorContains(t, err, "another ticket's branch")
			assert.Empty(t, stored)
		})
	}
}

// A store-named branch is its store's alone, so its PR needs no commits
// compared.
func TestCheckLinksAStoreNamedBranchsPROnItsName(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byURL: map[string]*forge.Review{appPR: open(34, appPR, "slop-bot/t7/work")}}
	f := newFixtureOf(t, ff, "app")
	r, err := f.svc.Check(t.Context(), "7", appPR)
	require.NoError(t, err)
	require.NotNil(t, r)
	assert.True(t, r.Verified)
}

// The links made before there was evidence are judged once each: shown to
// be the ticket's, verified; merging another branch, dropped and kept among
// the dropped; untold, left as they were. A finished ticket's are history.
func TestRecheckSettlesTheLinksMadeBeforeStoreIDs(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byURL: map[string]*forge.Review{}}
	f := newEvidenceFixture(t, ff)
	ff.byURL[ownPR] = headed(50, ownPR, "slop-bot/t5/work", f.clone.own)
	ff.byURL[otherPR] = headed(51, otherPR, "slop-bot/t6/work", f.clone.own)
	ff.byURL[mainPR] = headed(52, mainPR, "slop-bot/t8/work", f.clone.main)
	ff.byURL[donePR] = headed(53, donePR, "slop-bot/t9/work", f.clone.own)
	ctx := t.Context()
	for _, r := range []state.Review{
		{Ticket: "5", Repo: "app", URL: ownPR, Number: 50, State: "open", Branch: "slop-bot/t5/work"},
		{Ticket: "6", Repo: "app", URL: otherPR, Number: 51, State: "open", Branch: "slop-bot/t6/work"},
		{Ticket: "8", Repo: "app", URL: mainPR, Number: 52, State: "open", Branch: "slop-bot/t8/work"},
		{Ticket: "9", Repo: "app", URL: donePR, Number: 53, State: "merged", Branch: "slop-bot/t9/work"},
	} {
		require.NoError(t, f.store.Put(ctx, &r))
	}
	live := func(t ident.TicketID) bool { return t != "9" }

	done, err := f.svc.Recheck(ctx, f.store, live)
	require.NoError(t, err)
	got := map[string]string{}
	for _, d := range done {
		got[d.Review.URL] = d.Outcome
	}
	assert.Equal(t, map[string]string{
		ownPR:   reviews.OutcomeVerified,
		otherPR: reviews.OutcomeDropped,
		mainPR:  reviews.OutcomeKept,
	}, got)

	unverified, err := f.store.Unverified(ctx)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{mainPR, donePR}, urlsOf(unverified), "an untold link and a finished ticket's stay as they were")
	dropped, err := f.store.Dropped(ctx)
	require.NoError(t, err)
	require.Len(t, dropped, 1)
	assert.Equal(t, otherPR, dropped[0].URL)
	assert.Contains(t, dropped[0].Why, "isn't one of ticket 6's branches")

	again, err := f.svc.Recheck(ctx, f.store, live)
	require.NoError(t, err)
	require.Len(t, again, 1, "a settled link isn't judged again")
	assert.Equal(t, mainPR, again[0].Review.URL)
}

func urlsOf(rs []state.Review) []string {
	out := make([]string, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.URL)
	}
	return out
}

// fakeWorkflow is the ticket's workflow row as the test gives it.
type fakeWorkflow struct {
	pr  string
	err error
}

func (w fakeWorkflow) GetWorkflow(_ context.Context, ticket ident.TicketID) (*tickets.Workflow, error) {
	if w.err != nil {
		return nil, w.err
	}
	if w.pr == "" {
		return nil, tickets.ErrNotFound
	}
	return &tickets.Workflow{Ticket: ticket, Ctx: tickets.WorkflowCtx{PRs: []tickets.PullRequest{{ID: w.pr}}}}, nil
}

// An agent on a branch named before store ids rebases its work and hasn't
// pushed it yet: the PR's head is its old commit, now only in the branch's
// reflog. It is still this clone's own work, so the link holds, and so it
// does once the PR merges and its head is on the default branch.
func TestALegacyBranchsPRStaysLinkedAcrossARebaseAndItsMerge(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		after func(c *clone)
		// kept is the branch still at the PR's head.
		kept bool
	}{
		{name: "rebased onto a moved main, not pushed", after: func(c *clone) {
			c.run(c.path, "checkout", "-q", "main")
			c.main = c.commit("other", "someone else's work")
			c.run(c.path, "update-ref", "refs/remotes/origin/main", c.main)
			c.run(c.path, "checkout", "-q", "slop-bot/t5/work")
			c.run(c.path, "rebase", "-q", "main")
			c.run(c.path, "checkout", "-q", "main")
		}},
		{name: "amended, not pushed", after: func(c *clone) {
			c.run(c.path, "checkout", "-q", "slop-bot/t5/work")
			c.run(c.path, "commit", "-q", "--amend", "-m", "ticket 5's work, reworded")
			c.run(c.path, "checkout", "-q", "main")
		}},
		{name: "merged with a merge commit", kept: true, after: func(c *clone) {
			c.run(c.path, "merge", "-q", "--no-ff", "-m", "merge", "slop-bot/t5/work")
			c.run(c.path, "update-ref", "refs/remotes/origin/main", c.run(c.path, "rev-parse", "HEAD"))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ff := &fakeForge{byURL: map[string]*forge.Review{}}
			f := newEvidenceFixture(t, ff)
			ff.byURL[ownPR] = headed(50, ownPR, "slop-bot/t5/work", f.clone.own)
			require.NoError(t, f.store.Put(t.Context(), &state.Review{Ticket: "5", Repo: "app", URL: ownPR, Number: 50, State: "open", Branch: "slop-bot/t5/work"}))
			tc.after(f.clone)
			if !tc.kept {
				require.NotEqual(t, f.clone.own, f.clone.run(f.clone.path, "rev-parse", "slop-bot/t5/work^{commit}"), "the branch has moved off the PR's head")
			}

			done, err := f.svc.Recheck(t.Context(), f.store, func(ident.TicketID) bool { return true })
			require.NoError(t, err)
			require.Len(t, done, 1)
			assert.Equal(t, reviews.OutcomeVerified, done[0].Outcome, done[0].Why)
			r, err := f.svc.Check(t.Context(), "5", ownPR)
			require.NoError(t, err)
			require.NotNil(t, r)
			assert.True(t, r.Verified)
		})
	}
}

// The PR the ticket's workflow row names is this store's own, whatever its
// branch is called; a row that names nothing, or names a PR that is gone,
// is no evidence, and the branch decides. A row that can't be read refuses
// nothing: it might have named it.
func TestTheWorkflowsPRIsTheTicketsOwn(t *testing.T) {
	t.Parallel()
	const elsewhere = "https://forge.example/o/app/pull/60"
	for _, tc := range []struct {
		name     string
		wf       fakeWorkflow
		url      string
		state    forge.State
		repos    []string
		linked   bool
		untold   bool
		mismatch string
	}{
		{name: "open", wf: fakeWorkflow{pr: appOther}, url: appOther, state: forge.StateOpen, linked: true},
		{name: "merged", wf: fakeWorkflow{pr: appOther}, url: appOther, state: forge.StateMerged, linked: true},
		{name: "spelt another way", wf: fakeWorkflow{pr: appOther + "/"}, url: appOther, state: forge.StateOpen, linked: true},
		{name: "another PR than the row's", wf: fakeWorkflow{pr: elsewhere}, url: appOther, state: forge.StateOpen,
			mismatch: "merges slop-bot/t8/work, which isn't one of ticket 7's branches"},
		{name: "the row's PR is gone", wf: fakeWorkflow{pr: appGone}, url: appOther, state: forge.StateOpen,
			mismatch: "merges slop-bot/t8/work"},
		{name: "the row can't be read", wf: fakeWorkflow{err: errors.New("database is locked")}, url: appOther, state: forge.StateOpen, untold: true},
		{name: "no row", url: appOther, state: forge.StateOpen, mismatch: "merges slop-bot/t8/work"},
		{name: "on another of the ticket's repos", wf: fakeWorkflow{pr: libPR}, url: libPR, state: forge.StateOpen, repos: []string{"app", "lib"}, linked: true},
		{name: "a repo other than the row's", wf: fakeWorkflow{pr: libPR}, url: appOther, state: forge.StateOpen, repos: []string{"app", "lib"},
			mismatch: "merges slop-bot/t8/work"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			other := open(40, appOther, "slop-bot/t8/work")
			other.State = tc.state
			lib := open(2, libPR, "feature/lib")
			ff := &fakeForge{byURL: map[string]*forge.Review{appOther: other, appOther + "/": other, libPR: lib, appGone: nil, elsewhere: open(60, elsewhere, "x")}}
			repos := tc.repos
			if repos == nil {
				repos = []string{"app"}
			}
			f := newFixtureWith(t, ff, tc.wf, repos...)
			r, err := f.svc.Check(t.Context(), "7", tc.url)
			if tc.untold {
				require.NoError(t, err)
				assert.Nil(t, r)
				return
			}
			if tc.mismatch != "" {
				require.ErrorIs(t, err, reviews.ErrMismatch)
				assert.ErrorContains(t, err, tc.mismatch)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, r)
			assert.Equal(t, tc.url, r.URL)
			assert.Equal(t, string(tc.state), r.State)
			assert.True(t, r.Verified)
		})
	}
}

// A worktree on the default branch, or on no branch mid-rebase, is looked
// up by the branch recorded for it, never by an empty one.
func TestRefreshOfAWorktreeOffItsBranchLooksTheRecordedBranchUp(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		leave func(c *clone)
	}{
		{name: "on main", leave: func(*clone) {}},
		{name: "detached", leave: func(c *clone) { c.run(c.path, "checkout", "-q", "--detach", "slop-bot/t5/work") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ff := &fakeForge{byURL: map[string]*forge.Review{}, byBranch: map[string]*forge.Review{}}
			f := newEvidenceFixture(t, ff)
			tc.leave(f.clone)
			pr := headed(50, ownPR, "slop-bot/t5/work", f.clone.own)
			ff.byURL[ownPR], ff.byBranch["slop-bot/t5/work"] = pr, pr
			got := f.svc.Refresh(t.Context(), "5")
			require.Len(t, got, 1)
			assert.Equal(t, ownPR, got[0].URL)
			found, _ := ff.calls()
			assert.Equal(t, []string{"slop-bot/t5/work"}, found)
		})
	}
}

// What the forge can't be asked leaves a link as it was, to be judged again.
func TestRecheckKeepsALinkTheForgeCantBeAskedAbout(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byURL: map[string]*forge.Review{}, viewErr: errors.New("gh: rate limited")}
	f := newEvidenceFixture(t, ff)
	ff.byURL[ownPR] = headed(50, ownPR, "slop-bot/t6/work", f.clone.own)
	require.NoError(t, f.store.Put(t.Context(), &state.Review{Ticket: "5", Repo: "app", URL: ownPR, Number: 50, State: "open", Branch: "slop-bot/t6/work"}))
	done, err := f.svc.Recheck(t.Context(), f.store, func(ident.TicketID) bool { return true })
	require.NoError(t, err)
	require.Len(t, done, 1)
	assert.Equal(t, reviews.OutcomeKept, done[0].Outcome)
	left, err := f.store.Unverified(t.Context())
	require.NoError(t, err)
	assert.Len(t, left, 1)
}

// A link made before store ids is never proven by the workflow row: the
// slop-bot of the time reported every link to its ticket's row, so the row
// may name the very link being judged.
func TestRecheckDoesNotTakeTheWorkflowRowAsEvidence(t *testing.T) {
	t.Parallel()
	ff := &fakeForge{byURL: map[string]*forge.Review{}}
	f := newEvidenceFixtureWith(t, ff, fakeWorkflow{pr: otherPR})
	ff.byURL[otherPR] = headed(51, otherPR, "slop-bot/t6/work", f.clone.own)
	require.NoError(t, f.store.Put(t.Context(), &state.Review{Ticket: "5", Repo: "app", URL: otherPR, Number: 51, State: "open", Branch: "slop-bot/t6/work"}))
	done, err := f.svc.Recheck(t.Context(), f.store, func(ident.TicketID) bool { return true })
	require.NoError(t, err)
	require.Len(t, done, 1)
	assert.Equal(t, reviews.OutcomeDropped, done[0].Outcome)

	_, err = f.svc.Check(t.Context(), "5", otherPR)
	require.ErrorIs(t, err, reviews.ErrMismatch, "dropped, the row doesn't link it again")
}

// A review that merges no branch is no ticket's, unless its workflow row
// names it.
func TestABranchlessReviewIsLinkedOnlyWhenTheWorkflowNamesIt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		wf     fakeWorkflow
		linked bool
	}{
		{name: "named", wf: fakeWorkflow{pr: appOther}, linked: true},
		{name: "not named"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ff := &fakeForge{byURL: map[string]*forge.Review{appOther: open(40, appOther, "")}}
			f := newFixtureWith(t, ff, tc.wf, "app")
			r, err := f.svc.Check(t.Context(), "7", appOther)
			if !tc.linked {
				require.ErrorIs(t, err, reviews.ErrMismatch)
				assert.ErrorContains(t, err, "merges no branch")
				return
			}
			require.NoError(t, err)
			require.NotNil(t, r)
		})
	}
}

// A slop-bot from before reported every link it had to the ticket's
// workflow row, another store's PR of the same number included. Such a
// link, unverified or dropped since, isn't the ticket's on the row's word.
func TestTheWorkflowRowIsNoEvidenceForAnUnprovenLink(t *testing.T) {
	t.Parallel()
	other := open(40, appOther, "slop-bot/t8/work")
	f := newFixtureWith(t, &fakeForge{byURL: map[string]*forge.Review{appOther: other}}, fakeWorkflow{pr: appOther}, "app")
	ctx := t.Context()
	link := state.Review{Ticket: "7", Repo: "app", URL: appOther, Number: 40, State: "open", Branch: "slop-bot/t8/work"}
	require.NoError(t, f.store.Put(ctx, &link))

	_, err := f.svc.Check(ctx, "7", appOther)
	require.ErrorIs(t, err, reviews.ErrMismatch, "unverified: judged by its branch, which isn't the ticket's")
	got, err := f.store.ForTicket(ctx, "7")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.False(t, got[0].Verified, "not verified on the row's word")

	_, err = f.store.Drop(ctx, &link, "it merges slop-bot/t8/work")
	require.NoError(t, err)
	_, err = f.svc.Check(ctx, "7", appOther)
	require.ErrorIs(t, err, reviews.ErrMismatch, "dropped: the row doesn't link it again")
	got, err = f.store.ForTicket(ctx, "7")
	require.NoError(t, err)
	assert.Empty(t, got)
}
