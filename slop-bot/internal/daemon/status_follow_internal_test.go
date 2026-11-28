package daemon

import (
	"context"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/go-clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/local"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketsvc"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript"
)

// statusOf is the status read model over d's running stores.
func statusOf(d *Daemon) *statusReader {
	return &statusReader{
		agents: d.state.Agents, live: d.agents,
		tickets:  ticketsvc.New(&ticketsvc.Options{Tickets: d.tickets, Config: d.opts.Config}),
		autonomy: &autonomy{settings: d.state.Settings, cfg: d.opts.Config}, cfg: d.opts.Config,
	}
}

// A status read that can't list the live agents is an error, not a status
// with no agents in it. A cancelled context fails the statement itself.
func TestStatusReportsAFailureListingTheLiveAgents(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := statusOf(d).read(ctx)
	assert.ErrorContains(t, err, "listing live agents")
}

// Likewise when the tickets can't be counted: with the tickets table gone
// from under the running daemon, the listing succeeds and the count fails.
func TestStatusReportsAFailureCountingOutstandingTickets(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	db, err := sqlitex.Open(context.Background(), &sqlitex.Options{Path: p.TicketsDB(), Migrations: local.Migrations(), Logger: slog.New(slog.DiscardHandler), Durable: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	err = sqlitextest.Exec(t, db, `ALTER TABLE tickets RENAME TO tickets_gone`)
	require.NoError(t, err)

	_, err = statusOf(d).read(context.Background())
	assert.ErrorContains(t, err, "counting agent-filed tickets")
}

// settleCounter counts the settle waits a follower asks the clock for.
type settleCounter struct {
	clock.Clock
	settles atomic.Int32
}

func (c *settleCounter) After(d time.Duration) <-chan time.Time {
	if d == settleAfter {
		c.settles.Add(1)
	}
	return c.Clock.After(d)
}

// sentEntries is a follower's sink that hands each entry to the test.
type sentEntries struct{ entries chan string }

func (s *sentEntries) Send(e *api.TranscriptEntry) error { s.entries <- e.Text; return nil }
func (s *sentEntries) Flush()                            {}

func (s *sentEntries) next(t *testing.T) string {
	t.Helper()
	select {
	case e := <-s.entries:
		return e
	case <-time.After(time.Minute): // a safety net, never a synchronisation
		require.FailNow(t, "the follower streamed nothing")
		return ""
	}
}

func (d *Daemon) observe(clk clock.Clock) *observeRoutes {
	return &observeRoutes{agents: d.state.Agents, events: d.state.Events, transcripts: d.transcripts, clock: clk}
}

// A page of events that holds nothing of the followed agent's conversation
// does not start a settle wait or re-read the transcript; the follower goes
// on to the next page, here the agent's end. A full page of other agents'
// events is read on its own, so no timing decides it.
func TestAFollowerSkipsAPageOfEventsThatChangeNothing(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	ctx := context.Background()
	seq, err := d.state.Events.Latest(ctx)
	require.NoError(t, err)
	for range eventPage {
		_, err := d.state.Events.Append(ctx, &state.NewEvent{Type: state.EventType(api.EventText), Agent: "other-1"})
		require.NoError(t, err)
	}
	_, err = d.state.Events.Append(ctx, &state.NewEvent{Type: state.EventType(api.EventFinished), Agent: "a1"})
	require.NoError(t, err)

	clk := &settleCounter{Clock: clock.Real{}}
	sink := &sentEntries{entries: make(chan string, 8)}
	a := &state.Agent{ID: "a1"}
	f := &follower{o: d.observe(clk), agent: a, seq: seq, tail: d.transcripts.Follow(a), q: &transcriptQuery{}, out: sink}
	require.NoError(t, f.run(ctx))

	assert.Zero(t, clk.settles.Load(), "a page that changed nothing is not waited on")
	assert.Empty(t, sink.entries)
}

// A transcript the harness appends to after its last event is still
// streamed: the follower reads it once more when the conversation has been
// quiet for settleAfter.
func TestAFollowerRereadsTheTranscriptOnceItSettles(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	ctx := context.Background()
	keep := func(texts ...string) {
		entries := make([]transcript.Entry, len(texts))
		for i, s := range texts {
			entries[i] = transcript.Entry{Kind: transcript.Assistant, Text: s}
		}
		require.NoError(t, d.archive.Keep(ctx, "a1", "7", entries))
	}
	keep("first")
	seq, err := d.state.Events.Latest(ctx)
	require.NoError(t, err)
	_, err = d.state.Events.Append(ctx, &state.NewEvent{Type: state.EventType(api.EventText), Agent: "a1"})
	require.NoError(t, err)

	clk := clock.NewFake(time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC))
	sink := &sentEntries{entries: make(chan string)}
	a := &state.Agent{ID: "a1"}
	f := &follower{o: d.observe(clk), agent: a, seq: seq, tail: d.transcripts.Follow(a), q: &transcriptQuery{}, out: sink}
	done := make(chan error, 1)
	go func() { done <- f.run(ctx) }()

	assert.Equal(t, "first", sink.next(t), "the event's own re-read")
	keep("first", "late")
	clk.BlockUntil(1)
	clk.Advance(settleAfter)
	assert.Equal(t, "late", sink.next(t), "the settled re-read")

	_, err = d.state.Events.Append(ctx, &state.NewEvent{Type: state.EventType(api.EventFinished), Agent: "a1"})
	require.NoError(t, err)
	assert.NoError(t, <-done)
}
