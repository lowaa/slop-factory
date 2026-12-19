package daemon

import (
	"context"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/artifact"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

func TestConcurrentArtifactRevisionsAcrossSocket(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	d.opts.Config.Artifacts.TotalBytes = 8
	run(t, d, p)
	token, err := control.NewToken()
	require.NoError(t, err)
	ctx := t.Context()
	_, err = d.state.Agents.Create(ctx, &state.NewAgent{ID: "t1-aaaaaa", Ticket: "1", Harness: "claude-code", Driver: "stream-json", Pool: state.PoolNormal, State: state.StateStarting, TokenHash: control.HashToken(token)})
	require.NoError(t, err)
	c := agentClient(p, token)
	add := func(ctx context.Context, q url.Values, body string) error {
		_, err := control.Call(ctx, c, api.ArtifactAddRoute, &api.Upload{Body: strings.NewReader(body)}, control.Query(q))
		return err
	}
	for _, key := range []string{"ticket", "agent", "file", "path"} {
		assert.ErrorIs(t, add(ctx, url.Values{"title": {"a"}, "size": {"0"}, key: {"2"}}, ""), control.ErrBadRequest)
	}
	assert.ErrorIs(t, add(ctx, url.Values{"title": {"a"}}, ""), control.ErrBadRequest)
	assert.ErrorIs(t, add(ctx, url.Values{"title": {"a"}, "size": {"8"}}, "short"), artifact.ErrInvalid)
	assert.ErrorIs(t, add(ctx, url.Values{"title": {"a"}, "size": {"1"}}, "long"), artifact.ErrInvalid)
	q := url.Values{"title": {"a"}, "size": {"1"}}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { assert.NoError(t, add(ctx, q, "a")) })
	}
	wg.Wait()
	assert.ErrorIs(t, add(ctx, q, "a"), artifact.ErrQuota)
	list, err := control.Call(ctx, c, api.ArtifactListRoute, nil, control.Query(url.Values{"ticket": {"1"}}))
	require.NoError(t, err)
	require.Len(t, *list, 8)
	ids := map[string]bool{}
	for i, row := range *list {
		assert.False(t, ids[row.ID])
		ids[row.ID] = true
		assert.Equal(t, (*list)[0].ID, row.Series)
		assert.Equal(t, int64(i+1), row.Revision)
		assert.Equal(t, "t1-aaaaaa", row.Agent)
	}
}
