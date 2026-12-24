package state_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
)

func TestReviewNoticesBelongToOneWaitAndSurviveDeliveryFailure(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a", "1")
	watches := func() []state.ReviewWatch {
		t.Helper()
		ws, err := f.Agents.WaitingReviews(ctx)
		require.NoError(t, err)
		return ws
	}
	notify := func(w *state.ReviewWatch, want bool) {
		t.Helper()
		queued, err := f.Messages.NotifyReview(ctx, w, "review merged")
		require.NoError(t, err)
		require.Equal(t, want, queued)
	}
	require.NoError(t, f.Agents.WatchReviews(ctx, "a", []string{"one", "two", "one"}))
	require.Empty(t, watches())
	f.setState(t, "a", state.StateWaitingMerge)
	old := watches()
	require.Len(t, old, 2)
	require.Equal(t, "two", old[1].URL)
	require.NoError(t, f.Agents.WatchReviews(ctx, "a", []string{"one"}))
	notify(&old[0], false)
	ws := watches()
	require.Len(t, ws, 1)
	require.Equal(t, state.ReviewWatch{ID: ws[0].ID, Agent: "a", Ticket: "1", URL: "one"}, ws[0])
	require.NoError(t, f.exec(t, "CREATE TRIGGER fail_notice BEFORE INSERT ON messages BEGIN SELECT RAISE(ABORT, 'full'); END"))
	queued, err := f.Messages.NotifyReview(ctx, &ws[0], "review merged")
	require.ErrorContains(t, err, "full")
	require.False(t, queued)
	require.NoError(t, f.exec(t, "DROP TRIGGER fail_notice"))
	require.Equal(t, ws, watches())
	notify(&ws[0], true)
	notify(&ws[0], false)
	require.Empty(t, watches())
	pending, err := f.Messages.Pending(ctx, "a")
	require.NoError(t, err)
	require.Len(t, pending, 1)
	require.Equal(t, state.KindSystem, pending[0].Kind)
	require.Equal(t, "review merged", pending[0].Body)
	require.NoError(t, f.Agents.WatchReviews(ctx, "a", []string{"two"}))
	last := watches()
	f.setState(t, "a", state.StateDone)
	notify(&last[0], false)
	require.Empty(t, watches())
}

func TestReviewWatchesMigrateExistingWaiters(t *testing.T) {
	t.Parallel()
	path := t.TempDir() + "/state.db"
	ctx := context.Background()
	db, err := sqlitex.Open(ctx, &sqlitex.Options{Path: path, Migrations: migrationsUpTo(t, 16), Logger: discardLogger()})
	require.NoError(t, err)
	clk := newFakeClock()
	old := state.New(db, clk)
	f := &fixture{State: old, db: db, clock: clk}
	insertOldAgent(t, db, "a", "1")
	insertOldAgent(t, db, "b", "2")
	// As the slop-bot of the time wrote them: today's Reviews.Put writes
	// columns this schema doesn't have yet.
	put := func(r *state.Review) {
		t.Helper()
		require.NoError(t, sqlitextest.Exec(t, db, `INSERT INTO reviews (ticket_id, repo, url, number, state, branch, checked_at)
			VALUES (?, ?, ?, ?, ?, '', ?) ON CONFLICT (ticket_id, repo) DO UPDATE SET url = excluded.url, number = excluded.number,
			state = excluded.state, checked_at = excluded.checked_at`,
			string(r.Ticket), r.Repo, r.URL, r.Number, r.State, clk.Now().UnixMilli()))
	}
	put(&state.Review{Ticket: "1", Repo: "app", URL: "first", Number: 1, State: "open"})
	put(&state.Review{Ticket: "1", Repo: "old", URL: "old", Number: 2, State: "closed"})
	put(&state.Review{Ticket: "2", Repo: "app", URL: "other", Number: 3, State: "open"})
	clk.Advance(time.Minute)
	f.setState(t, "a", state.StateWaitingMerge)
	put(&state.Review{Ticket: "1", Repo: "lib", URL: "second", Number: 4, State: "merged"})
	require.NoError(t, db.Close())
	now, err := state.Open(ctx, &state.Options{Path: path, Clock: clk, Logger: discardLogger()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = now.Close() })
	watches, err := now.Agents.WaitingReviews(ctx)
	require.NoError(t, err)
	require.Len(t, watches, 2)
	require.ElementsMatch(t, []string{"first", "second"}, []string{watches[0].URL, watches[1].URL})
}

func TestReviewWatchWriteFailuresLeaveThePreviousWaitIntact(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a", "1")
	f.setState(t, "a", state.StateWaitingMerge)
	require.NoError(t, f.Agents.WatchReviews(ctx, "a", []string{"original"}))
	before, err := f.Agents.WaitingReviews(ctx)
	require.NoError(t, err)
	require.Len(t, before, 1)

	// Failure on the second insert rolls back both the first insert and the delete.
	require.ErrorContains(t, f.Agents.WatchReviews(ctx, "a", []string{"first", ""}), "watching a review")
	require.NoError(t, f.exec(t, "CREATE TRIGGER refuse_delete BEFORE DELETE ON review_watches BEGIN SELECT RAISE(ABORT, 'busy'); END"))
	require.ErrorContains(t, f.Agents.WatchReviews(ctx, "a", nil), "clearing review watches")
	queued, err := f.Messages.NotifyReview(ctx, &before[0], "merged")
	require.ErrorContains(t, err, "consuming review watch")
	require.False(t, queued)
	require.Zero(t, f.count(t, "messages"))
	after, err := f.Agents.WaitingReviews(ctx)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestReviewWatchReadFailureIsReported(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := f.Agents.WaitingReviews(ctx)
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorContains(t, err, "listing reviews awaiting merge")
}
