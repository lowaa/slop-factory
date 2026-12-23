package state_test

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
)

func TestGitHubWatchesTellEachItemOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	w := f.GitHubWatches
	for _, project := range []string{"o/app", "o/lib"} {
		from, err := w.Since(ctx, state.GitHubWatch{Repo: "r-" + project, Project: project}, t0)
		require.NoError(t, err)
		assert.True(t, from.Since.Equal(t0))
		assert.True(t, from.Widened.Equal(t0))
	}
	news := func(keys ...string) []state.GitHubNews {
		n := state.GitHubNews{Note: func(fresh []state.GitHubItem) *state.GitHubNote {
			out := "new:"
			for _, item := range fresh {
				out += " " + item.Key
			}
			return &state.GitHubNote{Body: out, QuotesStrangers: len(fresh) > 1}
		}}
		for _, key := range keys {
			n.Items = append(n.Items, state.GitHubItem{Key: key, Written: t0.Add(time.Minute)})
		}
		return []state.GitHubNews{n}
	}
	tell := func(project string, since time.Time, keys ...string) []string {
		told, err := w.Tell(ctx, &state.GitHubLook{Project: project, News: news(keys...), Since: since})
		require.NoError(t, err)
		return told
	}
	assert.Equal(t, []string{"new: a b"}, tell("o/app", t0, "a", "b"))
	assert.Equal(t, []string{"new: c"}, tell("o/app", t0, "a", "b", "c"))
	assert.Empty(t, tell("o/app", t0, "a"))
	assert.Equal(t, []string{"new: a"}, tell("o/lib", t0, "a"), "each project has its own")

	assert.Empty(t, tell("o/app", t0.Add(time.Hour)))
	from, err := w.Since(ctx, state.GitHubWatch{Repo: "r-" + "o/app", Project: "o/app"}, t0.Add(2*time.Hour))
	require.NoError(t, err)
	assert.True(t, from.Since.Equal(t0.Add(time.Hour)), "it goes on from where it was")
	assert.True(t, from.Widened.Equal(t0), "and was widened when it began")
	assert.Equal(t, []string{"new: a"}, tell("o/app", t0.Add(time.Hour), "a"), "what is older than since is let go of")

	require.NoError(t, w.Keep(ctx, []state.GitHubWatch{{Repo: "r-o/lib"}}))
	from, err = w.Since(ctx, state.GitHubWatch{Repo: "r-" + "o/app", Project: "o/app"}, t0.Add(3*time.Hour))
	require.NoError(t, err)
	assert.True(t, from.Since.Equal(t0.Add(3*time.Hour)), "afresh")
	assert.Empty(t, tell("o/lib", t0, "a"), "the other is as it was")
	require.NoError(t, w.Keep(ctx, nil))
	assert.Equal(t, []string{"new: a"}, func() []string {
		_, err := w.Since(ctx, state.GitHubWatch{Repo: "r-" + "o/lib", Project: "o/lib"}, t0)
		require.NoError(t, err)
		return tell("o/lib", t0, "a")
	}())

	inbox, err := f.Messages.Unread(ctx, state.UserParty)
	require.NoError(t, err)
	assert.Len(t, inbox, 5)
	for _, m := range inbox {
		assert.Equal(t, m.Body == "new: a b", m.QuotesStrangers, "the note's own say, kept: %s", m.Body)
	}
}

// A watch that can't be read or kept says so: taken for a new one, it would
// lose what was written since.
func TestGitHubWatchesReportAFailingStore(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w := f.GitHubWatches
	watch := state.GitHubWatch{Repo: "app", Project: "o/app"}
	_, err := w.Since(ctx, watch, t0)
	require.ErrorContains(t, err, "reading the watch of o/app")
	require.ErrorContains(t, w.Keep(ctx, []state.GitHubWatch{watch}), "forgetting GitHub watches")
	_, err = w.Tell(ctx, &state.GitHubLook{Project: "o/app", Since: t0})
	require.ErrorContains(t, err, "telling the user of o/app")
	_, err = w.Heads(ctx, "o/app")
	require.ErrorContains(t, err, "heads of o/app")

	// What isn't watched has nowhere to be recorded, so it isn't told.
	_, err = w.Tell(t.Context(), &state.GitHubLook{Project: "o/gone", Since: t0, News: []state.GitHubNews{{
		Items: []state.GitHubItem{{Key: "comment:1", Written: t0}}, Note: func([]state.GitHubItem) *state.GitHubNote { return &state.GitHubNote{Body: "news"} },
	}}})
	require.Error(t, err)
	inbox, err := f.Messages.Unread(t.Context(), state.UserParty)
	require.NoError(t, err)
	assert.Empty(t, inbox)
}

func TestGitHubWatchesKeepHeadsAndLinks(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	w := f.GitHubWatches
	watch := state.GitHubWatch{Repo: "app", Project: "o/app"}
	_, err := w.Since(ctx, watch, t0)
	require.NoError(t, err)
	heads, err := w.Heads(ctx, "o/app")
	require.NoError(t, err)
	assert.Empty(t, heads)

	links := []state.MessageLink{{Label: "o/app#4", URL: "https://github.com/o/app/pull/4"}}
	_, err = w.Tell(ctx, &state.GitHubLook{Project: "o/app", Since: t0, Heads: map[int]string{4: "aaa", 5: "bbb"}, News: []state.GitHubNews{{
		Items: []state.GitHubItem{{Key: "head:4:aaa", Written: t0}},
		Note:  func([]state.GitHubItem) *state.GitHubNote { return &state.GitHubNote{Body: "news", Links: links} },
	}}})
	require.NoError(t, err)
	heads, err = w.Heads(ctx, "o/app")
	require.NoError(t, err)
	assert.Equal(t, map[int]string{4: "aaa", 5: "bbb"}, heads)
	inbox, err := f.Messages.Unread(ctx, state.UserParty)
	require.NoError(t, err)
	require.Len(t, inbox, 1)
	assert.Equal(t, links, inbox[0].Links)

	_, err = w.Tell(ctx, &state.GitHubLook{Project: "o/app", Since: t0, Heads: map[int]string{5: "ccc"}})
	require.NoError(t, err)
	heads, err = w.Heads(ctx, "o/app")
	require.NoError(t, err)
	assert.Equal(t, map[int]string{5: "ccc"}, heads, "a closed one is let go of")

	require.NoError(t, w.Keep(ctx, nil))
	heads, err = w.Heads(ctx, "o/app")
	require.NoError(t, err)
	assert.Empty(t, heads, "an unwatched project's go with it")
}

// A watch made before the new kinds were told of is widened on its next
// look, not back to when it began.
func TestAnOlderGitHubWatchIsWidenedOnItsNextLook(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	watch := state.GitHubWatch{Repo: "app", Project: "o/app"}
	_, err := f.GitHubWatches.Since(ctx, watch, t0)
	require.NoError(t, err)
	require.NoError(t, sqlitextest.Exec(t, f.db, "UPDATE github_watches SET widened = 0"))
	from, err := f.GitHubWatches.Since(ctx, watch, t0.Add(time.Hour))
	require.NoError(t, err)
	assert.True(t, from.Since.Equal(t0))
	assert.True(t, from.Widened.Equal(t0.Add(time.Hour)))
	from, err = f.GitHubWatches.Since(ctx, watch, t0.Add(2*time.Hour))
	require.NoError(t, err)
	assert.True(t, from.Widened.Equal(t0.Add(time.Hour)), "once")
}

func TestHowAGitHubRepoIsHeardIsKept(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state.db")
	heard, err := state.ReadGitHubHeard(ctx, path)
	require.NoError(t, err)
	assert.Empty(t, heard, "no database yet")

	st, err := state.Open(ctx, &state.Options{Path: path, Clock: clock.NewFake(t0), Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	watch := state.GitHubWatch{Repo: "app", Project: "o/app"}
	from, err := st.GitHubWatches.Since(ctx, watch, t0)
	require.NoError(t, err)
	assert.Zero(t, from.Heard, "never")
	require.NoError(t, st.GitHubWatches.Heard(ctx, "o/app", &state.GitHubHeard{Delivered: t0}))
	from, err = st.GitHubWatches.Since(ctx, watch, t0.Add(time.Hour))
	require.NoError(t, err)
	assert.True(t, from.Heard.Delivered.Equal(t0))
	assert.True(t, from.Heard.Missed.IsZero())

	heard, err = state.ReadGitHubHeard(ctx, path)
	require.NoError(t, err)
	assert.Equal(t, map[string]state.GitHubHeard{"app": from.Heard}, heard)
	require.NoError(t, st.Close())
	require.ErrorContains(t, st.GitHubWatches.Heard(ctx, "o/app", &from.Heard), "keeping how o/app is heard")

	require.NoError(t, os.WriteFile(path, []byte("not a database, though long enough to be read as one"), 0o600))
	_, err = state.ReadGitHubHeard(ctx, path)
	require.ErrorContains(t, err, "reading how GitHub repos are heard")
}

// A watch note from before the mark quotes words nobody weighed: after the
// upgrade it counts as quoting strangers, and nothing else does.
func TestOlderWatchNotesAreTakenToQuoteStrangers(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := t.TempDir() + "/state.db"
	db, err := sqlitex.Open(ctx, &sqlitex.Options{Path: path, Migrations: migrationsUpTo(t, 33), Logger: discardLogger()})
	require.NoError(t, err)
	for _, body := range []string{
		"On GitHub, pull request o/app#4 (Change): https://github.com/o/app/pull/4\n\n@ann commented\n> nice",
		"On GitHub, o/app#4 (Change):\n\n@cat approved it",
		"On GitHub, o/app#5 (Other):\n\n@bob commented on main.go\n> hm\n> ok",
	} {
		require.NoError(t, sqlitextest.Exec(t, db, `INSERT INTO messages (sender, recipient, kind, body, created_at, status)
			VALUES ('user', 'user', 'system', ?, 0, 'queued')`, body))
	}
	require.NoError(t, sqlitextest.Exec(t, db, `INSERT INTO messages (sender, recipient, kind, body, created_at, status)
		VALUES ('a1', 'user', 'tell', ?, 0, 'queued')`, "On GitHub, o/app#4:\n> an agent's"))
	require.NoError(t, db.Close())
	now, err := state.Open(ctx, &state.Options{Path: path, Clock: newFakeClock(), Logger: discardLogger()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = now.Close() })
	inbox, err := now.Messages.Unread(ctx, state.UserParty)
	require.NoError(t, err)
	require.Len(t, inbox, 4)
	for i, want := range []bool{true, false, true, false} {
		assert.Equal(t, want, inbox[i].QuotesStrangers, inbox[i].Body)
	}
}
