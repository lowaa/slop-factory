package daemon

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// A ticket's stored reviews are on every read a person or the orchestrator
// makes of it: status, ticket show and ticket list.
func TestTheReadsCarryTheTicketsStoredReviews(t *testing.T) {
	t.Parallel()
	s := startAgentDaemon(t)
	ctx := context.Background()
	url := "https://forge.example/o/app/pull/34"
	require.NoError(t, s.d.state.Reviews.Put(ctx, &state.Review{
		Ticket: ident.TicketID(s.ticket), Repo: "app", URL: url, Number: 34, State: "open", Branch: "slop-bot/t1/work",
	}))
	want := []api.Review{{Repo: "app", URL: url, Number: 34, State: "open", Branch: "slop-bot/t1/work"}}
	drop := func(rs []api.Review) []api.Review {
		for i := range rs {
			assert.False(t, rs[i].CheckedAt.IsZero())
			rs[i].CheckedAt = want[0].CheckedAt
		}
		return rs
	}

	status, err := control.Call(ctx, s.user, api.StatusRoute, nil)
	require.NoError(t, err)
	require.Len(t, status.Agents, 1)
	assert.Equal(t, want, drop(status.Agents[0].Reviews))

	shown, err := control.Call(ctx, s.user, api.GetTicketRoute, nil, control.Params(s.ticket))
	require.NoError(t, err)
	assert.Equal(t, want, drop(shown.Reviews))
	assert.NotNil(t, shown.Blockers, "the rest of the ticket is still there")

	listed, err := control.Call(ctx, s.user, api.ListTicketsRoute, nil)
	require.NoError(t, err)
	i := slices.IndexFunc(*listed, func(tk api.Ticket) bool { return tk.ID == s.ticket })
	require.GreaterOrEqual(t, i, 0)
	assert.Equal(t, want, drop((*listed)[i].Reviews))

	// Its agent has no worktrees, so no forge to ask: the refresh keeps
	// what is stored.
	refreshed, err := control.Call(ctx, s.user, api.RefreshReviewsRoute, nil, control.Params(s.ticket))
	require.NoError(t, err)
	assert.Equal(t, want, drop(*refreshed))
	_, err = control.Call(ctx, s.user, api.RefreshReviewsRoute, nil, control.Params("999"))
	assert.Equal(t, http.StatusNotFound, errStatus(t, err))
}
