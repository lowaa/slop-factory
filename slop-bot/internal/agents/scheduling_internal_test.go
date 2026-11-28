package agents

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// These test the scheduling rules over the manager's own bookkeeping, set up
// directly: the choices are made before anything touches a store or a
// process, so none is wanted.

func bareManager(maxLive int) *Manager {
	return &Manager{
		opts:     &Options{Config: &config.Config{Concurrency: config.Concurrency{MaxLive: maxLive}}},
		runners:  map[ident.AgentID]*runner{},
		starting: map[ident.TicketID]state.Pool{},
		streams:  map[ident.AgentID]int{},
	}
}

// idleConv is a conversation that exists, which is all parking asks of it.
type idleConv struct{ harness.Conversation }

func idleRunner(id ident.AgentID, since time.Time) *runner {
	return &runner{id: id, ticket: ident.TicketID("t-" + string(id)), conv: idleConv{}, st: state.StateIdle, since: since}
}

func TestOnlyPreparingAndOpenTicketsWantAnAgent(t *testing.T) {
	t.Parallel()
	m := bareManager(1)
	for _, st := range []tickets.Status{tickets.StatusInProgress, tickets.StatusDone, tickets.StatusCancelled, tickets.StatusDiscussion, tickets.StatusMisconfigured} {
		assert.False(t, m.wantsAgent(context.Background(), &tickets.Ticket{ID: "1", Status: st}), "%s", st)
	}
}

// Another of the user's machines' claim keeps a ticket from this one; this
// machine's own, or none, doesn't.
func TestATicketClaimedElsewhereIsntWorkableHere(t *testing.T) {
	t.Parallel()
	m := bareManager(1)
	m.opts.Machine = "here"
	open := func(by ident.MachineID) *tickets.Ticket {
		return &tickets.Ticket{ID: "1", Status: tickets.StatusOpen, ClaimedBy: by}
	}
	assert.True(t, m.workable(open("")))
	assert.True(t, m.workable(open("here")))
	assert.False(t, m.workable(open("there")))
	assert.False(t, m.wantsAgent(context.Background(), open("there")), "decided before any store is asked")
}

// What the feed has ready joins the event that woke the scheduler, each
// ticket once however many events it had, and the cursor to save is the
// last one's.
func TestTheSchedulerDrainsAndDedupesTheFeed(t *testing.T) {
	t.Parallel()
	feed := make(chan tickets.TicketEvent, 8)
	for i, id := range []ident.TicketID{"1", "2", "1", "1", "3"} {
		feed <- tickets.TicketEvent{Ticket: id, Cursor: tickets.Cursor(fmt.Sprint(i))}
	}
	s := &syncState{pending: map[ident.TicketID]bool{}}
	s.add(<-feed)
	assert.True(t, s.drain(feed), "the feed is still open")
	assert.Equal(t, map[ident.TicketID]bool{"1": true, "2": true, "3": true}, s.pending)
	assert.Equal(t, tickets.Cursor("4"), s.cursor)
	assert.True(t, s.unsaved)

	closed := make(chan tickets.TicketEvent)
	close(closed)
	assert.False(t, s.drain(closed), "a closed feed says so")

	busy := make(chan tickets.TicketEvent, feedDrainMax+1)
	for i := range feedDrainMax + 1 {
		busy <- tickets.TicketEvent{Ticket: "9", Cursor: tickets.Cursor(fmt.Sprint(i))}
	}
	assert.True(t, s.drain(busy))
	assert.Len(t, busy, 1, "one pass drains at most feedDrainMax")
}

func TestAStartForATicketThatAlreadyHasItsRunnerTakesNoSecondPlace(t *testing.T) {
	t.Parallel()
	m := bareManager(2)
	r := idleRunner("a", time.Time{})
	r.st = state.StateWorking // not parkable: a miscount would find no room
	m.runners[r.id] = r
	m.starting[r.ticket] = state.PoolNormal

	ok, victim := m.roomLocked("")

	assert.True(t, ok, "the one process is counted once, so the second place is free")
	assert.Nil(t, victim)
	assert.True(t, m.hasRunnerLocked(r.ticket))
	assert.False(t, m.hasRunnerLocked("other"))
}

func TestAnIdleTieGoesToTheLowerAgentId(t *testing.T) {
	t.Parallel()
	m := bareManager(1)
	since := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	// Enough of them that map order alone would pick the wrong one.
	for i := 9; i >= 0; i-- {
		r := idleRunner(ident.AgentID(fmt.Sprintf("agent-%d", i)), since)
		m.runners[r.id] = r
	}

	victim := m.victimLocked("")

	require.NotNil(t, victim)
	assert.Equal(t, ident.AgentID("agent-0"), victim.id)
}

func TestNothingStartsOnceTheManagerIsStopping(t *testing.T) {
	t.Parallel()
	m := bareManager(1)
	m.stopping = true
	var ran atomic.Bool

	started := m.goStart("1", state.PoolNormal, false, func(context.Context) { ran.Store(true) })

	assert.False(t, started)
	assert.Empty(t, m.starting, "no place was taken")
	m.starts.Wait()
	assert.False(t, ran.Load())
}

// lastingConv is a session that outlives the daemon, and counts being let go.
type lastingConv struct {
	idleConv
	closed atomic.Int32
}

func (l *lastingConv) Close() error             { l.closed.Add(1); return nil }
func (l *lastingConv) Held() []*harness.Message { return nil }

// A session whose process already exited has nothing to let go of: the
// daemon's stop leaves it be rather than closing it again and queueing what
// it held.
func TestStoppingAnAlreadyExitedLastingSessionLetsGoOfNothing(t *testing.T) {
	t.Parallel()
	conv := &lastingConv{}
	r := idleRunner("a", time.Time{})
	r.conv = conv
	r.exited = make(chan struct{})
	close(r.exited)

	require.NoError(t, r.shutdown(context.Background()))

	assert.Zero(t, conv.closed.Load())
	assert.True(t, r.stopping)
}
