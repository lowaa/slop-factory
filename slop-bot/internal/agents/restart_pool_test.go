package agents_test

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/harness/fake/faketest"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Tests of a full pool across a restart: the agents that were in a turn
// keep their slots, so nothing new starts in one while they come back.

const twoSlotsEach = "concurrency: {max_active: 2, max_live: 8, urgent: {max_active: 2}}\nagents: {nudges: 2}\n"

// gate holds whoever reaches it until it is opened, and says who has.
type gate struct {
	arrive, release sync.Once
	reached, opened chan struct{}
}

func newGate() *gate { return &gate{reached: make(chan struct{}), opened: make(chan struct{})} }

func (g *gate) pass(ctx context.Context) error {
	g.arrive.Do(func() { close(g.reached) })
	select {
	case <-g.opened:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *gate) open() { g.release.Do(func() { close(g.opened) }) }

func (f *fixture) awaitReached(g *gate, what string) {
	f.t.Helper()
	select {
	case <-g.reached:
	case <-f.ctx().Done():
		require.FailNow(f.t, "never reached: "+what)
	}
}

// survivor is an agent whose session ran on, mid-turn, through a restart:
// adoption holds the daemon taking it back, note the message telling it so.
type survivor struct {
	ident.Principal
	adoption, note *gate
}

// restartMidTurn restarts with agents recorded in a turn, whose sessions
// are then adopted, each held at its gates. between runs while no manager
// does.
func (f *fixture) restartMidTurn(agentsIn []ident.Principal, between func()) []*survivor {
	f.t.Helper()
	byID := map[ident.AgentID]*survivor{}
	out := make([]*survivor, len(agentsIn))
	for i, a := range agentsIn {
		out[i] = &survivor{Principal: a, adoption: newGate(), note: newGate()}
		byID[a.Agent] = out[i]
	}
	f.restartWith(func() {
		for _, a := range agentsIn {
			_, err := f.state.Agents.SetState(context.Background(), &state.Transition{Agent: a.Agent, To: state.StateWorking, Reason: "in a turn"})
			require.NoError(f.t, err)
		}
		between()
		latest, err := f.state.Events.Latest(context.Background())
		require.NoError(f.t, err)
		f.cursor = latest
		f.hooks.set(func(h *harnessHooks) {
			h.adopt = func(ctx context.Context, id ident.AgentID, known string) (harness.Conversation, error) {
				s, ok := byID[id]
				if !ok {
					// An agent started since: the test's cleanup ends the
					// fakes before the manager, which then recovers it.
					return nil, harness.ErrNoSession
				}
				if err := s.adoption.pass(ctx); err != nil {
					return nil, err
				}
				ws := &harness.Workspace{Agent: id, Ticket: s.Ticket, Dir: f.t.TempDir(), Env: map[string]string{}}
				faketest.FakeEnv(ws.Env)
				conv, err := f.fakeHarness().Start(ctx, ws, &harness.ConversationRef{Harness: fake.Name, Driver: fake.Driver, ID: known})
				if err != nil {
					return nil, err
				}
				return &hookedConversation{Conversation: conv, agent: id, hooks: f.hooks}, nil
			}
			h.send = func(ctx context.Context, id ident.AgentID, _ *harness.Message) error {
				if s, ok := byID[id]; ok {
					return s.note.pass(ctx)
				}
				return nil
			}
		})
	})
	// Before the manager's own cleanup, which waits for what they hold.
	f.t.Cleanup(func() {
		for _, s := range out {
			s.adoption.open()
			s.note.open()
		}
	})
	return out
}

// backInTurns lets the survivors go, one at a time, each while the one
// before it is still being told: the first's turn is counted while its
// start is still in flight. It returns their sessions, in their turns.
func (f *fixture) backInTurns(ss []*survivor) []*fake.Session {
	f.t.Helper()
	sessions := make([]*fake.Session, len(ss))
	for i, s := range ss {
		s.adoption.open()
		sessions[i] = f.session()
		f.awaitReached(s.note, "the restart's note, on the slot the agent held")
	}
	for i, s := range ss {
		s.note.open()
		assert.Contains(f.t, f.user(sessions[i]).Text, "slop-bot restarted while you worked")
		f.do(sessions[i], fake.Command{Cmd: fake.CmdTurnStart})
	}
	return sessions
}

func (f *fixture) active(pool state.Pool) int {
	f.t.Helper()
	for _, u := range f.mgr.PoolUsage() {
		if u.Pool == pool {
			return u.Active
		}
	}
	require.FailNow(f.t, "no such pool", "%s", pool)
	return 0
}

// endTurn ends s's turn with its question to the user still open.
func (f *fixture) endTurn(s *fake.Session, a ident.Principal) {
	f.t.Helper()
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
	f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == a.Agent && toState(state.StateWaitingUser)(e) })
}

// endTurnThenSpawned is endTurn, and the ticket of the agent the freed slot
// goes to. Its start can be logged ahead of the move that freed the slot.
func (f *fixture) endTurnThenSpawned(s *fake.Session, a ident.Principal) (ticket ident.TicketID) {
	f.t.Helper()
	f.inAnyOrder(
		func() { f.endTurn(s, a) },
		func() { ticket = f.await(agents.EventSpawned, nil).Ticket },
	)
	return ticket
}

func TestARestartWithAFullPoolStartsNothingUntilASlotFrees(t *testing.T) {
	t.Parallel()
	for pool, urgent := range map[state.Pool]bool{state.PoolNormal: false, state.PoolUrgent: true} {
		t.Run(string(pool), func(t *testing.T) {
			t.Parallel()
			f := freeRunning(t, twoSlotsEach)
			inPool := func(nt *tickets.NewTicket) { nt.Urgent = urgent }
			_, a1 := f.waitingAgent("first", inPool)
			_, a2 := f.waitingAgent("second", inPool)
			var third, fourth *tickets.Ticket
			ss := f.restartMidTurn([]ident.Principal{a1, a2}, func() {
				third, fourth = f.file("third", inPool), f.file("fourth", inPool)
			})
			for _, s := range ss {
				f.awaitReached(s.adoption, "its adoption")
			}
			assert.Equal(t, 2, f.active(pool), "counted before they are adopted")

			sessions := f.backInTurns(ss)
			f.admitsNothing(third.ID)
			f.admitsNothing(fourth.ID)
			assert.Equal(t, 2, f.active(pool))
			assert.Zero(t, f.count(withReason(state.StateIdle, "a message waits for a slot")), "neither queued for the slot it held")

			// Either starts: a slot that frees midway through a scheduler pass
			// goes to the ticket the pass has reached.
			waits := fourth.ID
			if f.endTurnThenSpawned(sessions[0], a1) == fourth.ID {
				waits = third.ID
			}
			f.admitsNothing(waits)
		})
	}
}

// More agents in a turn than the limit (it was lowered) all carry on, and
// the pool drains to the limit before anything new starts.
func TestARestartOverTheLimitDrainsAndStopsNobody(t *testing.T) {
	t.Parallel()
	f := freeRunning(t, twoSlotsEach)
	_, a1 := f.waitingAgent("first", nil)
	_, a2 := f.waitingAgent("second", nil)
	var third *tickets.Ticket
	ss := f.restartMidTurn([]ident.Principal{a1, a2}, func() {
		f.setLimits(map[string]int{config.KeyMaxActive: 1})
		third = f.file("third", nil)
	})
	sessions := f.backInTurns(ss)
	assert.Equal(t, 2, f.active(state.PoolNormal), "both turns go on")
	f.admitsNothing(third.ID)

	f.endTurn(sessions[0], a1)
	f.admitsNothing(third.ID)

	assert.Equal(t, third.ID, f.endTurnThenSpawned(sessions[1], a2))
}
