package daemon

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// `events --after`, and a watch resuming, from a cursor that pruning has
// passed are told so, with 410, before their stream starts: a stream cut
// later would read as lost, and be resumed from the same cursor for ever.
func TestStreamsFromAPrunedCursorAreGone(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	ctx := context.Background()
	_, err := d.state.Agents.Create(ctx, &state.NewAgent{
		ID: "t1-aaaaaa", Ticket: "1", Harness: "claude-code", Driver: "stream-json",
		Pool: state.PoolNormal, State: state.StateStarting, TokenHash: control.HashToken("unused"),
	})
	require.NoError(t, err)
	for range 2 {
		_, err = d.state.Events.Append(ctx, &state.NewEvent{Type: "x"})
		require.NoError(t, err)
	}
	last, err := d.state.Events.Latest(ctx)
	require.NoError(t, err)
	// The daemon's clock stands still: everything logged is before a cutoff
	// an hour on.
	_, err = d.state.Pruner.Prune(ctx, &state.PruneCutoffs{Events: d.opts.Clock.Now().Add(time.Hour)})
	require.NoError(t, err)

	open := func(route api.Route[api.None, api.Event], after int64, opts ...control.CallOption) error {
		q := control.Query(url.Values{"after": {strconv.FormatInt(after, 10)}})
		s, err := control.OpenStream(ctx, userClient(p), route, nil, append(opts, q)...)
		if err == nil {
			_ = s.Close()
		}
		return err
	}
	err = open(api.EventsRoute, last-1)
	assert.ErrorIs(t, err, state.ErrCursorPruned)
	var apiErr *control.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusGone, apiErr.Status)
	assert.Equal(t, "cursor_pruned", apiErr.Code)
	assert.NoError(t, open(api.EventsRoute, last), "nothing after the last one pruned is missing")

	assert.ErrorIs(t, open(api.WatchRoute, last-1, control.Params("t1-aaaaaa")), state.ErrCursorPruned)
}
