package state_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

func TestGitHubWatchesTellEachItemOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	w := f.GitHubWatches
	for _, project := range []string{"o/app", "o/lib"} {
		since, err := w.Since(ctx, state.GitHubWatch{Repo: "r-" + project, Project: project}, t0)
		require.NoError(t, err)
		assert.True(t, since.Equal(t0))
	}
	news := func(keys ...string) []state.GitHubNews {
		n := state.GitHubNews{Body: func(fresh []state.GitHubItem) string {
			out := "new:"
			for _, item := range fresh {
				out += " " + item.Key
			}
			return out
		}}
		for _, key := range keys {
			n.Items = append(n.Items, state.GitHubItem{Key: key, Written: t0.Add(time.Minute)})
		}
		return []state.GitHubNews{n}
	}
	tell := func(project string, since time.Time, keys ...string) []string {
		told, err := w.Tell(ctx, project, news(keys...), since)
		require.NoError(t, err)
		return told
	}
	assert.Equal(t, []string{"new: a b"}, tell("o/app", t0, "a", "b"))
	assert.Equal(t, []string{"new: c"}, tell("o/app", t0, "a", "b", "c"))
	assert.Empty(t, tell("o/app", t0, "a"))
	assert.Equal(t, []string{"new: a"}, tell("o/lib", t0, "a"), "each project has its own")

	assert.Empty(t, tell("o/app", t0.Add(time.Hour)))
	since, err := w.Since(ctx, state.GitHubWatch{Repo: "r-" + "o/app", Project: "o/app"}, t0.Add(2*time.Hour))
	require.NoError(t, err)
	assert.True(t, since.Equal(t0.Add(time.Hour)), "it goes on from where it was")
	assert.Equal(t, []string{"new: a"}, tell("o/app", t0.Add(time.Hour), "a"), "what is older than since is let go of")

	require.NoError(t, w.Keep(ctx, []state.GitHubWatch{{Repo: "r-o/lib"}}))
	since, err = w.Since(ctx, state.GitHubWatch{Repo: "r-" + "o/app", Project: "o/app"}, t0.Add(3*time.Hour))
	require.NoError(t, err)
	assert.True(t, since.Equal(t0.Add(3*time.Hour)), "afresh")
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
}
