package daemon

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// commented is a GitHub with one pull request, and one comment on it.
type commented struct{ execx.Runner }

func (commented) Run(_ context.Context, c *execx.Command) (*execx.Result, error) {
	out := "[]"
	switch target := c.Args[len(c.Args)-1]; {
	case target == "user":
		out = `{"login": "owner"}`
	case strings.HasPrefix(target, "repos/octo/demo/pulls?"):
		out = `[{"number": 4, "title": "Change", "updated_at": "2026-11-28T09:00:00Z"}]`
	case strings.HasPrefix(target, "repos/octo/demo/issues/comments?"):
		out = `[{"id": 1, "body": "nice", "user": {"login": "ann", "type": "User"}, "created_at": "2026-11-28T09:00:00Z",
			"issue_url": "https://api.github.com/repos/octo/demo/issues/4"}]`
	}
	return &execx.Result{Stdout: out}, nil
}

func TestAWatchedReposCommentIsInTheInbox(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	d.opts.GitHub = commented{}
	d.opts.Config.Repos = []config.Repo{{Name: "demo", Path: t.TempDir(), Project: "octo/demo", WatchGitHub: true}}
	run(t, d, p)
	const note = "On GitHub, octo/demo#4 (Change):\n\n@ann commented\n> nice"
	var seq int64
	for told := false; !told; {
		events, err := d.state.Events.Follow(t.Context(), seq, 100)
		require.NoError(t, err)
		for i := range events {
			seq = events[i].Seq
			told = told || string(events[i].Type) == agents.EventUserTold
		}
	}
	inbox, err := d.state.Messages.Unread(t.Context(), state.UserParty)
	require.NoError(t, err)
	require.Len(t, inbox, 1)
	assert.Equal(t, note, inbox[0].Body)
}
