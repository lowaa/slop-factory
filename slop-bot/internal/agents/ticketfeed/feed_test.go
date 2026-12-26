package ticketfeed_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/ticketfeed"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var errAway = errors.New("the backend is away")

// failure is one call of Failed.
type failure struct {
	id      ident.TicketID
	err     error
	retryIn time.Duration
}

// world is everything a Feed reaches: it returns what a test gives it, and
// records in did, in order, what it was asked.
type world struct {
	*ticketfeed.Feed
	t        *testing.T
	clk      *clock.Fake
	logs     bytes.Buffer
	syncErr  map[ident.TicketID]error
	saveErr  error
	ackErr   error
	did      []string
	failures []failure
}

func (w *world) Set(_ context.Context, key, value string) error {
	w.did = append(w.did, "save "+key+"="+value)
	return w.saveErr
}

func (w *world) Handled(_ context.Context, upTo tickets.Cursor) error {
	w.did = append(w.did, "ack "+string(upTo))
	return w.ackErr
}

func newWorld(t *testing.T, tune ...func(*ticketfeed.Deps)) *world {
	w := &world{t: t, clk: clock.NewFake(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)), syncErr: map[ident.TicketID]error{}}
	d := &ticketfeed.Deps{
		Clock: w.clk, Cursors: w, Key: "feed", Server: w,
		Logger: slog.New(slog.NewTextHandler(&w.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Sync: func(_ context.Context, id ident.TicketID) error {
			w.did = append(w.did, "sync "+string(id))
			return w.syncErr[id]
		},
		Synced: func(context.Context) { w.did = append(w.did, "synced") },
		Failed: func(_ context.Context, id ident.TicketID, err error, retryIn time.Duration) {
			w.did = append(w.did, "failed "+string(id))
			w.failures = append(w.failures, failure{id, err, retryIn})
		},
	}
	for _, f := range tune {
		f(d)
	}
	w.Feed = ticketfeed.New(d)
	return w
}

// took is what the feed asked for since the last call, in order.
func (w *world) took() []string {
	did := w.did
	w.did = nil
	return did
}

// event brings id's event at cursor, and syncs.
func (w *world) event(id ident.TicketID, cursor tickets.Cursor) []string {
	w.Add(tickets.TicketEvent{Ticket: id, Cursor: cursor})
	w.SyncPending(w.t.Context())
	return w.took()
}

// retryDue reports whether the retry timer has fired, taking it if so.
func (w *world) retryDue() bool {
	select {
	case <-w.Retry():
		return true
	default:
		return false
	}
}

func TestACursorIsSavedOnceItsTicketIsSynced(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	assert.Equal(t, []string{"sync 1", "synced", "save feed=5"}, w.event("1", "5"))

	w.SyncPending(t.Context())
	assert.Equal(t, []string{"synced"}, w.took(), "nothing left to sync or save")
}

func TestATicketWantedWithoutAnEventIsSyncedAndSavesNoCursor(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.Want("1")
	w.SyncPending(t.Context())
	assert.Equal(t, []string{"sync 1", "synced"}, w.took())
}

// An event is never lost: while any ticket's sync has failed no cursor is
// saved, not even for later events that got through.
func TestNoCursorIsSavedWhileASyncIsFailed(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.syncErr["1"] = errAway
	assert.Equal(t, []string{"sync 1", "synced", "failed 1"}, w.event("1", "5"))
	assert.Equal(t, []string{"sync 2", "synced"}, w.event("2", "6"), "another's event neither saves nor retries it early")

	delete(w.syncErr, "1")
	w.clk.Advance(ticketfeed.RetryFirst)
	assert.True(t, w.retryDue())
	w.RetryFailed(t.Context())
	assert.Equal(t, []string{"sync 1", "synced", "save feed=6"}, w.took())
	assert.Nil(t, w.Retry(), "nothing waits for a retry")
}

// Its own event, or a Want, retries a failed ticket at once.
func TestAFailedTicketsOwnEventRetriesIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.syncErr["1"] = errAway
	w.event("1", "5")
	delete(w.syncErr, "1")
	assert.Equal(t, []string{"sync 1", "synced", "save feed=6"}, w.event("1", "6"))
	assert.Nil(t, w.Retry())
}

func TestAFailedSyncIsRetriedWithABackoffThatDoublesToItsCap(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.syncErr["1"] = errAway
	w.event("1", "5")
	want := []time.Duration{1, 2, 4, 8, 16, 32, 60, 60}
	for i, secs := range want {
		in := secs * time.Second
		assert.Equal(t, failure{"1", errAway, in}, w.failures[i])
		w.clk.Advance(in - 1)
		assert.False(t, w.retryDue(), "%v: not yet", in)
		w.clk.Advance(1)
		assert.True(t, w.retryDue(), "%v: due", in)
		w.RetryFailed(t.Context())
	}
	assert.Contains(t, w.logs.String(), "keeping an agent in step with its ticket")

	delete(w.syncErr, "1")
	w.event("1", "6")
	w.syncErr["1"] = errAway
	w.event("1", "7")
	assert.Equal(t, ticketfeed.RetryFirst, w.failures[len(w.failures)-1].retryIn, "a success starts the backoff over")
}

// A second ticket failing while a retry is armed joins it, rather than
// putting it off.
func TestAnotherFailureLeavesTheArmedRetryStanding(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.syncErr["1"], w.syncErr["2"] = errAway, errAway
	w.event("1", "5")
	w.clk.Advance(ticketfeed.RetryFirst / 2)
	w.event("2", "6")
	assert.Equal(t, failure{"2", errAway, ticketfeed.RetryFirst}, w.failures[1])
	w.clk.Advance(ticketfeed.RetryFirst / 2)
	assert.True(t, w.retryDue())
	w.RetryFailed(t.Context())
	did := w.took()
	assert.ElementsMatch(t, []string{"sync 1", "sync 2"}, did[:2])
}

// An unreachable system is said once, elsewhere, not for every ticket; the
// sync is retried all the same.
func TestAnUnreachableSystemIsRetriedWithoutAWord(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.syncErr["1"] = fmt.Errorf("%w: refused", tickets.ErrUnreachable)
	assert.Equal(t, []string{"sync 1", "synced"}, w.event("1", "5"))
	assert.Empty(t, w.logs.String())
	w.clk.Advance(ticketfeed.RetryFirst)
	assert.True(t, w.retryDue())
}

// Stopping fails the syncs under way: they aren't failures to tell of or
// retry, and the cursor stays where it was for the next start.
func TestAStopMidPassSavesNothingAndArmsNoRetry(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.syncErr["1"] = context.Canceled
	ctx, stop := context.WithCancel(t.Context())
	stop()
	w.Add(tickets.TicketEvent{Ticket: "1", Cursor: "5"})
	w.SyncPending(ctx)
	assert.Equal(t, []string{"sync 1", "synced"}, w.took())
	assert.Nil(t, w.Retry())
}

func TestACursorThatCouldntBeSavedIsSavedByTheNextPass(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.saveErr = errAway
	w.event("1", "5")
	assert.Contains(t, w.logs.String(), "saving the ticket feed cursor")
	w.Ack(t.Context())
	assert.Empty(t, w.took(), "unsaved, it isn't acknowledged")

	w.saveErr = nil
	w.SyncPending(t.Context())
	assert.Equal(t, []string{"synced", "save feed=5"}, w.took())
}

// What the feed has ready is each ticket once however many events it had,
// and the cursor to save is the last one's.
func TestADrainIsOneSyncPerTicketAndTheLastCursor(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	events := make(chan tickets.TicketEvent, 8)
	for i, id := range []ident.TicketID{"1", "2", "1", "1", "3"} {
		events <- tickets.TicketEvent{Ticket: id, Cursor: tickets.Cursor(fmt.Sprint(i))}
	}
	var seen []ident.TicketID
	assert.True(t, w.Drain(events, func(ev tickets.TicketEvent) { seen = append(seen, ev.Ticket) }), "still open")
	assert.Equal(t, []ident.TicketID{"1", "2", "1", "1", "3"}, seen)
	w.SyncPending(t.Context())
	did := w.took()
	slices.Sort(did[:3])
	assert.Equal(t, []string{"sync 1", "sync 2", "sync 3", "synced", "save feed=4"}, did)
}

func TestADrainSaysAFeedIsClosedAndTakesOnlySoMuchOfABusyOne(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ignore := func(tickets.TicketEvent) {}
	closed := make(chan tickets.TicketEvent)
	close(closed)
	assert.False(t, w.Drain(closed, ignore))

	busy := make(chan tickets.TicketEvent, ticketfeed.DrainMax+1)
	for range ticketfeed.DrainMax + 1 {
		busy <- tickets.TicketEvent{Ticket: "9"}
	}
	assert.True(t, w.Drain(busy, ignore))
	assert.Len(t, busy, 1)
}

func TestASavedCursorIsAcknowledgedOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.Ack(t.Context())
	assert.Empty(t, w.took(), "nothing read")

	w.Add(tickets.TicketEvent{Ticket: "1", Cursor: "5"})
	w.Ack(t.Context())
	assert.Empty(t, w.took(), "not saved yet")

	w.SyncPending(t.Context())
	w.took()
	w.ackErr = errAway
	w.Ack(t.Context())
	assert.Equal(t, []string{"ack 5"}, w.took())
	assert.Contains(t, w.logs.String(), "telling the ticket server what is handled")
	w.ackErr = nil
	w.Ack(t.Context())
	assert.Equal(t, []string{"ack 5"}, w.took(), "tried again, as the server didn't hear")
	w.Ack(t.Context())
	assert.Empty(t, w.took(), "told already")
}

func TestASystemThatKeepsNoEventsIsNotTold(t *testing.T) {
	t.Parallel()
	w := newWorld(t, func(d *ticketfeed.Deps) { d.Server = nil })
	w.event("1", "5")
	assert.NotPanics(t, func() { w.Ack(t.Context()) })
	assert.Empty(t, w.took())
}
