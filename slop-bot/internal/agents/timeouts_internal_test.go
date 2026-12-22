package agents

import (
	"context"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// These drive each of the manager's timeouts by advancing a fake clock:
// each is long enough that the wall clock would never end it in a test, so
// a timeout measured on the wall clock hangs the test.

const hour = time.Hour

// fakeClocked is a's manager on a fake clock, with a start timeout of an
// hour.
func fakeClocked(a *agent) *clock.Fake {
	clk := clock.NewFake(time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC))
	a.mgr().opts.Clock, a.mgr().opts.StartTimeout = clk, hour
	a.rewire()
	return clk
}

// stopConv records each Stop: its force, and its context, which it holds
// until the context ends when hang is set. Its events end when the test
// closes them.
type stopConv struct {
	harness.Conversation
	hang   bool
	stops  chan stopCall
	events chan harness.Event
}

type stopCall struct {
	ctx   context.Context
	force bool
}

func newStopConv(hang bool) *stopConv {
	return &stopConv{hang: hang, stops: make(chan stopCall, 4), events: make(chan harness.Event)}
}

func (c *stopConv) Stop(ctx context.Context, force bool) error {
	c.stops <- stopCall{ctx: ctx, force: force}
	if c.hang {
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}

func (c *stopConv) Events() <-chan harness.Event { return c.events }

// blocked runs nothing but waits for its context, saying it has started:
// by then its caller's deadline is set.
func blocked(entered chan<- struct{}, out chan<- error) func(context.Context) {
	return func(ctx context.Context) {
		close(entered)
		<-ctx.Done()
		out <- ctx.Err()
	}
}

func TestAStartIsBoundedByStartTimeoutOnTheInjectedClock(t *testing.T) {
	t.Parallel()
	a := storedAgent(t)
	clk := fakeClocked(a)
	m := a.mgr()
	entered, ended := make(chan struct{}), make(chan error, 1)
	require.True(t, m.goStart("T-9", a.pool, admitHeld, blocked(entered, ended)))
	<-entered
	clk.Advance(hour)
	assert.Error(t, <-ended)
}

func TestAClaimedStartIsBoundedByStartTimeoutOnTheInjectedClock(t *testing.T) {
	t.Parallel()
	a := storedAgent(t)
	clk := fakeClocked(a)
	startCtx, done, err := a.mgr().claimStart(context.Background(), a.ticket, a.pool)
	require.NoError(t, err)
	defer done()
	clk.Advance(hour)
	<-startCtx.Done()
}

// A resume waiting out another start for its ticket gives up at its own
// start timeout, as a failed resume.
func TestAResumeWaitingOnAStartInFlightGivesUpOnTheInjectedClock(t *testing.T) {
	t.Parallel()
	a := storedAgent(t)
	clk := fakeClocked(a)
	_, done, err := a.mgr().claimStart(context.Background(), a.ticket, a.pool)
	require.NoError(t, err)
	defer done()
	busy := make(chan struct{})
	a.mgr().startBusy = func(ident.TicketID) { close(busy) }

	type result struct {
		ev agentfsm.Event
		ok bool
	}
	out := make(chan result, 1)
	go func() {
		ev, ok := a.resume(context.Background(), nil, agentfsm.ResumeConv{Gen: 3})
		out <- result{ev, ok}
	}()
	<-busy
	clk.Advance(hour)
	r := <-out
	require.True(t, r.ok)
	failed, isFailed := r.ev.(agentfsm.ResumeFailed)
	require.True(t, isFailed, "%T", r.ev)
	assert.Equal(t, 3, failed.Gen)
}

// ticketOf is a ticketing system that has one ticket.
type ticketOf struct {
	tickets.TicketingSystem
	t *tickets.Ticket
}

func (s ticketOf) Get(context.Context, ident.TicketID) (*tickets.Ticket, error) { return s.t, nil }

// hungWorktrees creates nothing, waiting for its context to end.
type hungWorktrees struct {
	Worktrees
	entered chan struct{}
}

func (w *hungWorktrees) Create(ctx context.Context, _ ident.TicketID, _ []string, _ string) ([]*worktree.Worktree, error) {
	close(w.entered)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestAWorktreeSyncIsBoundedByStartTimeoutOnTheInjectedClock(t *testing.T) {
	t.Parallel()
	a := storedAgent(t)
	clk := fakeClocked(a)
	wts := &hungWorktrees{entered: make(chan struct{})}
	a.mgr().opts.Worktrees = wts
	a.mgr().opts.Tickets = ticketOf{t: &tickets.Ticket{ID: a.ticket, Repos: []string{"app"}}}
	a.rewire()
	out := make(chan agentfsm.Event, 1)
	go func() {
		ev, _ := a.syncWorktrees(context.Background(), 5)
		out <- ev
	}()
	<-wts.entered
	began := a.now()
	clk.Advance(hour)
	assert.Equal(t, agentfsm.WorktreesSynced{When: began, Gen: 5}, <-out)
}

// A park whose clean stop the harness doesn't finish within the grace
// kills the session.
func TestAParkPastItsGraceKillsTheSessionOnTheInjectedClock(t *testing.T) {
	t.Parallel()
	a := storedAgent(t)
	clk := fakeClocked(a)
	conv := newStopConv(false)
	s := &session{conv: conv, exited: make(chan struct{})}
	out := make(chan agentfsm.Event, 1)
	go func() {
		ev, _ := a.parkStop(context.Background(), s, agentfsm.StopConv{Grace: hour})
		out <- ev
	}()
	clean := <-conv.stops
	require.False(t, clean.force)
	clk.Advance(hour)
	assert.True(t, (<-conv.stops).force, "killed")
	assert.Nil(t, <-out)
	assert.Error(t, clean.ctx.Err(), "the clean stop's grace is spent")
}

// A conversation that doesn't exit when the drain forces it is reported
// ForceStopGrace later, and its forced Stop's context ends with the wait.
func TestAConversationThatWontExitIsReportedOnTheInjectedClock(t *testing.T) {
	t.Parallel()
	a := storedAgent(t)
	clk := fakeClocked(a)
	conv := newStopConv(true)
	s := &session{conv: conv, exited: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out := make(chan error, 1)
	go func() { out <- a.awaitExit(ctx, s) }()
	forced := <-conv.stops
	require.True(t, forced.force)
	clk.Advance(ForceStopGrace)
	<-forced.ctx.Done()
	assert.ErrorContains(t, <-out, "didn't exit when forced to stop")
}

// A conversation no agent will own whose events never end is reported
// ForceStopGrace after its forced stop.
func TestALateConversationWhoseEventsDontEndIsReportedOnTheInjectedClock(t *testing.T) {
	t.Parallel()
	clk := clock.NewFake(time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC))
	conv := newStopConv(false)
	out := make(chan error, 1)
	go func() { out <- stopLate(conv, clk) }()
	require.True(t, (<-conv.stops).force)
	clk.Advance(ForceStopGrace)
	assert.ErrorContains(t, <-out, "its events didn't end")
}
