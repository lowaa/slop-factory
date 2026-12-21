package agentstore_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	clock "github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/go-statechart"
	"github.com/lowaa/go-statechart/chartactor"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentstore"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

const (
	agentID  ident.AgentID  = "a-1"
	ticketID ident.TicketID = "T-1"
)

var t0 = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

func now() agentfsm.When { return agentfsm.When{At: t0} }

// testBackoff is short to cap, so a test sees the cap after a few tries.
var testBackoff = agentstore.Backoff{First: time.Second, Max: 4 * time.Second}

type actor = chartactor.Actor[agentfsm.State, agentfsm.Kind, agentfsm.Event, *agentfsm.Ctx, agentfsm.Effect]

// fixture is one agent's machine run by an actor with the store as its
// commit hook, over a real state.db. The actor has no runner: the effects
// are dropped, and only the record is under test.
type fixture struct {
	t      *testing.T
	db     *sqlitex.DB
	state  *state.State
	timers *timers
	logs   *logs
	store  *agentstore.Store
	actor  *actor
	ran    chan error
}

// newFixture starts an agent recorded in recorded, its machine restored
// into that leaf, or started from Spawned when recorded is starting.
func newFixture(t *testing.T, recorded state.AgentState, with func(c *agentfsm.Ctx)) *fixture {
	t.Helper()
	return newFixtureWith(t, recorded, with, nil)
}

// newFixtureWith is newFixture with opts set on the store's options.
func newFixtureWith(t *testing.T, recorded state.AgentState, with func(c *agentfsm.Ctx), opts func(o *agentstore.Options, st *state.State)) *fixture {
	t.Helper()
	db := sqlitextest.Open(t, state.Migrations())
	st := state.New(db, clock.NewFake(t0))
	ctx := context.Background()
	_, err := st.Agents.Create(ctx, &state.NewAgent{
		ID: agentID, Ticket: ticketID, Harness: "claude-code", Driver: "rpc", Pool: state.PoolNormal,
		State: state.StateStarting, TokenHash: strings.Repeat("0", 64),
	})
	require.NoError(t, err)
	if recorded != state.StateStarting {
		_, err = st.Agents.SetState(ctx, &state.Transition{Agent: agentID, To: recorded, Reason: "set up"})
		require.NoError(t, err)
	}

	f := &fixture{t: t, db: db, state: st, timers: &timers{}, logs: &logs{}, ran: make(chan error, 1)}
	def, err := agentfsm.NewDefinition()
	require.NoError(t, err)
	o := &agentstore.Options{
		Agents: st.Agents, Definition: def, Logger: slog.New(slog.NewTextHandler(f.logs, nil)),
		Recorded: agentfsm.Persisted{State: recorded}, Backoff: testBackoff,
	}
	if opts != nil {
		opts(o, st)
	}
	f.store, err = agentstore.New(o)
	require.NoError(t, err)

	c := &agentfsm.Ctx{ID: agentID, Ticket: ticketID, Policy: agentfsm.Policy{Nudges: 3}}
	if with != nil {
		with(c)
	}
	var m *agentfsm.Machine
	if recorded == state.StateStarting {
		m = def.New(c, nil)
	} else {
		leaf, ok := agentfsm.FromAgentState(recorded)
		require.True(t, ok)
		snap, err := def.Complete(&statechart.Snapshot[agentfsm.State]{Leaves: []agentfsm.State{leaf}})
		require.NoError(t, err)
		m, err = def.Restore(c, snap, nil)
		require.NoError(t, err)
	}
	m.OnCommit(f.store.Commit)
	f.actor = chartactor.New(&chartactor.Config[agentfsm.State, agentfsm.Kind, agentfsm.Event, *agentfsm.Ctx, agentfsm.Effect]{
		Machine: m, Start: agentfsm.Spawned{When: now()}, Clock: f.timers, AfterEvent: f.store.AfterEvent,
	})
	go func() { f.ran <- f.actor.Run(context.Background()) }()
	t.Cleanup(func() { f.close() })
	f.sync()
	return f
}

// close closes the actor and waits for everything it started.
func (f *fixture) close() {
	f.t.Helper()
	require.NoError(f.t, f.actor.Close(context.Background()))
	<-f.actor.Done()
}

// sync waits for everything posted before it, and for any rewrite already
// queued, to be handled: the actor takes them in order.
func (f *fixture) sync() {
	f.t.Helper()
	require.NoError(f.t, f.actor.Inspect(context.Background(), func(statechart.View[agentfsm.State], *agentfsm.Ctx) {}))
}

// fire posts ev and waits for it to be handled.
func (f *fixture) fire(ev agentfsm.Event) {
	f.t.Helper()
	require.NoError(f.t, f.actor.Post(context.Background(), ev))
	f.sync()
}

// conv is the stamp of the running conversation's events.
func (f *fixture) conv() agentfsm.Conv {
	f.t.Helper()
	gen := 0
	require.NoError(f.t, f.actor.Inspect(context.Background(), func(_ statechart.View[agentfsm.State], c *agentfsm.Ctx) {
		gen, _ = c.Gens.Gen(agentfsm.GenConv)
	}))
	return agentfsm.Conv{When: now(), Gen: gen}
}

// leaf is the machine's Activity leaf, as memory has it.
func (f *fixture) leaf() agentfsm.State {
	f.t.Helper()
	var leaf agentfsm.State
	require.NoError(f.t, f.actor.Inspect(context.Background(), func(v statechart.View[agentfsm.State], _ *agentfsm.Ctx) {
		for _, s := range v.Configuration() {
			if _, ok := agentfsm.ToAgentState(s); ok {
				leaf = s
			}
		}
	}))
	return leaf
}

// rewrite fires the one rewrite scheduled, and waits for it to run.
func (f *fixture) rewrite() {
	f.t.Helper()
	f.timers.fire(f.t)
	f.sync()
}

func (f *fixture) record() *state.Agent {
	f.t.Helper()
	a, err := f.state.Agents.Get(context.Background(), agentID)
	require.NoError(f.t, err)
	return a
}

func (f *fixture) history() []state.StateChange {
	f.t.Helper()
	h, err := f.state.Agents.History(context.Background(), agentID)
	require.NoError(f.t, err)
	return h
}

// stateEvents are the agent.state events in the log.
func (f *fixture) stateEvents() []api.StatePayload {
	f.t.Helper()
	evs, err := f.state.Events.ReadAfter(context.Background(), 0, 0)
	require.NoError(f.t, err)
	var out []api.StatePayload
	for _, ev := range evs {
		if ev.Type != state.EventType(api.EventState) {
			continue
		}
		assert.Equal(f.t, agentID, ev.Agent)
		assert.Equal(f.t, ticketID, ev.Ticket)
		var p api.StatePayload
		require.NoError(f.t, json.Unmarshal(ev.Payload, &p))
		out = append(out, p)
	}
	return out
}

// failWrites makes every write to the agents table fail, until the
// returned func lets them through again.
func (f *fixture) failWrites() (heal func()) {
	f.t.Helper()
	// A record is the agent's state and its run, in two tables.
	for _, table := range []string{"agents", "agent_runs"} {
		require.NoError(f.t, sqlitextest.Exec(f.t, f.db, "CREATE TRIGGER inject_failure_"+table+" BEFORE UPDATE ON "+table+
			" BEGIN SELECT RAISE(ABORT, 'injected failure'); END"))
	}
	return func() {
		for _, table := range []string{"agents", "agent_runs"} {
			require.NoError(f.t, sqlitextest.Exec(f.t, f.db, "DROP TRIGGER inject_failure_"+table))
		}
	}
}

// timers is the actor's clock: it fires a timer only when the test says.
type timers struct {
	mu      sync.Mutex
	pending []*timer
}

type timer struct {
	c *timers
	d time.Duration
	f func()
}

func (c *timers) AfterFunc(d time.Duration, f func()) chartactor.Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &timer{c: c, d: d, f: f}
	c.pending = append(c.pending, t)
	return t
}

func (t *timer) Stop() bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	for i, p := range t.c.pending {
		if p == t {
			t.c.pending = append(t.c.pending[:i], t.c.pending[i+1:]...)
			return true
		}
	}
	return false
}

// waits are the pending timers' durations.
func (c *timers) waits() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]time.Duration, len(c.pending))
	for i, p := range c.pending {
		out[i] = p.d
	}
	return out
}

// fire runs the one pending timer's call.
func (c *timers) fire(t *testing.T) {
	t.Helper()
	c.mu.Lock()
	pending := c.pending
	c.pending = nil
	c.mu.Unlock()
	require.Len(t, pending, 1, "one timer pending")
	pending[0].f()
}

// logs is the store's log, as text.
type logs struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// A move is written with its reason, in one row with what the agent
// declared, and its state event goes with it: the machine's start, which
// state.db recorded when it made the agent, writes nothing.
func TestAMoveIsRecordedWithItsEvent(t *testing.T) {
	t.Parallel()
	f := newFixture(t, state.StateStarting, nil)
	assert.Len(t, f.history(), 1, "the start is the agent's creation")

	f.fire(agentfsm.TurnStarted{Conv: f.conv()})

	assert.Equal(t, state.StateWorking, f.record().State)
	h := f.history()
	require.Len(t, h, 2)
	assert.Equal(t, "turn started", h[1].Reason)
	assert.Equal(t, []api.StatePayload{{From: "starting", To: "working", Reason: "turn started"}}, f.stateEvents())
	assert.Empty(t, f.timers.waits(), "nothing to write again")
}

// What the agent declares is written as it declares it, in its state's row,
// with no move or event.
func TestADeclarationIsRecordedWithoutAMove(t *testing.T) {
	t.Parallel()
	f := newFixture(t, state.StateIdle, func(c *agentfsm.Ctx) { c.Gens.Arm(agentfsm.GenConv) })

	f.fire(agentfsm.Declare{When: now(), Decl: agentfsm.DeclMerge, Summary: "PR 4"})

	rec := f.record()
	assert.Equal(t, state.StateIdle, rec.State)
	assert.Equal(t, string(agentfsm.DeclMerge), rec.Declared)
	assert.Equal(t, "PR 4", rec.DeclaredSummary)
	assert.Len(t, f.history(), 2, "no move")
	assert.Empty(t, f.stateEvents())
}

// A hand-back's carried slot is written with the move that carries it.
func TestACarriedSlotIsRecordedWithItsMove(t *testing.T) {
	t.Parallel()
	f := newFixture(t, state.StateIdle, func(c *agentfsm.Ctx) {
		c.Gens.Arm(agentfsm.GenConv)
		c.Caps = harness.Capabilities{OutlivesDaemon: true, Joinable: true}
	})
	f.fire(agentfsm.Attach{When: now(), Call: 5, Holder: "cli", Plan: agentfsm.PlanJoin, LeaseTaken: true})
	require.Equal(t, state.StateAttached, f.record().State)

	f.fire(agentfsm.HandBack{When: now(), Call: 4, Holder: "cli", Why: "detached"})

	rec := f.record()
	assert.Equal(t, state.StateIdle, rec.State)
	assert.True(t, rec.HoldsSlot)
	assert.Equal(t, []api.StatePayload{
		{From: "idle", To: "attached", Reason: "attached: cli"},
		{From: "attached", To: "idle", Reason: "handed back: detached"},
	}, f.stateEvents())
}

// A move whose record fails is made all the same, and its record written
// again later with no move to follow it: an idle agent may not move for
// hours, and a restart meanwhile would go by the stale record. The event
// goes with the write, never without it.
func TestAFailedRecordIsWrittenAgainWithoutAnotherMove(t *testing.T) {
	t.Parallel()
	f := newFixture(t, state.StateStarting, nil)
	heal := f.failWrites()

	f.fire(agentfsm.TurnStarted{Conv: f.conv()})

	assert.Equal(t, agentfsm.Working, f.leaf(), "the machine carried on")
	assert.Equal(t, state.StateStarting, f.record().State)
	assert.Empty(t, f.stateEvents())
	assert.Equal(t, []time.Duration{time.Second}, f.timers.waits())
	assert.Contains(t, f.logs.String(), "level=WARN")

	heal()
	f.rewrite()

	assert.Equal(t, state.StateWorking, f.record().State)
	assert.Equal(t, "turn started", f.history()[1].Reason)
	assert.Equal(t, []api.StatePayload{{From: "starting", To: "working", Reason: "turn started"}}, f.stateEvents())
	assert.Empty(t, f.timers.waits(), "written: nothing more to try")
}

// The log says a move exactly when state.db makes it: each agent.state
// event goes in the transaction that moves the row, and its history row
// with it. A write that fails takes its event with it, for the rewrite; a
// step that leaves the row's state as it was, a move back or the context
// alone, logs nothing, as the log never said the agent left.
func TestAnEventIsLoggedExactlyWhenTheRecordMoves(t *testing.T) {
	t.Parallel()
	idle := func(c *agentfsm.Ctx) { c.Gens.Arm(agentfsm.GenConv) }
	type step func(f *fixture)
	turn := func(f *fixture) { f.fire(agentfsm.TurnStarted{Conv: f.conv()}) }
	settle := func(asks bool) step {
		return func(f *fixture) {
			f.fire(agentfsm.TurnEnded{Conv: f.conv(), Outcome: harness.TurnCompleted})
			f.fire(agentfsm.SettleFacts{When: now(), Gen: f.settleGen(), OpenAsks: asks})
		}
	}
	declare := func(f *fixture) { f.fire(agentfsm.Declare{When: now(), Decl: agentfsm.DeclMerge, Summary: "PR 4"}) }
	for name, c := range map[string]struct {
		recorded state.AgentState
		with     func(c *agentfsm.Ctx)
		// failing are the steps taken while state.db refuses the writes;
		// then the rewrite, if one is scheduled, and after the steps.
		failing, after []step
		state          state.AgentState
		decl           agentfsm.Declared
		events         []api.StatePayload
	}{
		"a move": {
			recorded: state.StateIdle, with: idle, after: []step{turn},
			state: state.StateWorking, events: []api.StatePayload{{From: "idle", To: "working", Reason: "turn started"}},
		},
		"the context alone": {
			recorded: state.StateIdle, with: idle, after: []step{declare},
			state: state.StateIdle, decl: agentfsm.DeclMerge,
		},
		"a failed move, written again": {
			recorded: state.StateStarting, failing: []step{turn},
			state: state.StateWorking, events: []api.StatePayload{{From: "starting", To: "working", Reason: "turn started"}},
		},
		"failed moves in a row, the last written": {
			recorded: state.StateStarting, failing: []step{turn, settle(true)},
			state: state.StateWaitingUser, events: []api.StatePayload{{From: "starting", To: "waiting_user", Reason: "asked the user"}},
		},
		"a failed move, then back to the record": {
			recorded: state.StateIdle, with: idle, failing: []step{turn, settle(false)},
			state: state.StateIdle,
		},
		"a failed move, back with new context": {
			recorded: state.StateIdle, with: idle, failing: []step{turn, settle(false), declare},
			state: state.StateIdle, decl: agentfsm.DeclMerge,
		},
		"a failed context change, written again": {
			recorded: state.StateIdle, with: idle, failing: []step{declare},
			state: state.StateIdle, decl: agentfsm.DeclMerge,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var cleaned atomic.Int32
			f := newFixtureWith(t, c.recorded, c.with, func(o *agentstore.Options, _ *state.State) {
				o.OnClean = func() { cleaned.Add(1) }
			})
			before := len(f.history())
			if len(c.failing) > 0 {
				heal := f.failWrites()
				for _, s := range c.failing {
					s(f)
				}
				assert.Empty(t, f.stateEvents(), "nothing logged while state.db has none of it")
				heal()
				if len(f.timers.waits()) > 0 {
					f.rewrite()
					assert.Equal(t, int32(1), cleaned.Load(), "told the record is clean")
				}
			}
			for _, s := range c.after {
				s(f)
			}

			rec := f.record()
			assert.Equal(t, c.state, rec.State)
			assert.Equal(t, string(c.decl), rec.Declared)
			assert.Equal(t, c.events, f.stateEvents())
			var moves []api.StatePayload
			for _, h := range f.history()[before:] {
				moves = append(moves, api.StatePayload{From: string(h.From), To: string(h.To), Reason: h.Reason})
			}
			assert.Equal(t, c.events, moves, "an event for each history row, and only those")
			assert.Empty(t, f.timers.waits(), "nothing left to write")
		})
	}
}

// settleGen is the generation of the turn's end being settled.
func (f *fixture) settleGen() int {
	f.t.Helper()
	gen := 0
	require.NoError(f.t, f.actor.Inspect(context.Background(), func(_ statechart.View[agentfsm.State], c *agentfsm.Ctx) {
		gen, _ = c.Gens.Gen(agentfsm.GenSettle)
	}))
	return gen
}

// The rewrite backs off, doubling to its cap, while state.db refuses it,
// and starts from the beginning after a write gets through.
func TestTheRewriteBacksOff(t *testing.T) {
	t.Parallel()
	f := newFixture(t, state.StateStarting, nil)
	heal := f.failWrites()
	f.fire(agentfsm.TurnStarted{Conv: f.conv()})

	var waits []time.Duration
	for range 4 {
		waits = append(waits, f.timers.waits()...)
		f.rewrite()
	}
	assert.Equal(t, []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 4 * time.Second}, waits)

	heal()
	f.rewrite()
	require.Equal(t, state.StateWorking, f.record().State)

	heal = f.failWrites()
	defer heal()
	f.fire(agentfsm.HarnessExited{Conv: f.conv(), Code: 1})
	assert.Equal(t, []time.Duration{time.Second}, f.timers.waits(), "a new failure starts again")
}

// A later move whose write gets through writes the whole record, the moves
// that failed before it included, and the rewrite is called off. Its event
// is from the state state.db had.
func TestALaterMoveWritesOverAFailedOne(t *testing.T) {
	t.Parallel()
	f := newFixture(t, state.StateStarting, nil)
	heal := f.failWrites()
	f.fire(agentfsm.TurnStarted{Conv: f.conv()})
	heal()

	f.fire(agentfsm.HarnessExited{Conv: f.conv(), Code: 3})

	assert.Equal(t, state.StateCrashed, f.record().State)
	assert.Len(t, f.history(), 2, "one move, written once")
	assert.Equal(t, []api.StatePayload{{From: "starting", To: "crashed", Reason: "exit non-zero: 3"}}, f.stateEvents())
	assert.Empty(t, f.timers.waits(), "the rewrite is called off")
}

// A failure after the record was put right backs off from the start, though
// the rewrite for the earlier one had backed off further.
func TestAFailureAfterARecoveryBacksOffFromTheStart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, state.StateStarting, nil)
	heal := f.failWrites()
	f.fire(agentfsm.TurnStarted{Conv: f.conv()})
	f.rewrite()
	require.Equal(t, []time.Duration{2 * time.Second}, f.timers.waits())
	heal()
	f.fire(agentfsm.HarnessExited{Conv: f.conv(), Code: 3})

	heal = f.failWrites()
	defer heal()
	f.fire(agentfsm.GiveUp{When: now(), Why: "crashed"})

	assert.Equal(t, []time.Duration{time.Second}, f.timers.waits())
}

// A rewrite whose timer went off just as a commit wrote the record finds
// nothing to do: it was for a record since put right.
func TestARewriteDueAsTheRecordIsWrittenDoesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, state.StateStarting, nil)
	heal := f.failWrites()
	f.fire(agentfsm.TurnStarted{Conv: f.conv()})
	heal()
	conv := f.conv()

	// Hold the actor, so the exit is queued before the rewrite fires.
	held, release, inspected := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		inspected <- f.actor.Inspect(context.Background(), func(statechart.View[agentfsm.State], *agentfsm.Ctx) {
			close(held)
			<-release
		})
	}()
	<-held
	require.NoError(t, f.actor.Post(context.Background(), agentfsm.HarnessExited{Conv: conv, Code: 3}))
	f.timers.fire(t)
	close(release)
	require.NoError(t, <-inspected)
	f.sync()

	assert.Equal(t, state.StateCrashed, f.record().State)
	assert.Len(t, f.history(), 2)
	assert.Empty(t, f.timers.waits())
}

// A record that failed, then went back to what state.db holds, has nothing
// to write.
func TestARecordPutBackLeavesNothingToWrite(t *testing.T) {
	t.Parallel()
	f := newFixture(t, state.StateIdle, func(c *agentfsm.Ctx) { c.Gens.Arm(agentfsm.GenConv) })
	heal := f.failWrites()
	defer heal()
	f.fire(agentfsm.Declare{When: now(), Decl: agentfsm.DeclAsk, Summary: "which?"})
	f.fire(agentfsm.Declare{When: now()})

	assert.Empty(t, f.timers.waits(), "nothing to try again")
	assert.Equal(t, 1, bytes.Count([]byte(f.logs.String()), []byte("level=WARN")), "only the first failed")
}

// An ended agent's last move that fails is written again: a restart going
// by the stale record would resume an agent whose ticket is done.
func TestAFailedFinalRecordIsWrittenAgain(t *testing.T) {
	t.Parallel()
	f := newFixture(t, state.StateIdle, nil)
	heal := f.failWrites()

	f.fire(agentfsm.End{When: now(), Reason: agentfsm.EndCancelled})
	require.Equal(t, agentfsm.Done, f.leaf())
	require.Equal(t, state.StateIdle, f.record().State)

	heal()
	f.rewrite()

	rec := f.record()
	assert.Equal(t, state.StateDone, rec.State)
	assert.NotNil(t, rec.EndedAt)
	assert.Equal(t, []api.StatePayload{{From: "idle", To: "done", Reason: agentfsm.EndCancelled}}, f.stateEvents())
}

// A give-up is recorded as one, so the ticket's work isn't taken for a
// person's.
func TestAGiveUpIsRecordedAsOne(t *testing.T) {
	t.Parallel()
	f := newFixture(t, state.StateCrashed, func(c *agentfsm.Ctx) { c.Recovering = true })

	f.fire(agentfsm.GiveUp{When: now(), Why: "crashed 3 times"})

	assert.Equal(t, state.StateReleased, f.record().State)
	released, err := f.state.Agents.ReleasedForTicket(context.Background(), ticketID)
	require.NoError(t, err)
	assert.False(t, released, "given up, not released to a person")
}

// The daemon's stop writes a failed record once more, after the actor is
// done and its rewrite no longer runs.
func TestFlushWritesAFailedRecord(t *testing.T) {
	t.Parallel()
	f := newFixture(t, state.StateStarting, nil)
	heal := f.failWrites()
	f.fire(agentfsm.TurnStarted{Conv: f.conv()})
	f.close()
	heal()

	require.NoError(t, f.store.Flush(context.Background()))

	assert.Equal(t, state.StateWorking, f.record().State)
	require.NoError(t, f.store.Flush(context.Background()), "nothing left")
	assert.Len(t, f.history(), 2)
}

// A record still refused at the stop is left as it was, and logged as an
// error with the agent and the state it was owed.
func TestFlushLogsARecordLeftUnwritten(t *testing.T) {
	t.Parallel()
	f := newFixture(t, state.StateStarting, nil)
	heal := f.failWrites()
	defer heal()
	f.fire(agentfsm.TurnStarted{Conv: f.conv()})
	f.close()

	require.Error(t, f.store.Flush(context.Background()))

	assert.Equal(t, state.StateStarting, f.record().State)
	logged := f.logs.String()
	assert.Contains(t, logged, "level=ERROR")
	assert.Contains(t, logged, "agent=a-1 to=working was=starting")
}

// A record state.db has ended behind the machine's back is left alone: no
// write would get through, so none is tried again.
func TestARecordEndedElsewhereIsLeftAlone(t *testing.T) {
	t.Parallel()
	f := newFixture(t, state.StateStarting, nil)
	_, err := f.state.Agents.SetState(context.Background(), &state.Transition{Agent: agentID, To: state.StateDone, Reason: "elsewhere"})
	require.NoError(t, err)

	f.fire(agentfsm.TurnStarted{Conv: f.conv()})
	f.fire(agentfsm.HarnessExited{Conv: f.conv(), Code: 3})

	assert.Equal(t, state.StateDone, f.record().State)
	assert.Empty(t, f.timers.waits())
	assert.Equal(t, 1, bytes.Count([]byte(f.logs.String()), []byte("level=ERROR")), "refused once, then not tried")
}

// Once the agent's end is written, nothing after it is: an ended record
// never changes.
func TestNothingIsWrittenAfterTheEnd(t *testing.T) {
	t.Parallel()
	f := newFixture(t, state.StateIdle, nil)
	f.fire(agentfsm.End{When: now(), Reason: agentfsm.EndCancelled})
	require.Equal(t, state.StateDone, f.record().State)

	require.NoError(t, f.store.Commit(context.Background(), doneCommit(t, true)))

	assert.False(t, f.record().HoldsSlot)
	assert.Empty(t, f.logs.String(), "not tried, so not refused")
}

// doneCommit is a commit into Done whose context holds a slot.
func doneCommit(t *testing.T, holds bool) *agentfsm.Commit {
	t.Helper()
	def, err := agentfsm.NewDefinition()
	require.NoError(t, err)
	snap, err := def.Complete(&statechart.Snapshot[agentfsm.State]{Leaves: []agentfsm.State{agentfsm.Done}})
	require.NoError(t, err)
	return &agentfsm.Commit{To: snap, After: &agentfsm.Ctx{ID: agentID, Ticket: ticketID, HoldsSlot: holds}}
}

// A commit with no Activity leaf, which the definition never makes, is
// logged and written nowhere: the machine isn't stopped for it.
func TestACommitWithNoActivityLeafIsLogged(t *testing.T) {
	t.Parallel()
	f := newFixture(t, state.StateStarting, nil)

	err := f.store.Commit(context.Background(), &agentfsm.Commit{To: &statechart.Snapshot[agentfsm.State]{}, After: &agentfsm.Ctx{ID: agentID}})

	require.NoError(t, err)
	assert.Contains(t, f.logs.String(), "level=ERROR")
	assert.Len(t, f.history(), 1)
}

func TestNewNeedsItsStoreDefinitionAndLogger(t *testing.T) {
	t.Parallel()
	_, err := agentstore.New(nil)
	require.Error(t, err)
	_, err = agentstore.New(&agentstore.Options{})
	require.Error(t, err)
}

// A move that fails while a rewrite waits leaves that one rewrite to write
// it: one per agent, however many moves fail.
func TestOneRewriteWaitsForManyFailures(t *testing.T) {
	t.Parallel()
	f := newFixture(t, state.StateStarting, nil)
	heal := f.failWrites()
	f.fire(agentfsm.TurnStarted{Conv: f.conv()})
	f.fire(agentfsm.HarnessExited{Conv: f.conv(), Code: 3})

	assert.Equal(t, []time.Duration{time.Second}, f.timers.waits())
	heal()
	f.rewrite()
	assert.Equal(t, []api.StatePayload{{From: "starting", To: "crashed", Reason: "exit non-zero: 3"}}, f.stateEvents())
}

// A declaration after a move that failed writes that move, with its reason:
// the declaration itself is no move.
func TestADeclarationAfterAFailedMoveKeepsItsReason(t *testing.T) {
	t.Parallel()
	for name, healFirst := range map[string]bool{"by the rewrite": false, "by the declaration": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, state.StateStarting, nil)
			heal := f.failWrites()
			f.fire(agentfsm.TurnStarted{Conv: f.conv()})
			if healFirst {
				heal()
			}
			f.fire(agentfsm.Declare{When: now(), Decl: agentfsm.DeclDone, Summary: "shipped"})
			if !healFirst {
				heal()
				f.rewrite()
			}

			rec := f.record()
			assert.Equal(t, state.StateWorking, rec.State)
			assert.Equal(t, string(agentfsm.DeclDone), rec.Declared)
			assert.Equal(t, "turn started", f.history()[1].Reason)
			assert.Equal(t, []api.StatePayload{{From: "starting", To: "working", Reason: "turn started"}}, f.stateEvents())
		})
	}
}

// A store over an ended record writes nothing: it is final.
func TestAStoreOverAnEndedRecordWritesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, state.StateDone, nil)

	require.NoError(t, f.store.Commit(context.Background(), doneCommit(t, true)))

	assert.Empty(t, f.logs.String(), "not tried, so not refused")
}

// hungWriter is state.db's agents table, whose writes hang until their
// context ends once hang is set; entered says one has.
type hungWriter struct {
	agentstore.Writer
	hang    atomic.Bool
	entered chan struct{}
}

func (w *hungWriter) SetState(ctx context.Context, t *state.Transition) (bool, error) {
	if !w.hang.Load() {
		return w.Writer.SetState(ctx, t)
	}
	close(w.entered)
	<-ctx.Done()
	return false, ctx.Err()
}

// A write state.db never answers is given up at WriteTimeout on the
// injected clock, not the wall's, and is rewritten after the backoff.
func TestAHungWriteTimesOutOnTheInjectedClock(t *testing.T) {
	t.Parallel()
	clk := clock.NewFake(t0)
	w := &hungWriter{entered: make(chan struct{})}
	f := newFixtureWith(t, state.StateIdle, func(c *agentfsm.Ctx) { c.Gens.Arm(agentfsm.GenConv) }, func(o *agentstore.Options, st *state.State) {
		w.Writer = st.Agents
		o.Agents, o.Clock, o.WriteTimeout = w, clk, time.Hour
	})
	w.hang.Store(true)
	fired := make(chan struct{})
	go func() {
		defer close(fired)
		f.fire(agentfsm.TurnStarted{Conv: f.conv()})
	}()
	<-w.entered
	clk.Advance(time.Hour)
	<-fired
	assert.Equal(t, []time.Duration{testBackoff.First}, f.timers.waits(), "the timed-out write is owed")
	w.hang.Store(false)
	f.rewrite()
	assert.Equal(t, state.StateWorking, f.record().State)
}
