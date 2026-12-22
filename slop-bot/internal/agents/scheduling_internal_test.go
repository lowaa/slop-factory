package agents

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// These test the scheduling rules over the manager's own bookkeeping, set up
// directly: the choices are made before anything touches a store or a
// process, so none is wanted.

func bareManager(t *testing.T, maxLive int) *Manager {
	cfg := &config.Config{Concurrency: config.Concurrency{MaxLive: maxLive}}
	m := newManager(&Options{Config: cfg, Concurrency: cfg, Clock: clock.Real{}, Logger: slog.New(slog.DiscardHandler)})
	m.slots.start() // as Start does
	t.Cleanup(m.slots.close)
	return m
}

// idleConv is a conversation that exists, which is all parking asks of it.
type idleConv struct{ harness.Conversation }

// runBy has m run a, wired over m's options as they are now.
func (a *agent) runBy(m *Manager) {
	m.wire()
	a.deps = m.agentDeps
}

// mgr is the Manager that runs a: its host, in every test that has one.
func (a *agent) mgr() *Manager { return a.deps.host.(*Manager) }

// rewire has a's Manager run it over its options as a test has just
// changed them.
func (a *agent) rewire() { a.runBy(a.mgr()) }

func idleAgent(id ident.AgentID, since time.Time) *agent {
	a := &agent{id: id, ticket: ident.TicketID("t-" + string(id)), pool: state.PoolNormal}
	a.status.Store(&agentfsm.Status{State: state.StateIdle, Since: since, Parkable: true, ConvUp: true})
	a.setSession(&session{conv: idleConv{}, exited: make(chan struct{})})
	return a
}

// track puts agents among the pool's live ones, as an adopted agent is.
func track(p *pool, agents ...*agent) {
	for _, a := range agents {
		p.agents[a.id], p.live[a.id] = a, a
	}
}

func TestOnlyPreparingAndOpenTicketsWantAnAgent(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 1)
	for _, st := range []tickets.Status{tickets.StatusDone, tickets.StatusCancelled, tickets.StatusMisconfigured} {
		assert.False(t, m.wantsAgent(context.Background(), &tickets.Ticket{ID: "1", Status: st}), "%s", st)
	}
}

// Work under way wants an agent only when a move stopped its last one;
// a move doesn't bring back a ticket that is over.
func TestAMovedTicketMidWorkIsWorkable(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 1)
	for _, st := range []tickets.Status{tickets.StatusInProgress, tickets.StatusDiscussion} {
		tk := &tickets.Ticket{ID: "1", Status: st}
		assert.False(t, m.workable(tk, false), "%s", st)
		assert.True(t, m.workable(tk, true), "%s", st)
		tk.BlockedBy = []tickets.TicketRef{{ID: "2"}}
		assert.True(t, m.workable(tk, true), "%s, blocked: its agent hears of the blockers", st)
	}
	for _, st := range []tickets.Status{tickets.StatusDone, tickets.StatusCancelled, tickets.StatusMisconfigured} {
		assert.False(t, m.workable(&tickets.Ticket{ID: "1", Status: st}, true), "%s", st)
	}
}

// Another of the user's machines' claim keeps a ticket from this one; this
// machine's own, or none, doesn't.
func TestATicketClaimedElsewhereIsntWorkableHere(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 1)
	m.opts.Machine = "here"
	open := func(by ident.MachineID) *tickets.Ticket {
		return &tickets.Ticket{ID: "1", Status: tickets.StatusOpen, ClaimedBy: by}
	}
	assert.True(t, m.workable(open(""), false))
	assert.True(t, m.workable(open("here"), false))
	assert.False(t, m.workable(open("there"), false))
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

func TestAStartForATicketThatAlreadyHasItsAgentTakesNoSecondPlace(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 2)
	r := idleAgent("a", time.Time{})
	r.status.Store(&agentfsm.Status{State: state.StateWorking, Active: true, ConvUp: true}) // not parkable: a miscount would find no room
	var ok, has, hasOther bool
	var victim *agent
	m.slots.do(func(p *pool) {
		track(p, r)
		p.holdStart(r.ticket, state.PoolNormal)

		ok, victim = p.room("", false)
		has, hasOther = p.hasRunner(r.ticket), p.hasRunner("other")
	})

	assert.True(t, ok, "the one process is counted once, so the second place is free")
	assert.Nil(t, victim)
	assert.True(t, has)
	assert.False(t, hasOther)
}

func TestAnIdleTieGoesToTheLowerAgentId(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 1)
	since := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	// Enough of them that map order alone would pick the wrong one.
	var victim *agent
	m.slots.do(func(p *pool) {
		for i := 9; i >= 0; i-- {
			track(p, idleAgent(ident.AgentID(fmt.Sprintf("agent-%d", i)), since))
		}
		victim = p.victim("", false)
	})

	require.NotNil(t, victim)
	assert.Equal(t, ident.AgentID("agent-0"), victim.id)
}

// An agent whose delivery has taken a slot is never parked: its turn is
// about to begin, though its machine hasn't heard so yet.
func TestAnAgentWhoseDeliveryTookASlotIsNotParked(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 1)
	a := idleAgent("a1", time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC))
	var victim *agent
	var parked bool
	m.slots.do(func(p *pool) {
		track(p, a)
		p.intents[a.id] = intentClaim
		victim = p.victim("", false)
		parked = p.park(a)
	})
	assert.Nil(t, victim)
	assert.False(t, parked)

	assert.True(t, m.slots.answer(a, intentClaim))
	m.slots.do(func(p *pool) { victim = p.victim("", false) })
	assert.Equal(t, a, victim, "once the machine has the delivery's outcome")
}

func TestNothingStartsOnceTheManagerIsStopping(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 1)
	require.True(t, m.slots.beginStop())
	var ran atomic.Bool

	started := m.goStart("1", state.PoolNormal, admitHeld, func(context.Context) { ran.Store(true) })

	assert.False(t, started)
	assert.False(t, m.isStarting("1"), "no place was taken")
	m.starts.Wait()
	assert.False(t, ran.Load())
}

// lastingConv is a session that outlives the daemon, and counts being let go.
type lastingConv struct {
	idleConv
	closed atomic.Int32
}

func (l *lastingConv) Close() error                    { l.closed.Add(1); return nil }
func (l *lastingConv) Held() []*harness.Message        { return nil }
func (l *lastingConv) Undelivered() []*harness.Message { return nil }

// A session whose process already exited has nothing to let go of: the
// daemon's stop leaves it be rather than closing it again and queueing what
// it held.
func TestLettingGoOfAnAlreadyExitedLastingSessionLetsGoOfNothing(t *testing.T) {
	t.Parallel()
	conv := &lastingConv{}
	a := idleAgent("a", time.Time{})
	exited := make(chan struct{})
	close(exited)
	a.setSession(&session{conv: conv, caps: harness.Capabilities{OutlivesDaemon: true}, exited: exited})

	// A nil work would panic were anything scheduled on it.
	a.letGo(nil)

	assert.Zero(t, conv.closed.Load())
}

// A lasting session is let go of once, whether its machine's Shutdown or
// the drain itself gets there first: the drain doesn't wait on the machine,
// which a delivery may hold up, to let a person's session go. Anything else
// isn't the drain's to let go of: it is stopped, or forced.
func TestALastingSessionIsLetGoOfOnceByWhicheverComesFirst(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 4)
	m.opts.Logger = slog.New(slog.DiscardHandler)
	m.opts.State = openState(t, clock.Real{})
	conv := &lastingConv{}
	a := idleAgent("a", time.Time{})
	a.runBy(m)
	s := &session{conv: conv, caps: harness.Capabilities{OutlivesDaemon: true}, exited: make(chan struct{})}

	assert.True(t, a.letGoLasting(context.Background(), s))
	assert.True(t, a.letGoLasting(context.Background(), s))
	assert.Equal(t, int32(1), conv.closed.Load())

	other := &session{conv: &lastingConv{}, exited: make(chan struct{})}
	assert.False(t, a.letGoLasting(context.Background(), other), "a session that ends with the daemon")
}

// Two idle agents asking for the one slot at once: one takes it, the other
// joins the queue, whichever comes first.
func TestTwoTakersOfTheLastSlotGetOneBetweenThem(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 4)
	m.cfg().Concurrency.MaxActive = 1
	m.opts.State = openState(t, clock.Real{})
	m.queue = m.opts.State.Queue
	m.opts.Logger = slog.New(slog.DiscardHandler)
	a, b := idleAgent("a", time.Time{}), idleAgent("b", time.Time{})
	m.slots.do(func(p *pool) { track(p, a, b) })

	took := make(chan bool, 2)
	for _, r := range []*agent{a, b} {
		go func() { ok, _ := m.slots.takeSlot(r); took <- ok }()
	}
	first, second := <-took, <-took

	assert.NotEqual(t, first, second, "exactly one took it")
	assert.Len(t, m.slots.waiting(), 1, "the other waits in the queue")
}

// Once the slotScheduler has ended (everything Stop stopped has gone), a
// request is refused at once rather than waiting on a loop that is gone.
// An agent whose start is still in flight can be in its turn already (a
// resume, delivering): it takes one slot, not two, or the pool would turn
// away an agent it has room for.
func TestAnAgentInATurnWhoseStartIsInFlightTakesOneSlot(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 4)
	m.opts.Concurrency.(*config.Config).Concurrency.MaxActive = 2
	a := idleAgent("a1", t0Park)
	a.status.Store(&agentfsm.Status{State: state.StateWorking, Active: true, Turning: true, ConvUp: true})
	var one, two bool
	m.slots.do(func(p *pool) {
		track(p, a)
		p.holdStart(a.ticket, a.pool)
		one = p.slotFree(state.PoolNormal, "", "")
		p.holdStart("another", state.PoolNormal)
		two = p.slotFree(state.PoolNormal, "", "")
	})
	assert.True(t, one, "one of two slots taken")
	assert.False(t, two, "both taken")
}

func TestARequestAfterTheSlotSchedulerEndsIsRefused(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 1)
	m.slots.close()

	assert.False(t, m.slots.do(func(*pool) { t.Error("ran after the loop ended") }))
	_, ok := m.runner("a")
	assert.False(t, ok)
	assert.True(t, m.slots.stopping(), "nothing starts")
	assert.False(t, m.slots.beginStop(), "a second Stop waits for the first")
}

// An agent being parked that is sent a message (a tell that found it
// running just before its machine had the park) queues for a slot: the queue
// place has it resumed for the message, which would otherwise wait for good.
// A slot it carried from a hand-back isn't spent by the refusal.
func TestAMessageForAnAgentBeingParkedQueuesIt(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 4)
	m.cfg().Concurrency.MaxActive = 1
	m.opts.State = openState(t, clock.Real{})
	m.queue = m.opts.State.Queue
	m.opts.Logger = slog.New(slog.DiscardHandler)
	r := idleAgent("a", time.Time{})
	r.status.Store(&agentfsm.Status{State: state.StateIdle, Parking: true, HoldsSlot: true, ConvUp: true}) // as pool.park leaves it

	took, carried := m.slots.takeSlot(r)

	assert.False(t, took)
	assert.False(t, carried)
	assert.Equal(t, []ident.AgentID{"a"}, m.slots.waiting())
	assert.False(t, m.slots.claimed(r.id), "the carried slot isn't spent")
}

// An agent the pool has chosen to park, before its machine has the park,
// takes no slot for a message: it is queued for one, so its message
// resumes it once it is parked.
func TestAnAgentThePoolIsParkingQueuesForItsMessage(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 4)
	m.cfg().Concurrency.MaxActive = 2 // a slot is free
	m.opts.State = openState(t, clock.Real{})
	m.queue = m.opts.State.Queue
	m.opts.Logger = slog.New(slog.DiscardHandler)
	r := idleAgent("a", time.Time{})
	m.slots.do(func(p *pool) {
		track(p, r)
		require.True(t, p.park(r))
	})

	took, _ := m.slots.takeSlot(r)
	assert.False(t, took, "its machine still says parkable, but the pool is parking it")
	assert.Equal(t, []ident.AgentID{"a"}, m.slots.waiting())
	assert.False(t, m.slots.claimed(r.id))
}

// An agent that has ended takes no live place again (a resume that landed
// after its end), and leaves none behind once its actor has gone.
func TestAnEndedAgentHoldsNoLivePlace(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 4)
	a := idleAgent("a", time.Time{})
	m.slots.do(func(p *pool) { track(p, a) })
	a.status.Store(&agentfsm.Status{State: state.StateDone, Ended: true})
	m.slots.forget(a.id)

	assert.False(t, m.slots.adopt(a), "a late resume is refused")
	_, live := m.slots.runner(a.id)
	assert.False(t, live)

	m.slots.do(func(p *pool) { p.live[a.id] = a })
	m.slots.drop(a)
	_, live = m.slots.runner(a.id)
	assert.False(t, live, "dropped with its actor")
}

// One stopping for good (ending) is neither given a slot nor queued for one:
// a queue place would resume an agent that has finished.
func TestAMessageForAnEndingAgentTakesNoQueuePlace(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 4)
	m.opts.State = openState(t, clock.Real{})
	m.queue = m.opts.State.Queue
	m.opts.Logger = slog.New(slog.DiscardHandler)
	r := idleAgent("a", time.Time{})
	r.status.Store(&agentfsm.Status{State: state.StateIdle, Ending: true})

	took, _ := m.slots.takeSlot(r)

	assert.False(t, took)
	assert.Empty(t, m.slots.waiting())
}

// A Start that fails ends the slotScheduler: nothing will Stop the Manager.
func TestAFailedStartEndsTheSlotScheduler(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 1)
	st := openState(t, clock.Real{})
	require.NoError(t, st.Close())
	m.opts.State = st

	require.Error(t, m.Start(context.Background()))

	assert.False(t, m.slots.do(func(*pool) {}), "the loop has ended")
}

// A Manager made but never started (an earlier component failed to start)
// runs no slotScheduler goroutine, even when asked something before Start
// (the status route can come first), and closing it refuses requests.
func TestAnUnstartedManagerRunsNoSlotScheduler(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{}
	m := newManager(&Options{Config: cfg, Concurrency: cfg})
	assert.Empty(t, m.PoolUsage()[0].Active, "asked before Start")
	assert.False(t, m.slots.started)

	m.slots.close()
	assert.False(t, m.slots.do(func(*pool) { t.Error("ran after close") }))
	assert.False(t, m.slots.started)
}

// heldQueue holds the first slot queue write until release is closed.
type heldQueue struct {
	slotQueueStore
	once             sync.Once
	entered, release chan struct{}
}

func (h *heldQueue) PushFront(ctx context.Context, pl state.Pool, ticket ident.TicketID) error {
	h.once.Do(func() {
		close(h.entered)
		<-h.release
	})
	return h.slotQueueStore.PushFront(ctx, pl, ticket)
}

// A slot queue write that state.db is slow to take holds up only the
// request that made it: the slotScheduler goes on serving the rest.
func TestASlowQueueWriteHoldsUpNoOtherRequest(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 4)
	m.cfg().Concurrency.MaxActive = 1
	m.opts.State = openState(t, clock.Real{})
	m.opts.Logger = slog.New(slog.DiscardHandler)
	held := &heldQueue{slotQueueStore: m.opts.State.Queue, entered: make(chan struct{}), release: make(chan struct{})}
	m.queue = held
	busy, waiting := idleAgent("busy", time.Time{}), idleAgent("waiting", time.Time{})
	busy.status.Store(&agentfsm.Status{State: state.StateWorking, Active: true, ConvUp: true, Turning: true})
	m.slots.do(func(p *pool) { track(p, busy, waiting) })

	took := make(chan bool, 1)
	go func() { ok, _ := m.slots.takeSlot(waiting); took <- ok }()
	<-held.entered

	assert.Equal(t, []ident.AgentID{"waiting"}, m.slots.waiting(), "served while the write is held")
	close(held.release)
	assert.False(t, <-took)
}

// A queue write state.db won't take holds the flush on close no longer
// than flushGrace: a contended store can't hold the drain up for ever.
func TestTheQueueWritersFlushIsBounded(t *testing.T) {
	t.Parallel()
	clk := clock.NewFake(time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC))
	w := newQueueWriter(clk)
	entered := make(chan struct{})
	written := w.add(func(ctx context.Context) {
		close(entered)
		<-ctx.Done()
	})
	<-entered

	closed := make(chan struct{})
	go func() { w.close(); close(closed) }()
	clk.BlockUntil(2) // the write's own deadline, and close's grace
	clk.Advance(flushGrace)
	<-closed
	<-written
}

func TestBackgroundQueueAndParkingPriority(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 2)
	m.cfg().Concurrency.MaxActive = 1
	normal, bg := idleAgent("normal", time.Time{}), idleAgent("background", t0Park)
	tk := &tickets.Ticket{ID: bg.ticket, Background: true}
	require.True(t, m.background.note(tk))
	m.slots.do(func(p *pool) {
		track(p, normal, bg)
		assert.Same(t, bg, p.victim("", false), "background parks first even when the normal agent has waited longer")
		p.queue = []slotWait{{agent: bg.id, ticket: bg.ticket, pool: bg.pool}}
		ok, victim := p.admit(normal.pool, normal.ticket)
		assert.True(t, ok)
		assert.Same(t, bg, victim, "a queued background agent must release a needed process")
		p.queue = append(p.queue, slotWait{agent: normal.id, ticket: normal.ticket, pool: normal.pool})
		assert.True(t, p.waits(bg.pool, bg.id, bg.ticket, bg.harness))
		assert.False(t, p.waits(normal.pool, normal.id, normal.ticket, normal.harness))
		p.queue = nil
		delete(p.live, bg.id)
		assert.Nil(t, p.victim("", true), "a background start cannot park a normal agent")
	})
	tk.Background = false
	assert.True(t, m.background.note(tk))
	assert.False(t, m.background.has(tk.ID))
}

func TestBackgroundCapIsPerHarnessAndOnlyCountsWeeklyWindows(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 1)
	clk := clock.NewFake(t0Park)
	m.opts.Clock = clk
	m.cfg().Concurrency.Background.MaxWeeklyUsage = 65
	m.opts.State = openState(t, clk)
	ctx := t.Context()
	m.reportLimit(ctx, "first", &harness.Limit{Window: "short", UsedPercent: 80})
	m.reportLimit(ctx, "first", &harness.Limit{Window: "week", Weekly: true, UsedPercent: 64})
	_, held := m.cappedUntil("first")
	assert.False(t, held)
	reset := clk.Now().Add(time.Hour)
	m.reportLimit(ctx, "first", &harness.Limit{Window: "week", Weekly: true, UsedPercent: 65, ResetsAt: reset})
	_, held = m.cappedUntil("second")
	assert.False(t, held)
	m.limits = newLimits()
	require.NoError(t, m.loadLimits(ctx))
	until, held := m.cappedUntil("first")
	assert.True(t, held)
	assert.Equal(t, reset, until)
	clk.Advance(time.Hour)
	_, held = m.cappedUntil("first")
	assert.False(t, held)
}

func TestBackgroundHandBackAndRepeatedDeliveriesWaitForScheduler(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 2)
	m.cfg().Concurrency.MaxActive = 1
	m.cfg().Concurrency.Background.MaxWeeklyUsage = 80
	m.opts.State = openState(t, clock.Real{})
	m.queue = m.opts.State.Queue
	a := idleAgent("audit", time.Time{})
	a.status.Store(&agentfsm.Status{State: state.StateIdle, HoldsSlot: true, ConvUp: true})
	m.background.note(&tickets.Ticket{ID: a.ticket, Background: true})
	m.slots.do(func(p *pool) { track(p, a) })
	m.reportLimit(t.Context(), a.harness, &harness.Limit{Window: "week", Weekly: true, UsedPercent: 80})
	took, _ := m.slots.takeSlot(a)
	require.False(t, took, "a carried slot cannot bypass the cap")
	assert.False(t, m.canServeBackground(a.id))
	m.reportLimit(t.Context(), a.harness, &harness.Limit{Window: "week", Weekly: true, UsedPercent: 79})
	took, _ = m.slots.takeSlot(a)
	assert.False(t, took, "another message cannot jump a new normal ticket before evaluation")
	require.True(t, m.canServeBackground(a.id))
	took, _ = m.slots.takeSlot(a)
	assert.True(t, took)
}
