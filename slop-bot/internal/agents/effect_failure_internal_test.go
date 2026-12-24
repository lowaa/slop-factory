package agents

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentstore"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// heldConv is a conversation holding messages it took and never delivered.
type heldConv struct {
	harness.Conversation
	held []*harness.Message
}

func (c heldConv) Undelivered() []*harness.Message { return c.held }

// failingAgent is a bare agent over a real state.db holding its record,
// and the database, for a test to make one write fail with a trigger.
func failingAgent(t *testing.T) (*agent, *sqlitex.DB) {
	t.Helper()
	db := sqlitextest.Open(t, state.Migrations())
	clk := clock.NewFake(time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC))
	st := state.New(db, clk)
	_, err := st.Agents.Create(context.Background(), &state.NewAgent{
		ID: "a1", Ticket: "T-1", Harness: "claude-code", Driver: "rpc", Pool: state.PoolNormal,
		State: state.StateIdle, Reason: "test", TokenHash: strings.Repeat("0", 64),
	})
	require.NoError(t, err)
	m := bareManager(t, 4)
	m.opts.State, m.opts.Clock, m.opts.Logger = st, clk, slog.New(slog.DiscardHandler)
	m.wire()
	a := &agent{deps: m.agentDeps, id: "a1", ticket: "T-1", pool: state.PoolNormal}
	return a, db
}

// effectClass is how a failure of an effect reaches the machine.
type effectClass int

const (
	// noIO: the effect reads and writes nothing that can fail.
	noIO effectClass = iota + 1
	// ownEvent: its outcome, failure included, comes back as its own event
	// (HandOverFailed, ResumeFailed, FinishFailed, a delivery's outcome,
	// the conversation's exit), or the scheduler's next sync asks again.
	ownEvent
	// owedWrite: what it writes is owed (owedBy): a failure is given back,
	// and the outbox tries it again until it lands.
	owedWrite
)

// effectClasses says, of every effect the machine has, how its failure
// reaches the machine. An effect that isn't here fails the test: a new one
// must say.
var effectClasses = map[string]effectClass{
	"StartTimer": noIO, "StopTimer": noIO, "PumpConv": noIO, "KickScheduler": noIO, "QueueForSlot": noIO,
	"Dequeue": noIO, "Recover": noIO, "Reply": noIO, "Defer": noIO, "Cleanup": noIO,
	// A failed interrupt leaves the turn running: the message it was for
	// is pending still, and the turn's end delivers it.
	"Interrupt": ownEvent,
	// A turn the conversation won't forget runs on in its driver: its end,
	// when it comes, is settled as any.
	"ForgetTurn":      ownEvent,
	"LoadSettleFacts": ownEvent, "Deliver": ownEvent, "Steer": ownEvent, "StopConv": ownEvent, "Shutdown": ownEvent,
	"SyncWorktrees": ownEvent, "HandOver": ownEvent, "ResumeConv": ownEvent, "Finish": ownEvent,
	// The end's work comes back as EndWorkDone; its records that fail are
	// handed to the outbox, which the actor waits on before it stops.
	"RunEnd": ownEvent,
	"Notify": owedWrite, "TellUser": owedWrite, "Record": owedWrite, "Requeue": owedWrite,
	"RevokeMerge": owedWrite, "ReleaseLease": owedWrite, "Nudge": owedWrite,
}

// machineEffects are the names of agentfsm's effects, read from its source.
func machineEffects(t *testing.T) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "agentfsm/effects.go", nil, 0)
	require.NoError(t, err)
	var names []string
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "effect" || fn.Recv == nil {
			continue
		}
		if id, ok := fn.Recv.List[0].Type.(*ast.Ident); ok {
			names = append(names, id.Name)
		}
	}
	require.NotEmpty(t, names)
	return names
}

// A failed write of each effect that owes one is given back, not dropped,
// and lands once state.db takes it again; one that queued something for the
// agent then gives the machine a Tell, which delivers it. Every effect the
// machine has is either owed, answers for itself with an event, or does no
// I/O.
func TestEveryEffectsFailureReachesTheMachine(t *testing.T) {
	t.Parallel()
	owed := map[string]bool{}
	for name, c := range effectClasses {
		owed[name] = c == owedWrite
	}
	for _, name := range machineEffects(t) {
		_, ok := effectClasses[name]
		assert.True(t, ok, "effect %s: say how its failure reaches the machine", name)
	}

	ctx := context.Background()
	cases := map[string]struct {
		effect  agentfsm.Effect
		setUp   func(t *testing.T, a *agent)
		trigger string
		landed  func(t *testing.T, a *agent) bool
		tells   bool
	}{
		"Notify": {
			effect: agentfsm.Notify{Notice: agentfsm.NoticeRepos, Detail: "a new repo"}, trigger: "BEFORE INSERT ON messages",
			landed: func(t *testing.T, a *agent) bool { return a.pendingText(t, "a new repo") }, tells: true,
		},
		"TellUser": {
			effect: agentfsm.TellUser{Note: agentfsm.UserTurnFailed, Detail: "boom"}, trigger: "BEFORE INSERT ON messages",
			landed: func(t *testing.T, a *agent) bool {
				msgs, err := a.mgr().opts.State.Messages.Pending(ctx, state.UserParty)
				require.NoError(t, err)
				return slices.ContainsFunc(msgs, func(m state.Message) bool { return strings.Contains(m.Body, "boom") })
			},
		},
		"Record": {
			effect: agentfsm.Record{Type: api.EventHandedBack, Why: "detached"}, trigger: "BEFORE INSERT ON events",
			landed: func(t *testing.T, a *agent) bool {
				evs, err := a.mgr().opts.State.Events.ReadAfter(ctx, 0, 100)
				require.NoError(t, err)
				return slices.ContainsFunc(evs, func(e state.Event) bool { return string(e.Type) == string(api.EventHandedBack) })
			},
		},
		"Requeue": {
			effect: agentfsm.Requeue{},
			setUp: func(t *testing.T, a *agent) {
				msg, err := a.mgr().opts.State.Messages.Enqueue(ctx, &state.NewMessage{
					From: state.UserParty, To: state.AgentParty(a.id), Kind: state.KindTell, Body: "held",
				})
				require.NoError(t, err)
				require.NoError(t, a.mgr().opts.State.Messages.MarkDelivered(ctx, msg.ID, state.DeliveryTurn))
				a.setSession(&session{conv: heldConv{held: []*harness.Message{{Text: "held", IDs: []int64{msg.ID}}}}, exited: make(chan struct{})})
			},
			trigger: "BEFORE UPDATE ON messages",
			landed:  func(t *testing.T, a *agent) bool { return a.pendingText(t, "held") },
			tells:   true,
		},
		"RevokeMerge": {
			effect: agentfsm.RevokeMerge{},
			setUp: func(t *testing.T, a *agent) {
				require.NoError(t, a.mgr().opts.State.MergeGrants.Grant(ctx, a.ticket, state.UserParty, nil))
			},
			trigger: "BEFORE DELETE ON merge_grants",
			landed: func(t *testing.T, a *agent) bool {
				granted, err := a.mgr().opts.State.MergeGrants.Granted(ctx, a.ticket)
				require.NoError(t, err)
				return !granted
			},
		},
		"ReleaseLease": {
			effect:  agentfsm.ReleaseLease{Holder: "cli"},
			setUp:   func(t *testing.T, a *agent) { require.NoError(t, a.mgr().handOver.take(ctx, a.id, "cli")) },
			trigger: "BEFORE UPDATE OF lease_holder ON agents",
			landed:  func(t *testing.T, a *agent) bool { return a.record(t).Lease == nil },
		},
		"Nudge": {
			effect: agentfsm.Nudge{Count: 1}, trigger: "BEFORE INSERT ON messages",
			landed: func(t *testing.T, a *agent) bool { return a.pendingText(t, nudgeText) },
			tells:  true,
		},
	}
	for name, c := range effectClasses {
		if c == owedWrite {
			assert.Contains(t, cases, name, "an owed effect has its failure injected")
		}
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			require.True(t, owed[name], "an owed effect")
			a, db := failingAgent(t)
			if c.setUp != nil {
				c.setUp(t, a)
			}
			ops := a.owedBy(c.effect)
			require.NotEmpty(t, ops)
			require.NoError(t, sqlitextest.Exec(t, db, "CREATE TRIGGER inject_failure "+c.trigger+" BEGIN SELECT RAISE(ABORT, 'injected failure'); END"))

			assert.Error(t, ops[0].do(ctx), "the failure is given back")
			assert.False(t, c.landed(t, a))

			require.NoError(t, sqlitextest.Exec(t, db, "DROP TRIGGER inject_failure"))
			for _, op := range ops {
				require.NoError(t, op.do(ctx))
			}
			assert.True(t, c.landed(t, a), "landed once state.db takes it")
			last := ops[len(ops)-1]
			if c.tells {
				require.NotNil(t, last.then, "the machine is told, to deliver it")
				assert.IsType(t, agentfsm.Tell{}, last.then())
			} else {
				assert.Nil(t, last.then)
			}
		})
	}
}

func (a *agent) pendingText(t *testing.T, text string) bool {
	t.Helper()
	msgs, err := a.mgr().opts.State.Messages.Pending(context.Background(), state.AgentParty(a.id))
	require.NoError(t, err)
	return slices.ContainsFunc(msgs, func(m state.Message) bool { return strings.Contains(m.Body, text) })
}

// movedTickets is a ticketing system whose ticket is open, and moves
// before any update of it lands.
type movedTickets struct {
	tickets.TicketingSystem
	updates atomic.Int32
}

func (m *movedTickets) Get(_ context.Context, id ident.TicketID) (*tickets.Ticket, error) {
	return &tickets.Ticket{ID: id, Status: tickets.StatusOpen}, nil
}

func (m *movedTickets) Update(context.Context, ident.Principal, ident.TicketID, *tickets.TicketChange) (*tickets.Ticket, error) {
	m.updates.Add(1)
	return nil, tickets.ErrStatusChanged
}

// The ticket of an agent given up on is parked once: a conditional update
// that lost to the user's own move is told of, not tried again, which
// would undo the move on the ticket as it now stands.
func TestAGiveUpsTicketParkIsTriedOnce(t *testing.T) {
	t.Parallel()
	a, _ := failingAgent(t)
	moved := &movedTickets{}
	a.mgr().opts.Tickets = moved
	a.rewire()
	require.NoError(t, a.mgr().afterGiveUp(context.Background(), a.id, a.ticket, "it kept crashing"), "nothing for the outbox to retry")
	assert.Equal(t, int32(1), moved.updates.Load())
}

// downTickets is a ticketing system that can't answer until it is up, then
// says the ticket is in discussion.
type downTickets struct {
	tickets.TicketingSystem
	up chan struct{}
}

func (d *downTickets) Get(_ context.Context, id ident.TicketID) (*tickets.Ticket, error) {
	select {
	case <-d.up:
		return &tickets.Ticket{ID: id, Status: tickets.StatusDiscussion}, nil
	default:
		return nil, errors.New("ticketing is down")
	}
}

// A turn's end whose facts can't be read is settled once they can, with
// what they say: a read that failed, taken as nothing there, would settle
// an agent in discussion as idle.
func TestATurnsEndIsSettledOnWhatItsFactsSayOnceTheyCanBeRead(t *testing.T) {
	t.Parallel()
	a, _ := failingAgent(t)
	clk := a.mgr().opts.Clock.(*clock.Fake)
	down := &downTickets{up: make(chan struct{})}
	a.mgr().opts.Tickets = down
	a.rewire()
	got := make(chan agentfsm.Event, 1)
	go func() {
		ev, _ := a.settleFacts(context.Background(), agentfsm.LoadSettleFacts{Gen: 1})
		got <- ev
	}()

	clk.BlockUntil(1) // the read failed, and waits to try again
	select {
	case ev := <-got:
		require.FailNow(t, "settled on a read that failed", "%+v", ev)
	default:
	}
	close(down.up)
	clk.Advance(agentstore.DefaultBackoff.First)
	f, ok := (<-got).(agentfsm.SettleFacts)
	require.True(t, ok)
	assert.True(t, f.Discussion)
	assert.Equal(t, 1, f.Gen)
}

func (a *agent) record(t *testing.T) *state.Agent {
	t.Helper()
	rec, err := a.mgr().opts.State.Agents.Get(context.Background(), a.id)
	require.NoError(t, err)
	return rec
}

// A hand-over that can't take the attach's lease, or can't issue the token
// its TUI is to use, fails back to the machine rather than handing over
// half done.
func TestAHandOverThatCantBeMadeFails(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		breakIt func(t *testing.T, a *agent, db *sqlitex.DB)
		wantErr string
	}{
		"its lease": {
			breakIt: func(t *testing.T, _ *agent, db *sqlitex.DB) {
				require.NoError(t, sqlitextest.Exec(t, db, "CREATE TRIGGER inject_failure BEFORE UPDATE OF lease_holder ON agents BEGIN SELECT RAISE(ABORT, 'injected failure'); END"))
			},
			wantErr: "couldn't take its lease",
		},
		"its token": {
			breakIt: func(_ *testing.T, a *agent, _ *sqlitex.DB) { a.mgr().handOver.credentials = failingCredentials{} },
			wantErr: errNoTokens.Error(),
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, db := failingAgent(t)
			a.mgr().cfg().Agents.AttachLease = config.Duration(time.Minute)
			c.breakIt(t, a, db)

			ev := a.handOver(context.Background(), agentfsm.HandOver{Gen: 3, Holder: "cli", Rotate: true})
			failed, ok := ev.(agentfsm.HandOverFailed)
			require.True(t, ok, "got %T", ev)
			assert.Equal(t, 3, failed.Gen)
			assert.Contains(t, failed.Err, c.wantErr)
		})
	}
}

// A requeue with no conversation has nothing it took to give back.
func TestARequeueWithoutAConversationOwesNothing(t *testing.T) {
	t.Parallel()
	a, _ := failingAgent(t)
	assert.Empty(t, a.owedBy(agentfsm.Requeue{}))
}
