package daemon

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/harness/transcript"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketsvc"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// statusOf is the status read model over d's running stores.
func statusOf(d *Daemon) *statusReader {
	return &statusReader{workflow: func() bool { return false },
		feed: d.tickets, now: time.Now,
		agents: d.state.Agents, live: d.agents, activity: d.state.Events,
		tickets:  ticketsvc.New(&ticketsvc.Options{Tickets: d.tickets, Config: d.opts.Config}),
		autonomy: &autonomy{settings: d.state.Settings, cfg: d.opts.Config}, cfg: d.opts.Config, settings: d.live,
	}
}

// fixedLiveAgents lists the agents a test gives it.
type fixedLiveAgents []*state.Agent

func (l fixedLiveAgents) ListLive(context.Context) ([]*state.Agent, error) { return l, nil }

// listRecorder records the queries a status read lists tickets with.
type listRecorder struct {
	inner interface {
		List(ctx context.Context, q *tickets.Query) ([]*tickets.Ticket, error)
		Outstanding(ctx context.Context) (int, error)
		Unstartable(ctx context.Context) ([]ticketsvc.Unstartable, error)
		OutgrewHost(t *tickets.Ticket) string
	}
	mu      sync.Mutex
	queries []*tickets.Query
}

func (r *listRecorder) List(ctx context.Context, q *tickets.Query) ([]*tickets.Ticket, error) {
	r.mu.Lock()
	r.queries = append(r.queries, q)
	r.mu.Unlock()
	return r.inner.List(ctx, q)
}

func (r *listRecorder) Outstanding(ctx context.Context) (int, error) { return r.inner.Outstanding(ctx) }

func (r *listRecorder) Unstartable(ctx context.Context) ([]ticketsvc.Unstartable, error) {
	return r.inner.Unstartable(ctx)
}

func (r *listRecorder) OutgrewHost(t *tickets.Ticket) string { return r.inner.OutgrewHost(t) }

// Reading each agent's ticket on its own makes a status cost a query per
// agent.
func TestStatusReadsEveryLiveAgentsTicketInOneList(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	ctx := context.Background()
	one, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "first"})
	require.NoError(t, err)
	two, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "second"})
	require.NoError(t, err)

	sr := statusOf(d)
	rec := &listRecorder{inner: sr.tickets}
	sr.tickets = rec
	// The third agent's ticket isn't in the store: it is shown without a title.
	sr.agents = fixedLiveAgents{{ID: "a1", Ticket: one.ID}, {ID: "a2", Ticket: two.ID}, {ID: "a3", Ticket: "999"}}

	st, err := sr.read(ctx, ident.UserPrincipal())
	require.NoError(t, err)

	require.Len(t, rec.queries, 1)
	assert.ElementsMatch(t, []ident.TicketID{one.ID, two.ID, "999"}, rec.queries[0].IDs)
	require.Len(t, st.Agents, 3)
	assert.Equal(t, "first", st.Agents[0].Title)
	assert.Equal(t, "second", st.Agents[1].Title)
	assert.Equal(t, "a3", st.Agents[2].ID)
	assert.Empty(t, st.Agents[2].Title)
}

// failingActivity is an activity read that fails.
type failingActivity struct{}

func (failingActivity) Activity(context.Context, []ident.AgentID) (map[ident.AgentID]state.Activity, error) {
	return nil, errors.New("database is locked")
}

// Activity is extra: a status whose activity read fails still shows every
// agent, without its last activity, as one whose ticket read fails does.
func TestStatusShowsTheAgentsWhenTheirActivityCantBeRead(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	sr := statusOf(d)
	sr.agents = fixedLiveAgents{{ID: "a1", Ticket: "1"}}
	sr.activity = failingActivity{}

	st, err := sr.read(context.Background(), ident.UserPrincipal())
	require.NoError(t, err)
	require.Len(t, st.Agents, 1)
	assert.Nil(t, st.Agents[0].LastEventAt)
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

	_, err := statusOf(d).read(ctx, ident.UserPrincipal())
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

	_, err = statusOf(d).read(context.Background(), ident.UserPrincipal())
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
	e, _ := testwait.Recv(t, "an entry from the follower", s.entries)
	return e
}

func (d *Daemon) observe(clk clock.Clock) *observeRoutes {
	return &observeRoutes{elsewhere: d.agents.Elsewhere, agents: d.state.Agents, events: d.state.Events, transcripts: d.transcripts, clock: clk}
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

func TestPlanWaitStatus(t *testing.T) {
	t.Parallel()
	a := &state.Agent{State: state.StateIdle, Run: state.Run{LimitWait: true}}
	assert.Equal(t, "limit_wait", apiAgentStatus(a, nil, nil, nil).State)
	since, due := time.Unix(1, 0), time.Unix(2, 0)
	got := apiAgentStatus(&state.Agent{State: state.StateIdle, Run: state.Run{NetworkSince: &since, NetworkRetryAt: &due}}, nil, nil, nil)
	assert.Equal(t, "network_wait", got.State)
	assert.Equal(t, &since, got.NetworkSince)
	assert.Equal(t, &due, got.NextTryAt)
	got = apiAgentStatus(&state.Agent{State: state.StateWorking, Run: state.Run{NetworkSince: &since}}, nil, nil, nil)
	assert.Equal(t, "working", got.State, "its harness is trying")
}

type fixedTriggers []api.TriggerProgress

func (f fixedTriggers) Progress() []api.TriggerProgress { return f }

func TestStatusIncludesRepoTriggerProgress(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	sr := statusOf(d)
	progress := fixedTriggers{{Repo: "app", Name: "audit", MergedPRs: 3, MergedPRThreshold: 15, ChangedLines: 350, ChangedLineThreshold: 5000}}
	sr.triggers = progress
	st, err := sr.read(t.Context(), ident.UserPrincipal())
	require.NoError(t, err)
	assert.Equal(t, progress.Progress(), st.Triggers)
}
