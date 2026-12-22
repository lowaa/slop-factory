package agents_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// Tests of the runtime concurrency overrides (`slop-bot concurrency set`):
// a new limit gates only new admissions, read at each one.

func (f *fixture) setLimits(values map[string]int) {
	f.t.Helper()
	require.NoError(f.t, f.limits.SetConcurrency(f.ctx(), ident.UserPrincipal(), values))
}

// admitsNothing runs a scheduler pass and lets any start it began settle,
// then checks ticket still has no agent: the pass is the caller's own, so a
// start it wrongly admitted would be found, not raced.
func (f *fixture) admitsNothing(ticket ident.TicketID) {
	f.t.Helper()
	f.mgr.Evaluate(f.ctx())
	f.mgr.WaitStarts()
	_, err := f.state.Agents.LiveForTicket(context.Background(), ticket)
	require.ErrorIs(f.t, err, state.ErrNotFound, "started past the limit")
}

func (f *fixture) parks() int {
	f.t.Helper()
	evs, err := f.state.Events.ReadAfter(context.Background(), 0, 0)
	require.NoError(f.t, err)
	n := 0
	for _, e := range evs {
		if string(e.Type) == agents.EventParked {
			n++
		}
	}
	return n
}

const twoSlots = "concurrency: {max_active: 2, max_live: 6, urgent: {max_active: 0}}\nagents: {nudges: 2}\n"

func TestLoweringMaxActiveBelowUseStopsNothingAndAdmitsNothingUntilThereIsRoom(t *testing.T) {
	t.Parallel()
	f := newFixture(t, twoSlots)
	s1, _, a1 := f.startedAgent("first", nil)
	s2, _, a2 := f.startedAgent("second", nil)
	f.do(s1, fake.Command{Cmd: fake.CmdTurnStart})
	f.do(s2, fake.Command{Cmd: fake.CmdTurnStart})

	f.setLimits(map[string]int{config.KeyMaxActive: 1})
	assert.Equal(t, []agents.PoolUsage{{Pool: state.PoolNormal, Active: 2, Max: 1}}, f.mgr.PoolUsage(), "both turns go on")
	third := f.file("third", nil)
	f.admitsNothing(third.ID)

	// One turn ends: one in a turn is still the limit.
	f.ask(a1)
	f.do(s1, fake.Command{Cmd: fake.CmdTurnEnd})
	f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == a1.Agent && toState(state.StateWaitingUser)(e) })
	f.admitsNothing(third.ID)

	// The other ends: now there is room.
	f.ask(a2)
	f.do(s2, fake.Command{Cmd: fake.CmdTurnEnd})
	f.await(agents.EventSpawned, func(e *state.Event) bool { return e.Ticket == third.ID })
	for _, a := range []ident.Principal{a1, a2} {
		rec, err := f.state.Agents.Get(context.Background(), a.Agent)
		require.NoError(t, err)
		assert.Equal(t, state.StateWaitingUser, rec.State, "%s was never stopped", a.Agent)
	}
}

func TestRaisingMaxActiveAdmitsTheWaitingAgentsAtOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	_, a1 := f.waitingAgent("first", nil)
	s2, _, _ := f.startedAgent("second", nil)
	f.do(s2, fake.Command{Cmd: fake.CmdTurnStart}) // the second holds the only slot
	f.tell(a1.Agent, "go ahead")
	require.Equal(t, 1, f.pending(a1.Agent), "the answer waits for a slot")
	third := f.file("third", nil)
	f.admitsNothing(third.ID)

	// Room for two more: the answered agent, at the queue's head, and the
	// new work behind it. The kick is the daemon's, as the set route does.
	f.setLimits(map[string]int{config.KeyMaxActive: 3})
	f.mgr.Kick()
	f.inAnyOrder(
		func() { f.await(agents.EventDelivered, of(a1.Agent)) },
		func() { f.await(agents.EventSpawned, func(e *state.Event) bool { return e.Ticket == third.ID }) },
	)
}

// Lowering max_live below what is live parks nothing, and a start past it
// waits rather than park one agent and stay as far over: a start parks at
// most one, as it did before the limit could change. Back at the limit, a
// start parks one again.
func TestLoweringMaxLiveParksNothingAndNewStartsWait(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "concurrency: {max_active: 1, max_live: 3, urgent: {max_active: 0}}\nagents: {nudges: 2}\n")
	var live []ident.Principal
	for _, title := range []string{"first", "second", "third"} {
		_, p := f.waitingAgent(title, nil)
		live = append(live, p)
	}

	f.setLimits(map[string]int{config.KeyMaxLive: 1})
	fourth := f.file("fourth", nil)
	f.admitsNothing(fourth.ID)
	assert.Zero(t, f.parks(), "nothing parked for a limit lowered, nor for a start past it")
	for _, p := range live {
		assert.False(t, f.mgr.IsParked(p.Agent))
	}

	// A restart resumes the agents that were running, as it does after the
	// file's max_live is lowered: they are running agents, not new
	// admissions. New work still waits.
	f.restartWith(nil)
	for range live {
		f.await(agents.EventResumed, nil)
	}
	f.admitsNothing(fourth.ID)
	assert.Zero(t, f.parks())

	f.setLimits(map[string]int{config.KeyMaxLive: 3})
	f.mgr.Kick()
	f.await(agents.EventParked, of(live[0].Agent))
	f.await(agents.EventSpawned, func(e *state.Event) bool { return e.Ticket == fourth.ID })
	assert.Equal(t, 1, f.parks())
}
