package doctor_test

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/doctor"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

func TestHowEachWatchedRepoIsHeard(t *testing.T) {
	t.Parallel()
	const group = "github watch"
	f := newFixture(t, "linux")
	repos := "repos:\n"
	for _, name := range []string{"unread", "new", "works", "stopped"} {
		repos += "  - {name: " + name + ", path: " + f.repo(name) + ", project: o/" + name + ", watch_github: true}\n"
	}
	repos += "  - {name: other, path: " + f.repo("other") + "}\n"

	f.config(repos)
	assert.Equal(t, "polled every 3 minutes", f.result(f.run(), group, "works").Detail, "without a webhook")

	db := f.opts.Paths.StateDB()
	require.NoError(t, os.MkdirAll(filepath.Dir(db), 0o700))
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.Local)
	st, err := state.Open(t.Context(), &state.Options{Path: db, Clock: clock.NewFake(now), Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	for name, heard := range map[string]state.GitHubHeard{
		"new": {}, "works": {Delivered: now, Missed: now.Add(-time.Hour)}, "stopped": {Delivered: now, Missed: now.Add(time.Hour)},
	} {
		_, err := st.GitHubWatches.Since(t.Context(), state.GitHubWatch{Repo: name, Project: "o/" + name}, now)
		require.NoError(t, err)
		require.NoError(t, st.GitHubWatches.Heard(t.Context(), "o/"+name, &heard))
	}
	require.NoError(t, st.Close())

	f.config(repos + "web: {enabled: true, github_webhook_secret: s}\n")
	r := f.run()
	assert.Equal(t, "polled every 3 minutes: no webhook delivery has come", f.result(r, group, "new").Detail)
	assert.Contains(t, f.result(r, group, "unread").Detail, "not read yet, or read under another repo")
	works := f.result(r, group, "works")
	assert.Equal(t, doctor.Pass, works.Level)
	assert.Equal(t, "by webhook, last delivery 2026-12-23 12:00; also polled every 30 minutes", works.Detail)
	stopped := f.result(r, group, "stopped")
	assert.Equal(t, doctor.Warn, stopped.Level)
	assert.Contains(t, stopped.Detail, "(2026-12-23 13:00); its last delivery came 2026-12-23 12:00")
	for _, res := range r.Results {
		assert.False(t, res.Group == group && res.Name == "other", "it isn't watched")
	}

	require.NoError(t, os.WriteFile(db, []byte("not a database, though long enough to be read as one"), 0o600))
	assert.Equal(t, doctor.Warn, f.result(f.run(), group, "webhook").Level)
}
