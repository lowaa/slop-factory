package reviews_test

import (
	"context"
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
	c := newClone(t)
	st := state.New(sqlitextest.Open(t, state.Migrations()), clock.NewFake(t0))
	t.Cleanup(func() { _ = st.Close() })
	agent := &state.Agent{ID: "t5-a", Ticket: "5", Worktrees: []state.Worktree{{Repo: "app", Path: c.path, Branch: "slop-bot/t5/work"}}}
	svc := reviews.New(&reviews.Options{
		Store: st.Reviews, Agents: fakeAgents{agent}, Names: legacyNames, Git: c.git, Forges: fakeForges{ff},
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
