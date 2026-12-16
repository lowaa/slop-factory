package state_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

func TestReviewsAreOnePerTicketAndRepo(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	put := func(r state.Review) {
		t.Helper()
		require.NoError(t, f.Reviews.Put(ctx, &r))
	}
	put(state.Review{Ticket: "7", Repo: "lib", URL: "https://f/lib/1", Number: 1, State: "open", Branch: "b"})
	put(state.Review{Ticket: "7", Repo: "app", URL: "https://f/app/3", Number: 3, State: "open", Branch: "b"})
	put(state.Review{Ticket: "8", Repo: "app", URL: "https://f/app/4", Number: 4, State: "closed", Branch: "c"})
	f.clock.Advance(time.Minute)
	put(state.Review{Ticket: "7", Repo: "app", URL: "https://f/app/5", Number: 5, State: "merged", Branch: "b2"})

	got, err := f.Reviews.ForTicket(ctx, "7")
	require.NoError(t, err)
	assert.Equal(t, []state.Review{
		{Ticket: "7", Repo: "app", URL: "https://f/app/5", Number: 5, State: "merged", Branch: "b2", CheckedAt: t0.Add(time.Minute)},
		{Ticket: "7", Repo: "lib", URL: "https://f/lib/1", Number: 1, State: "open", Branch: "b", CheckedAt: t0},
	}, got, "the second of a repo replaces the first, and they come in repo order")

	byTicket, err := f.Reviews.ForTickets(ctx, []ident.TicketID{"7", "8", "9"})
	require.NoError(t, err)
	assert.Len(t, byTicket["7"], 2)
	assert.Equal(t, 4, byTicket["8"][0].Number)
	assert.NotContains(t, byTicket, ident.TicketID("9"))

	none, err := f.Reviews.ForTickets(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, none)
}

// The table refuses what no forge reports, rather than keep a review no
// view can show.
func TestReviewsRefuseWhatNoForgeReports(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	for name, r := range map[string]state.Review{
		"no ticket": {Repo: "a", URL: "u", Number: 1, State: "open"},
		"no repo":   {Ticket: "1", URL: "u", Number: 1, State: "open"},
		"no url":    {Ticket: "1", Repo: "a", Number: 1, State: "open"},
		"no number": {Ticket: "1", Repo: "a", URL: "u", State: "open"},
		"a state":   {Ticket: "1", Repo: "a", URL: "u", Number: 1, State: "draft"},
	} {
		assert.Error(t, f.Reviews.Put(ctx, &r), name)
	}
}
