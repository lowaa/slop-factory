package conformance

import (
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// The feed's contract is per ticket: these cases compare each ticket's
// events on their own, never their order across tickets.
var feedTests = []test{
	{"Feed/PerTicketOrderWithCursors", testFeedPerTicketOrder},
	{"Feed/HistoryFromTheZeroCursor", testFeedHistory},
	{"Feed/ResumeAfterARestart", testFeedResume},
	{"Feed/ASlowConsumerMissesNothing", testFeedSlowConsumer},
	{"Feed/ConcurrentWritersMissNothing", testFeedConcurrentWriters},
	{"Feed/AnOpenWriteHidesNothingCommittedAfterIt", testFeedOpenWrite},
	{"Feed/UnblockedWhenTheLastBlockerIsDone", testFeedUnblocked},
	{"Feed/AFinishedTicketIsNeverUnblocked", testFeedNoUnblockForFinished},
	{"Feed/NoOpsAndRefusalsRecordNothing", testFeedNoOps},
	{"Feed/AChangesCommentComesWithItsEvent", testFeedChangeComment},
	{"Feed/Lifecycle", testFeedLifecycle},
	{"Feed/HealthyWhileItReads", testFeedHealthy},
	{"Feed/StopWhileTheConsumerIsAway", testFeedStopWhileBlocked},
}

// releaseTests are apart from feedTests only because a server built before
// releases were on the feed is still held to the rest (RunReleases).
var releaseTests = []test{
	{"Feed/AReleasedClaimIsOnTheFeed", testFeedReleased},
}

// seen is an event without its cursor and time, for comparing.
type seen struct {
	Kind   tickets.EventKind
	Ticket ident.TicketID
	By     ident.Principal
}

func seenOf(evs []tickets.TicketEvent) []seen {
	out := []seen{}
	for _, ev := range evs {
		out = append(out, seen{ev.Kind, ev.Ticket, ev.By})
	}
	return out
}

func start(t *testing.T, sys tickets.TicketingSystem, after tickets.Cursor) <-chan tickets.TicketEvent {
	t.Helper()
	require.NoError(t, sys.Start(t.Context(), after))
	return sys.Events()
}

// next blocks for the next event. A feed that never sends hangs the test
// until go test's own timeout: no wall-clock wait stands in for "nothing
// came".
func next(t *testing.T, ch <-chan tickets.TicketEvent) tickets.TicketEvent {
	t.Helper()
	ev, ok := <-ch
	require.True(t, ok, "the feed closed")
	return ev
}

func take(t *testing.T, ch <-chan tickets.TicketEvent, n int) []tickets.TicketEvent {
	t.Helper()
	out := make([]tickets.TicketEvent, n)
	for i := range out {
		out[i] = next(t, ch)
	}
	return out
}

// marker proves what a ticket's events are, absence included, without
// waiting: an agent of its own comments on each ticket after the writes
// under test, and since one ticket's events come in order, everything the
// writes put on that ticket comes before its mark. The marking agent does
// nothing else, so its comment can't be mistaken for one under test.
type marker struct {
	f  *fixture
	by ident.Principal
}

func newMarker(f *fixture) *marker { return &marker{f: f, by: f.agent("marker")} }

// byTicket is the events read before each ticket's mark, in the order the
// feed sent them.
type byTicket map[ident.TicketID][]tickets.TicketEvent

// upTo marks each of ids and reads the feed until every mark has come. Any
// other ticket's events read meanwhile are dropped, so a case names every
// ticket it looks at.
func (m *marker) upTo(ch <-chan tickets.TicketEvent, ids ...ident.TicketID) byTicket {
	m.f.t.Helper()
	got, _ := m.upToInOrder(ch, ids...)
	return got
}

// upToInOrder is upTo, and also every event of ids in the order it came.
func (m *marker) upToInOrder(ch <-chan tickets.TicketEvent, ids ...ident.TicketID) (byTicket, []tickets.TicketEvent) {
	m.f.t.Helper()
	for _, id := range ids {
		_, err := m.f.sys.Comment(m.f.ctx, m.by, id, "mark")
		require.NoError(m.f.t, err)
	}
	return m.readTo(ch, ids...)
}

// readTo reads the feed until each of ids' next mark, marked already.
func (m *marker) readTo(ch <-chan tickets.TicketEvent, ids ...ident.TicketID) (byTicket, []tickets.TicketEvent) {
	m.f.t.Helper()
	out, marked := byTicket{}, map[ident.TicketID]bool{}
	for _, id := range ids {
		out[id] = []tickets.TicketEvent{}
	}
	var order []tickets.TicketEvent
	for len(marked) < len(ids) {
		ev := next(m.f.t, ch)
		_, mine := out[ev.Ticket]
		switch {
		case !mine:
		case ev.Kind == tickets.EventCommented && ev.By == m.by:
			marked[ev.Ticket] = true
		case marked[ev.Ticket]:
			// Nothing written before the mark comes after it.
			m.f.t.Fatalf("%s had an event after its mark: %+v", ev.Ticket, ev)
		default:
			out[ev.Ticket] = append(out[ev.Ticket], ev)
			order = append(order, ev)
		}
	}
	return out, order
}

// seen is each ticket's events, for comparing.
func (b byTicket) seen() map[ident.TicketID][]seen {
	out := map[ident.TicketID][]seen{}
	for id, evs := range b {
		out[id] = seenOf(evs)
	}
	return out
}

// everyKind makes one of each kind of write, by the user and an agent,
// across three tickets: the agent's own, one it comments on and blocks on,
// and one it files blocked.
func (f *fixture) everyKind() (a ident.Principal, work, filed *tickets.Ticket) {
	f.t.Helper()
	a = f.agent("builder-1") // created, then one update to in_progress
	work = f.ticket("Work")
	_, err := f.sys.Comment(f.ctx, a, work.ID, "hello")
	require.NoError(f.t, err)
	_, err = f.sys.Update(f.ctx, user, work.ID, &tickets.TicketChange{Title: ptr("Renamed")})
	require.NoError(f.t, err)
	_, err = f.sys.Assign(f.ctx, user, work.ID, "aaron")
	require.NoError(f.t, err)
	_, err = f.sys.AddBlocker(f.ctx, a, a.Ticket, work.ID)
	require.NoError(f.t, err)
	return a, work, f.filedBy(a, "follow-up", work.ID)
}

func testFeedPerTicketOrder(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	m := newMarker(f)
	ch := start(t, f.sys, "")
	a, work, filed := f.everyKind()

	got := m.upTo(ch, a.Ticket, work.ID, filed.ID)
	assert.Equal(t, map[ident.TicketID][]seen{
		a.Ticket: {
			{tickets.EventCreated, a.Ticket, user},
			{tickets.EventUpdated, a.Ticket, user},
			{tickets.EventBlockersChanged, a.Ticket, a},
		},
		work.ID: {
			{tickets.EventCreated, work.ID, user},
			{tickets.EventCommented, work.ID, a},
			{tickets.EventUpdated, work.ID, user},
			{tickets.EventAssigned, work.ID, user},
		},
		filed.ID: {
			{tickets.EventCreated, filed.ID, a},
			{tickets.EventBlockersChanged, filed.ID, a},
		},
	}, got.seen(), "a ticket filed with blockers is created first")
	for _, evs := range got {
		for _, ev := range evs {
			assert.NotEmpty(t, ev.Cursor)
			assert.False(t, ev.At.IsZero())
		}
	}
}

func testFeedHistory(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	first, second := f.ticket("first"), f.ticket("second")
	m := newMarker(f)
	ch := start(t, f.sys, "")
	assert.Equal(t, map[ident.TicketID][]seen{
		first.ID:  {{tickets.EventCreated, first.ID, user}},
		second.ID: {{tickets.EventCreated, second.ID, user}},
	}, m.upTo(ch, first.ID, second.ID).seen(), "a zero cursor starts at the first event")
}

// A restart resumes just after the stored cursor, and an older cursor
// replays: delivery is at least once. One ticket, so its order is the
// feed's.
func testFeedResume(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	work := f.ticket("Work")
	for i := range 4 {
		_, err := f.sys.Comment(f.ctx, user, work.ID, fmt.Sprintf("comment %d", i))
		require.NoError(t, err)
	}
	first := take(t, start(t, f.sys, ""), 3)
	require.NoError(t, f.sys.Stop(f.ctx))

	restarted := f.backend.Open(t)
	ch := start(t, restarted, first[2].Cursor)
	rest := take(t, ch, 2)
	assert.Equal(t, []seen{{tickets.EventCommented, work.ID, user}, {tickets.EventCommented, work.ID, user}}, seenOf(rest))
	_, err := restarted.Comment(f.ctx, user, work.ID, "after the restart")
	require.NoError(t, err)
	live := next(t, ch)
	assert.Equal(t, tickets.EventCommented, live.Kind)
	require.NoError(t, restarted.Stop(f.ctx))

	replayed := take(t, start(t, f.backend.Open(t), first[0].Cursor), 5)
	assert.Equal(t, seenOf(append(first[1:], append(rest, live)...)), seenOf(replayed),
		"the same events, from just after the older cursor")
}

// Writers are never held up by a consumer that isn't reading, and nothing
// they write is lost: it is all delivered, in order, once the consumer
// reads. Several times any batch an implementation might hold in memory.
func testFeedSlowConsumer(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	ch := start(t, f.sys, "")
	work := f.ticket("Work")
	const n = 1000
	// The writes complete with nobody reading: if a writer waited on the
	// consumer, this would deadlock.
	for i := range n {
		_, err := f.sys.Comment(f.ctx, user, work.ID, fmt.Sprintf("comment %d", i))
		require.NoError(t, err)
	}
	evs := take(t, ch, n+1)
	assert.Equal(t, tickets.EventCreated, evs[0].Kind)
	for _, ev := range evs[1:] {
		assert.Equal(t, seen{tickets.EventCommented, work.ID, user}, seenOf([]tickets.TicketEvent{ev})[0])
	}
	assert.Len(t, f.comments(work.ID), n)
}

func testFeedConcurrentWriters(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	ch := start(t, f.sys, "")
	const writers, each = 4, 50
	work := make([]*tickets.Ticket, writers)
	for i := range work {
		work[i] = f.ticket(fmt.Sprintf("writer %d", i))
	}
	created := take(t, ch, writers)
	assert.ElementsMatch(t, refIDs(work), eventTickets(created))

	// A writer that fails stops, so the events the reader waits for never
	// all come: the reader selects on the errors too, rather than hang.
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for i := range writers {
		wg.Go(func() {
			for j := range each {
				if _, err := f.sys.Comment(f.ctx, user, work[i].ID, fmt.Sprintf("%d", j)); err != nil {
					errs <- err
					return
				}
			}
		})
	}
	// Read while they write.
	evs := make([]tickets.TicketEvent, 0, writers*each)
	for len(evs) < writers*each {
		select {
		case err := <-errs:
			require.NoError(t, err)
		case ev, ok := <-ch:
			require.True(t, ok, "the feed closed")
			evs = append(evs, ev)
		}
	}
	wg.Wait()
	per := map[ident.TicketID]int{}
	for _, ev := range evs {
		per[ev.Ticket]++
	}
	for _, w := range work {
		assert.Equal(t, each, per[w.ID], "every write by %s, once", w.Title)
	}
}

// A write held open while a later one commits: the later one's event is
// delivered without waiting for it (where the system lets it commit at all),
// the held one's is delivered once it commits, and a consumer resuming from
// any cursor delivered gets every event delivered after it. A feed that
// orders by a position handed out before commit fails here: the held write
// took the earlier position, so it lands behind a cursor already sent.
func testFeedOpenWrite(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	h, ok := f.backend.(WriteHolder)
	if !ok {
		t.Skip("the backend can't hold a write open (conformance.WriteHolder)")
	}
	slow, fast := f.ticket("slow"), f.ticket("fast")
	m := newMarker(f)
	ch := start(t, f.sys, "")
	m.upTo(ch, slow.ID, fast.ID)

	commit := h.HoldComment(t, f.sys, slow.ID, "slow")
	fastDone := make(chan error, 1)
	go func() {
		_, err := f.sys.Comment(f.ctx, user, fast.ID, "fast")
		fastDone <- err
	}()
	var early []tickets.TicketEvent
	if !h.SerialisesWrites() {
		require.NoError(t, <-fastDone)
		ev := next(t, ch)
		require.Equal(t, seen{tickets.EventCommented, fast.ID, user}, seenOf([]tickets.TicketEvent{ev})[0],
			"a committed write is delivered while another is open")
		early = append(early, ev)
	}
	require.NoError(t, commit())
	if h.SerialisesWrites() {
		require.NoError(t, <-fastDone)
	}
	got, order := m.upToInOrder(ch, slow.ID, fast.ID)
	got[fast.ID] = append(early, got[fast.ID]...)
	order = append(early, order...)
	assert.Equal(t, map[ident.TicketID][]seen{
		slow.ID: {{tickets.EventCommented, slow.ID, user}},
		fast.ID: {{tickets.EventCommented, fast.ID, user}},
	}, got.seen(), "both writes, once each")

	// Resuming from the fast write's cursor delivers whatever came after it,
	// up to the marks already written.
	require.NoError(t, f.sys.Stop(f.ctx))
	i := slices.IndexFunc(order, func(ev tickets.TicketEvent) bool { return ev.Ticket == fast.ID })
	require.GreaterOrEqual(t, i, 0)
	want := map[ident.TicketID][]seen{slow.ID: {}, fast.ID: {}}
	for _, ev := range order[i+1:] {
		want[ev.Ticket] = append(want[ev.Ticket], seenOf([]tickets.TicketEvent{ev})...)
	}
	resumed, _ := m.readTo(start(t, f.backend.Open(t), order[i].Cursor), slow.ID, fast.ID)
	assert.Equal(t, want, resumed.seen(), "nothing delivered after the cursor is skipped by resuming from it")
}

func testFeedUnblocked(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	work, b1, b2 := f.ticket("Work"), f.ticket("b1"), f.ticket("b2")
	held, b3 := f.ticket("Held"), f.ticket("b3")
	f.blockedBy(work.ID, b1.ID)
	f.blockedBy(work.ID, b2.ID)
	f.blockedBy(held.ID, b3.ID)
	m := newMarker(f)
	ch := start(t, f.sys, "")
	m.upTo(ch, work.ID, b1.ID, b2.ID, held.ID, b3.ID)

	f.reach(b1.ID, tickets.StatusDone)
	assert.Equal(t, map[ident.TicketID][]seen{
		b1.ID:   {{tickets.EventUpdated, b1.ID, user}, {tickets.EventUpdated, b1.ID, user}},
		work.ID: {{tickets.EventBlockersChanged, work.ID, user}},
	}, m.upTo(ch, b1.ID, work.ID).seen(), "one blocker of two done: changed, still blocked")

	f.reach(b2.ID, tickets.StatusDone)
	assert.Equal(t, map[ident.TicketID][]seen{
		b2.ID:   {{tickets.EventUpdated, b2.ID, user}, {tickets.EventUpdated, b2.ID, user}},
		work.ID: {{tickets.EventBlockersChanged, work.ID, user}, {tickets.EventUnblocked, work.ID, user}},
	}, m.upTo(ch, b2.ID, work.ID).seen(), "the last one done: unblocked")

	f.reach(b3.ID, tickets.StatusCancelled)
	assert.Equal(t, map[ident.TicketID][]seen{
		b3.ID:   {{tickets.EventUpdated, b3.ID, user}},
		held.ID: {},
	}, m.upTo(ch, b3.ID, held.ID).seen(), "a cancelled blocker unblocks nothing")
	_, err := f.sys.RemoveBlocker(f.ctx, user, held.ID, b3.ID)
	require.NoError(t, err)
	assert.Equal(t, map[ident.TicketID][]seen{
		held.ID: {{tickets.EventBlockersChanged, held.ID, user}, {tickets.EventUnblocked, held.ID, user}},
	}, m.upTo(ch, held.ID).seen(), "a person lifting the last one unblocks it")

	_, err = f.sys.RemoveBlocker(f.ctx, user, work.ID, b2.ID)
	require.NoError(t, err)
	assert.Equal(t, map[ident.TicketID][]seen{
		work.ID: {{tickets.EventBlockersChanged, work.ID, user}},
	}, m.upTo(ch, work.ID).seen(), "lifting a done blocker unblocks nothing: it held nothing up")

	f.reach(b1.ID, tickets.StatusOpen)
	assert.Equal(t, map[ident.TicketID][]seen{
		b1.ID:   {{tickets.EventUpdated, b1.ID, user}},
		work.ID: {{tickets.EventBlockersChanged, work.ID, user}},
	}, m.upTo(ch, b1.ID, work.ID).seen(), "a reopened blocker blocks again")
}

// A finished ticket is never unblocked: there is nothing left to schedule.
func testFeedNoUnblockForFinished(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	done, cancelled, blocker := f.ticket("done"), f.ticket("cancelled"), f.ticket("blocker")
	f.reach(done.ID, tickets.StatusInProgress)
	_, err := f.setStatus(user, done.ID, tickets.StatusDone)
	require.NoError(t, err)
	f.blockedBy(done.ID, blocker.ID) // a finished ticket can carry an edge
	f.blockedBy(cancelled.ID, blocker.ID)
	f.reach(cancelled.ID, tickets.StatusCancelled)
	m := newMarker(f)
	ch := start(t, f.sys, "")
	m.upTo(ch, done.ID, cancelled.ID, blocker.ID)

	f.reach(blocker.ID, tickets.StatusDone)
	assert.Equal(t, map[ident.TicketID][]seen{
		blocker.ID:   {{tickets.EventUpdated, blocker.ID, user}, {tickets.EventUpdated, blocker.ID, user}},
		done.ID:      {{tickets.EventBlockersChanged, done.ID, user}},
		cancelled.ID: {{tickets.EventBlockersChanged, cancelled.ID, user}},
	}, m.upTo(ch, blocker.ID, done.ID, cancelled.ID).seen())
}

func testFeedNoOps(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	a := f.agent("builder-1")
	work, blocker := f.ticket("Work"), f.ticket("Blocker")
	f.blockedBy(work.ID, blocker.ID)
	_, err := f.sys.Assign(f.ctx, user, work.ID, "aaron")
	require.NoError(t, err)
	m := newMarker(f)
	ch := start(t, f.sys, "")
	m.upTo(ch, a.Ticket, work.ID, blocker.ID)

	_, err = f.sys.Update(f.ctx, user, work.ID, &tickets.TicketChange{Title: ptr("Work"), Status: ptr(tickets.StatusOpen)})
	require.NoError(t, err)
	_, err = f.sys.Update(f.ctx, user, work.ID, &tickets.TicketChange{})
	require.NoError(t, err)
	_, err = f.sys.Assign(f.ctx, user, work.ID, "aaron")
	require.NoError(t, err)
	_, err = f.sys.AddBlocker(f.ctx, user, work.ID, blocker.ID)
	require.NoError(t, err)
	_, err = f.sys.RemoveBlocker(f.ctx, user, blocker.ID, work.ID)
	require.NoError(t, err)
	_, err = f.sys.Update(f.ctx, a, a.Ticket, &tickets.TicketChange{Title: ptr("x"), AutoMerge: ptr(true)})
	require.Error(t, err)
	_, err = f.sys.AddBlocker(f.ctx, user, blocker.ID, work.ID)
	require.ErrorIs(t, err, tickets.ErrCycle)
	_, err = f.sys.Claim(f.ctx, user, work.ID, machine("m1"))
	require.NoError(t, err)
	_, err = f.sys.Release(f.ctx, user, work.ID, "m2")
	require.ErrorIs(t, err, tickets.ErrClaimed)
	_, err = f.sys.Release(f.ctx, user, blocker.ID, "m1")
	require.NoError(t, err)

	assert.Equal(t, map[ident.TicketID][]seen{a.Ticket: {}, work.ID: {}, blocker.ID: {}},
		m.upTo(ch, a.Ticket, work.ID, blocker.ID).seen(),
		"nothing that changed nothing is on the feed, and nor is taking a claim")
}

// Letting a claim go is on the feed, once: the other machines passed the
// ticket over while it was held, and nothing else says it is free.
func testFeedReleased(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	work := f.ticket("Work")
	m := newMarker(f)
	ch := start(t, f.sys, "")
	m.upTo(ch, work.ID)

	_, err := f.sys.Claim(f.ctx, user, work.ID, machine("m1"))
	require.NoError(t, err)
	_, err = f.sys.Release(f.ctx, user, work.ID, "m1")
	require.NoError(t, err)
	_, err = f.sys.Release(f.ctx, user, work.ID, "m1")
	require.NoError(t, err)

	assert.Equal(t, map[ident.TicketID][]seen{work.ID: {{tickets.EventReleased, work.ID, user}}},
		m.upTo(ch, work.ID).seen())
}

// A change and the comment posted with it are one write, so one event: the
// change's. A comment with a change that changes nothing else (a retried
// move) is a comment.
func testFeedChangeComment(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	a := f.agent("discussing")
	f.reach(a.Ticket, tickets.StatusInProgress)
	m := newMarker(f)
	ch := start(t, f.sys, "")
	m.upTo(ch, a.Ticket)

	discussion := tickets.StatusDiscussion
	_, err := f.sys.Update(f.ctx, a, a.Ticket, &tickets.TicketChange{Status: &discussion, Comment: ptr("Which schema?")})
	require.NoError(t, err)
	_, err = f.sys.Update(f.ctx, a, a.Ticket, &tickets.TicketChange{Status: &discussion, Comment: ptr("And which index?")})
	require.NoError(t, err)
	assert.Equal(t, map[ident.TicketID][]seen{
		a.Ticket: {{tickets.EventUpdated, a.Ticket, a}, {tickets.EventCommented, a.Ticket, a}},
	}, m.upTo(ch, a.Ticket).seen())
}

func testFeedLifecycle(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	never := f.backend.Open(t)
	require.NoError(t, never.Stop(f.ctx), "stopping an unstarted system")
	_, ok := <-never.Events()
	assert.False(t, ok, "Events is closed after Stop, started or not")
	require.NoError(t, never.Stop(f.ctx), "Stop again")
	require.ErrorIs(t, never.Start(f.ctx, ""), tickets.ErrStopped)

	require.ErrorIs(t, f.sys.Start(f.ctx, "not a cursor"), tickets.ErrInvalidCursor)
	ch := start(t, f.sys, "")
	assert.Equal(t, ch, f.sys.Events(), "the same channel before and after Start")
	require.ErrorIs(t, f.sys.Start(f.ctx, ""), tickets.ErrAlreadyStarted)
	require.NoError(t, f.sys.Stop(f.ctx))
	_, ok = <-ch
	assert.False(t, ok)
	require.NoError(t, f.sys.Stop(f.ctx))
}

// A feed that has just delivered what was written reports itself healthy.
// Failing a backend's log is the backend's own test to stage.
func testFeedHealthy(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	work := f.ticket("work")
	m := newMarker(f)
	ch := start(t, f.sys, "")
	m.upTo(ch, work.ID)
	h := f.sys.Health()
	assert.True(t, h.Healthy(), "%v", h.Err)
	assert.True(t, h.Since.IsZero())
}

// Stop must not wait on a consumer that has gone: the feed is mid-send,
// with history it hasn't delivered.
func testFeedStopWhileBlocked(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	for range 3 {
		f.ticket("unread")
	}
	ch := start(t, f.sys, "")
	next(t, ch) // the feed is now running, and blocked on the next send
	require.NoError(t, f.sys.Stop(f.ctx))
	for range ch {
		// An implementation may have buffered some before Stop. The loop
		// ends only once Events is closed.
	}
}

func eventTickets(evs []tickets.TicketEvent) []ident.TicketID {
	out := []ident.TicketID{}
	for _, ev := range evs {
		out = append(out, ev.Ticket)
	}
	return out
}

// What only a feed with one order across tickets keeps.
var totalOrderTests = []test{
	{"TotalOrder/OneOrderAcrossTickets", testTotalOrder},
	{"TotalOrder/AReplayRepeatsItsCursors", testTotalOrderReplay},
}

func testTotalOrder(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	ch := start(t, f.sys, "")
	a, work, filed := f.everyKind()

	assert.Equal(t, []seen{
		{tickets.EventCreated, a.Ticket, user},
		{tickets.EventUpdated, a.Ticket, user},
		{tickets.EventCreated, work.ID, user},
		{tickets.EventCommented, work.ID, a},
		{tickets.EventUpdated, work.ID, user},
		{tickets.EventAssigned, work.ID, user},
		{tickets.EventBlockersChanged, a.Ticket, a},
		{tickets.EventCreated, filed.ID, a},
		{tickets.EventBlockersChanged, filed.ID, a},
	}, seenOf(take(t, ch, 9)), "the order the writes committed in")
}

func testTotalOrderReplay(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	for i := range 3 {
		f.ticket(fmt.Sprintf("t%d", i))
	}
	first := take(t, start(t, f.sys, ""), 3)
	require.NoError(t, f.sys.Stop(f.ctx))
	replayed := take(t, start(t, f.backend.Open(t), first[0].Cursor), 2)
	assert.Equal(t, first[1:], replayed, "the same events with the same cursors")
}
