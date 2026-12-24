package daemon

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/harness/transcript"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/state/statetest"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/backends"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript/store"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestTheRetentionSweepOnlyPrunesUnlinkedEvents(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC))
	cfg, err := config.Parse([]byte("retention: {transcripts: 48h, events: 24h}\n"), dir, dir)
	require.NoError(t, err)
	statetest.SeedState(t, filepath.Join(dir, "state.db"))
	statetest.SeedTickets(t, filepath.Join(dir, "tickets.db"))
	st, err := state.Open(ctx, &state.Options{Path: filepath.Join(dir, "state.db"), Logger: slog.New(slog.DiscardHandler), Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	archive, err := store.NewArchive(&store.ArchiveOptions{Dir: filepath.Join(dir, "t"), Index: st.Transcripts, Retain: cfg.Retention.Transcripts.D(), Clock: clk})
	require.NoError(t, err)
	b := openTickets(t, cfg, dir, clk)
	d := &Daemon{opts: &Options{Config: cfg, Clock: clk}, state: st, archive: archive, backend: b, tickets: b.System}

	_, err = st.Events.Append(ctx, &state.NewEvent{Type: "harness.text", Agent: "t1-aaaaaa"})
	require.NoError(t, err)
	require.NoError(t, archive.Keep(ctx, "t1-aaaaaa", "1", []transcript.Entry{{Kind: transcript.User, Text: "hi"}}))
	_, err = st.Events.Append(ctx, &state.NewEvent{Type: "ticket", Ticket: "1"})
	require.NoError(t, err)
	_, err = st.Events.Append(ctx, &state.NewEvent{Type: "system"})
	require.NoError(t, err)
	// Three tickets' feed events, two of them a day old, all taken by the
	// feed's consumer, which has stored only the first as handled.
	for _, title := range []string{"old", "older", "new"} {
		if title == "new" {
			clk.Advance(25 * time.Hour)
		}
		_, err = d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: title})
		require.NoError(t, err)
	}
	require.NoError(t, d.tickets.Start(ctx, ""))
	handled, second := <-d.tickets.Events(), <-d.tickets.Events()
	<-d.tickets.Events()
	require.NoError(t, st.Cursors.Set(ctx, b.CursorKey, string(handled.Cursor)))
	_, err = st.Events.Append(ctx, &state.NewEvent{Type: "harness.text", Agent: "t1-aaaaaa"})
	require.NoError(t, err)

	require.NoError(t, d.sweep(ctx))
	evs, err := st.Events.ReadAfter(ctx, 0, 0)
	require.NoError(t, err)
	require.Len(t, evs, 3)
	assert.Equal(t, state.EventType("ticket"), evs[1].Type)
	assert.Equal(t, ident.AgentID("t1-aaaaaa"), evs[0].Agent)
	// The handled event is still there, even though the raw feed
	// compactor could remove it.
	n, err := b.Pruner.PruneFeed(ctx, clk.Now().Add(-24*time.Hour), handled.Cursor)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	n, err = b.Pruner.PruneFeed(ctx, clk.Now().Add(-24*time.Hour), second.Cursor)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n, "the sweep pruned past the stored cursor")
	_, err = archive.Load(ctx, "t1-aaaaaa")
	require.NoError(t, err, "kept for two days")

	clk.Advance(24 * time.Hour)
	require.NoError(t, d.sweep(ctx))
	_, err = archive.Load(ctx, "t1-aaaaaa")
	require.NoError(t, err, "a file deadline alone cannot expire a linked transcript")
}

// openTickets is the ticketing system cfg names, local mode's in dir, as
// the daemon opens it.
func openTickets(t *testing.T, cfg *config.Config, dir string, clk clock.Clock) *backends.Backend {
	t.Helper()
	b, err := backends.Open(context.Background(), &backends.Options{
		Config: cfg, Paths: &paths.Paths{Data: paths.Dir{Path: dir}}, Logger: slog.New(slog.DiscardHandler), Clock: clk,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = b.Close() })
	return b
}

// The sweep prunes check-notice claims on the events retention: a claim
// older than it can no longer suppress a live re-notification.
func TestTheRetentionSweepPrunesOldCheckNotices(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC))
	cfg, err := config.Parse([]byte("retention: {events: 24h}\n"), dir, dir)
	require.NoError(t, err)
	statetest.SeedState(t, filepath.Join(dir, "state.db"))
	statetest.SeedTickets(t, filepath.Join(dir, "tickets.db"))
	st, err := state.Open(ctx, &state.Options{Path: filepath.Join(dir, "state.db"), Logger: slog.New(slog.DiscardHandler), Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	b := openTickets(t, cfg, dir, clk)
	d := &Daemon{opts: &Options{Config: cfg, Clock: clk}, state: st, backend: b, tickets: b.System}

	claim := func(runID string) bool {
		claimed, err := st.CheckNotices.Claim(ctx, "https://forge/o/app/pull/1", "h1", "ci-ok", runID)
		require.NoError(t, err)
		return claimed
	}
	assert.True(t, claim("old"))
	clk.Advance(25 * time.Hour)
	assert.True(t, claim("fresh"))

	require.NoError(t, d.sweep(ctx))
	assert.True(t, claim("old"), "the claim older than the events retention is pruned")
	assert.False(t, claim("fresh"), "a fresh claim still dedupes")
}

func TestRetentionKeepsHistoryEvenWhenTicketLinksAreStale(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC))
	cfg, err := config.Parse([]byte("retention: {transcripts: 1h, state_changes: 1h, messages: 2h, agents: 3h}\n"), dir, dir)
	require.NoError(t, err)
	statetest.SeedState(t, filepath.Join(dir, "state.db"))
	statetest.SeedTickets(t, filepath.Join(dir, "tickets.db"))
	st, err := state.Open(ctx, &state.Options{Path: filepath.Join(dir, "state.db"), Logger: slog.New(slog.DiscardHandler), Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	archive, err := store.NewArchive(&store.ArchiveOptions{Dir: filepath.Join(dir, "t"), Index: st.Transcripts, Retain: cfg.Retention.Transcripts.D(), Clock: clk})
	require.NoError(t, err)
	b := openTickets(t, cfg, dir, clk)
	d := &Daemon{opts: &Options{Config: cfg, Clock: clk}, state: st, archive: archive, backend: b, tickets: b.System}

	newAgent := func(id ident.AgentID, ticket ident.TicketID) {
		_, err := st.Agents.Create(ctx, &state.NewAgent{ID: id, Ticket: ticket, Harness: "claude-code", Driver: "stream-json",
			Pool: state.PoolNormal, State: state.StateStarting, TokenHash: control.HashToken(string(id))})
		require.NoError(t, err)
	}
	end := func(id ident.AgentID, to state.AgentState, givenUp bool) {
		_, err := st.Agents.SetState(ctx, &state.Transition{Agent: id, To: to, GivenUp: givenUp})
		require.NoError(t, err)
	}
	newAgent("t1-done", "1")
	newAgent("t2-taken", "2")
	newAgent("t3-gaveup", "3")
	newAgent("t4-live", "4")
	end("t1-done", state.StateDone, false)
	end("t2-taken", state.StateReleased, false)
	end("t3-gaveup", state.StateReleased, true)
	msg, err := st.Messages.Enqueue(ctx, &state.NewMessage{From: state.UserParty, To: "t4-live", Kind: state.KindTell, Body: "hi"})
	require.NoError(t, err)
	require.NoError(t, st.Messages.MarkDelivered(ctx, msg.ID, state.DeliveryTurn))

	clk.Advance(90 * time.Minute)
	require.NoError(t, d.sweep(ctx))
	hist, err := st.Agents.History(ctx, "t4-live")
	require.NoError(t, err)
	assert.Len(t, hist, 1)
	log, err := st.Messages.Log(ctx, &state.LogQuery{})
	require.NoError(t, err)
	assert.Len(t, log, 1, "the message is kept for two hours")

	clk.Advance(time.Hour)
	require.NoError(t, d.sweep(ctx))
	log, err = st.Messages.Log(ctx, &state.LogQuery{})
	require.NoError(t, err)
	assert.Len(t, log, 1)
	_, err = st.Agents.Get(ctx, "t1-done")
	require.NoError(t, err, "ended agents are kept for three hours")

	clk.Advance(time.Hour)
	require.NoError(t, d.sweep(ctx))
	for _, id := range []ident.AgentID{"t1-done", "t3-gaveup"} {
		_, err = st.Agents.Get(ctx, id)
		require.NoError(t, err, id)
	}
	taken, err := st.Agents.ReleasedForTicket(ctx, "2")
	require.NoError(t, err)
	assert.True(t, taken, "a person's take-over still keeps new agents off ticket 2")
	_, err = st.Agents.Get(ctx, "t4-live")
	require.NoError(t, err)
}

// A retention of 0 keeps that record for good: the sweep leaves it however
// old it gets.
func TestARetentionOfZeroKeepsForGood(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC))
	cfg, err := config.Parse([]byte("retention: {transcripts: 0s, events: 0s, state_changes: 0s, messages: 0s}\n"), dir, dir)
	require.NoError(t, err)
	statetest.SeedState(t, filepath.Join(dir, "state.db"))
	statetest.SeedTickets(t, filepath.Join(dir, "tickets.db"))
	st, err := state.Open(ctx, &state.Options{Path: filepath.Join(dir, "state.db"), Logger: slog.New(slog.DiscardHandler), Clock: clk})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	archive, err := store.NewArchive(&store.ArchiveOptions{Dir: filepath.Join(dir, "t"), Index: st.Transcripts, Retain: cfg.Retention.Transcripts.D(), Clock: clk})
	require.NoError(t, err)
	b := openTickets(t, cfg, dir, clk)
	d := &Daemon{opts: &Options{Config: cfg, Clock: clk}, state: st, archive: archive, backend: b, tickets: b.System}

	_, err = st.Agents.Create(ctx, &state.NewAgent{ID: "t1-done", Ticket: "1", Harness: "claude-code", Driver: "stream-json",
		Pool: state.PoolNormal, State: state.StateStarting, TokenHash: control.HashToken("t1-done")})
	require.NoError(t, err)
	_, err = st.Agents.SetState(ctx, &state.Transition{Agent: "t1-done", To: state.StateDone})
	require.NoError(t, err)
	_, err = st.Events.Append(ctx, &state.NewEvent{Type: "harness.text", Agent: "t1-done"})
	require.NoError(t, err)
	require.NoError(t, archive.Keep(ctx, "t1-done", "1", []transcript.Entry{{Kind: transcript.User, Text: "hi"}}))

	clk.Advance(100 * 365 * 24 * time.Hour)
	require.NoError(t, d.sweep(ctx))
	evs, err := st.Events.ReadAfter(ctx, 0, 0)
	require.NoError(t, err)
	assert.Len(t, evs, 1, "events kept for good")
	hist, err := st.Agents.History(ctx, "t1-done")
	require.NoError(t, err)
	assert.NotEmpty(t, hist, "state history kept for good")
	_, err = st.Agents.Get(ctx, "t1-done")
	require.NoError(t, err, "the agent's record outlasts its transcript, which is kept for good")
	_, err = archive.Load(ctx, "t1-done")
	require.NoError(t, err, "the transcript is kept for good")
}

func TestRetentionLeavesReadableHistoryAcrossPrunedGaps(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	for i := range eventPage + 2 {
		event := &state.NewEvent{Type: "ticket", Ticket: "1"}
		if i == eventPage {
			event.Ticket = ""
		}
		_, err := d.state.Events.Append(ctx, event)
		require.NoError(t, err)
	}
	r, err := d.state.Pruner.Prune(ctx, &state.PruneCutoffs{Events: d.opts.Clock.Now().Add(time.Hour)})
	require.NoError(t, err)
	require.EqualValues(t, 1, r.Events)
	var count int
	err = eventTail(ctx, d.state.Events, 0, false, func(events []state.Event) error {
		count += len(events)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, eventPage+1, count)
	_, err = fromCursor(ctx, d.state.Events, "1")
	assert.ErrorIs(t, err, state.ErrCursorPruned)
}

func TestEventTailFollowsFromPrunedEndAndReportsInterruptedReads(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	log := d.state.Events
	_, err := log.Append(ctx, &state.NewEvent{Type: "ticket", Ticket: "1"})
	require.NoError(t, err)
	last, err := log.Append(ctx, &state.NewEvent{Type: "unlinked"})
	require.NoError(t, err)
	_, err = d.state.Pruner.Prune(ctx, &state.PruneCutoffs{Events: d.opts.Clock.Now().Add(time.Hour)})
	require.NoError(t, err)

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	stop := func([]state.Event) error { return context.Canceled }
	assert.ErrorIs(t, eventTail(cancelled, log, 0, false, stop), context.Canceled)
	assert.ErrorIs(t, retainedHistory(cancelled, log, last, stop), context.Canceled)
	assert.ErrorIs(t, eventTail(ctx, log, 0, true, stop), context.Canceled)
	assert.ErrorIs(t, eventTail(ctx, log, 1, false, stop), state.ErrCursorPruned)

	// Append during the initial read. Following from the last visible
	// row would resume behind the prune watermark and lose this event.
	var seen []int64
	err = eventTail(ctx, log, 0, true, func(page []state.Event) error {
		require.Len(t, page, 1)
		seen = append(seen, page[0].Seq)
		if len(seen) == 1 {
			_, err := log.Append(ctx, &state.NewEvent{Type: "new"})
			return err
		}
		return context.Canceled
	})
	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, []int64{last - 1, last + 1}, seen)
}
