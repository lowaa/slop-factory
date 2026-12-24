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

func putUnverified(t *testing.T, f *fixture, r state.Review) {
	t.Helper()
	require.NoError(t, f.Reviews.Put(context.Background(), &r))
	require.NoError(t, f.exec(t, "UPDATE reviews SET verified = 0 WHERE ticket_id = ? AND repo = ?", string(r.Ticket), r.Repo))
}

func TestUnverifiedReviewsAreThoseLinkedWithoutEvidence(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	putUnverified(t, f, state.Review{Ticket: "8", Repo: "app", URL: "https://f/app/4", Number: 4, State: "open", Branch: "c"})
	putUnverified(t, f, state.Review{Ticket: "7", Repo: "lib", URL: "https://f/lib/1", Number: 1, State: "open", Branch: "b"})
	require.NoError(t, f.Reviews.Put(ctx, &state.Review{Ticket: "7", Repo: "app", URL: "https://f/app/3", Number: 3, State: "open", Branch: "b", Verified: true}))

	got, err := f.Reviews.Unverified(ctx)
	require.NoError(t, err)
	require.Len(t, got, 2, "a verified link isn't among them")
	assert.Equal(t, "https://f/lib/1", got[0].URL, "by ticket then repo")
	assert.Equal(t, "https://f/app/4", got[1].URL)
	assert.False(t, got[0].Verified)
}

func TestDroppingAReviewKeepsItAmongTheDroppedWithWhy(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	r := state.Review{Ticket: "7", Repo: "app", URL: "https://f/app/3", Number: 3, State: "open", Branch: "other"}
	putUnverified(t, f, r)

	dropped, err := f.Reviews.Drop(ctx, &r, "it merges another ticket's branch")
	require.NoError(t, err)
	assert.True(t, dropped)
	left, err := f.Reviews.ForTicket(ctx, "7")
	require.NoError(t, err)
	assert.Empty(t, left)

	f.clock.Advance(time.Hour)
	putUnverified(t, f, r)
	dropped, err = f.Reviews.Drop(ctx, &r, "still not its branch")
	require.NoError(t, err)
	assert.True(t, dropped)

	got, err := f.Reviews.Dropped(ctx)
	require.NoError(t, err)
	require.Len(t, got, 1, "dropping the same link again updates the record")
	assert.Equal(t, state.Review{Ticket: "7", Repo: "app", URL: "https://f/app/3", Number: 3, Branch: "other"}, got[0].Review)
	assert.Equal(t, "still not its branch", got[0].Why)
	assert.Equal(t, t0.Add(time.Hour), got[0].DroppedAt)
}

// A link verified (or replaced) since it was read is the ticket's now: the
// stale judgement doesn't drop it.
func TestAReviewVerifiedMeanwhileIsNotDropped(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	r := state.Review{Ticket: "7", Repo: "app", URL: "https://f/app/3", Number: 3, State: "open", Branch: "b"}
	putUnverified(t, f, r)
	r.Verified = true
	require.NoError(t, f.Reviews.Put(ctx, &r))

	dropped, err := f.Reviews.Drop(ctx, &r, "judged before it was verified")
	require.NoError(t, err)
	assert.False(t, dropped)
	left, err := f.Reviews.ForTicket(ctx, "7")
	require.NoError(t, err)
	assert.Len(t, left, 1)
	gone, err := f.Reviews.Dropped(ctx)
	require.NoError(t, err)
	assert.Empty(t, gone)
}

// Verify marks only the link it was given, and only while it is unverified:
// one replaced since it was read is left as the replacement made it.
func TestVerifyingAReviewMarksOnlyTheLinkRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	r := state.Review{Ticket: "7", Repo: "app", URL: "https://f/app/3", Number: 3, State: "open", Branch: "b", Head: "h1"}
	putUnverified(t, f, r)

	verified, err := f.Reviews.Verify(ctx, &r)
	require.NoError(t, err)
	assert.True(t, verified)
	got, err := f.Reviews.ForTicket(ctx, "7")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.True(t, got[0].Verified)
	assert.Equal(t, "h1", got[0].Head, "only the mark changes")

	verified, err = f.Reviews.Verify(ctx, &r)
	require.NoError(t, err)
	assert.False(t, verified, "already verified")

	putUnverified(t, f, state.Review{Ticket: "7", Repo: "app", URL: "https://f/app/4", Number: 4, State: "open", Branch: "b"})
	verified, err = f.Reviews.Verify(ctx, &r)
	require.NoError(t, err)
	assert.False(t, verified, "the link was replaced")
	got, err = f.Reviews.ForTicket(ctx, "7")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "https://f/app/4", got[0].URL)
	assert.False(t, got[0].Verified)
}

func TestDroppingReviewsReportsWhatFailed(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	require.NoError(t, f.exec(t, "DROP TABLE dropped_reviews"))
	r := state.Review{Ticket: "7", Repo: "app", URL: "https://f/app/3", Number: 3, State: "open", Branch: "b"}
	putUnverified(t, f, r)

	_, err := f.Reviews.Drop(ctx, &r, "why")
	assert.ErrorContains(t, err, "state: dropping ticket 7's review https://f/app/3")
	left, err := f.Reviews.ForTicket(ctx, "7")
	require.NoError(t, err)
	assert.Len(t, left, 1, "the link is kept when it can't be recorded as dropped")
	_, err = f.Reviews.Dropped(ctx)
	assert.ErrorContains(t, err, "state: reading dropped reviews")

	require.NoError(t, f.exec(t, "DROP TABLE reviews"))
	_, err = f.Reviews.Unverified(ctx)
	assert.ErrorContains(t, err, "state: reading unverified reviews")
	_, err = f.Reviews.Drop(ctx, &r, "why")
	assert.ErrorContains(t, err, "state: dropping")
	_, err = f.Reviews.Verify(ctx, &r)
	assert.ErrorContains(t, err, "state: verifying ticket 7's review https://f/app/3")
}

// An unverified link a newer one replaces stays unproven, kept among the
// dropped, so a workflow row still naming it can't make it the ticket's. A
// verified link replaced is just replaced.
func TestAReplacedUnverifiedLinkStaysUnproven(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	putUnverified(t, f, state.Review{Ticket: "7", Repo: "app", URL: "https://f/app/1", Number: 1, State: "open", Branch: "b"})
	require.NoError(t, f.Reviews.Put(ctx, &state.Review{Ticket: "7", Repo: "app", URL: "https://f/app/2", Number: 2, State: "open", Branch: "c", Verified: true}))
	require.NoError(t, f.Reviews.Put(ctx, &state.Review{Ticket: "7", Repo: "app", URL: "https://f/app/3", Number: 3, State: "open", Branch: "d", Verified: true}))

	got, err := f.Reviews.Unproven(ctx, "7")
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"https://f/app/1": true}, got)
	dropped, err := f.Reviews.Dropped(ctx)
	require.NoError(t, err)
	require.Len(t, dropped, 1)
	assert.Equal(t, "replaced by https://f/app/2 before it was shown to be the ticket's", dropped[0].Why)
	assert.Equal(t, "b", dropped[0].Branch)

	putUnverified(t, f, state.Review{Ticket: "8", Repo: "app", URL: "https://f/app/8", Number: 8, State: "open", Branch: "b"})
	require.NoError(t, f.exec(t, "DROP TABLE dropped_reviews"))
	err = f.Reviews.Put(ctx, &state.Review{Ticket: "8", Repo: "app", URL: "https://f/app/9", Number: 9, State: "open", Branch: "c", Verified: true})
	require.ErrorContains(t, err, "state: recording ticket 8's review in app")
	rows, err := f.Reviews.ForTicket(ctx, "8")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "https://f/app/8", rows[0].URL, "a link that couldn't be kept isn't replaced")

	require.NoError(t, f.exec(t, "DROP TABLE reviews"))
	assert.ErrorContains(t, f.Reviews.Put(ctx, &state.Review{Ticket: "8", Repo: "app", URL: "https://f/app/9"}), "state: recording ticket 8's review")
}

func TestUnprovenReviewsAreTheUnverifiedAndTheDropped(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	require.NoError(t, f.Reviews.Put(ctx, &state.Review{Ticket: "7", Repo: "app", URL: "https://f/app/3", Number: 3, State: "open", Branch: "b", Verified: true}))
	putUnverified(t, f, state.Review{Ticket: "7", Repo: "lib", URL: "https://f/lib/1", Number: 1, State: "open", Branch: "b"})
	gone := state.Review{Ticket: "7", Repo: "web", URL: "https://f/web/2", Number: 2, State: "open", Branch: "b"}
	putUnverified(t, f, gone)
	_, err := f.Reviews.Drop(ctx, &gone, "not its branch")
	require.NoError(t, err)
	putUnverified(t, f, state.Review{Ticket: "8", Repo: "lib", URL: "https://f/lib/9", Number: 9, State: "open", Branch: "b"})

	got, err := f.Reviews.Unproven(ctx, "7")
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"https://f/lib/1": true, "https://f/web/2": true}, got)

	require.NoError(t, f.exec(t, "DROP TABLE dropped_reviews"))
	_, err = f.Reviews.Unproven(ctx, "7")
	assert.ErrorContains(t, err, "state: reading ticket 7's unproven reviews")
}
