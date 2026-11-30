package agents_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Paths the agents redesign (WP3) moves between the scheduler and the
// per-agent actors, covered through the manager's public surface first.

// A hand-back whose resume fails is a harness that died: the agent is
// crashed, the user told, and it is recovered, not left attached with
// nothing running it.
func TestAHandBackWhoseResumeFailsIsRecovered(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a := f.working("t")
	f.attached(s, a, &agents.AttachRequest{})
	var failed atomic.Bool
	f.hooks.set(func(h *harnessHooks) {
		h.start = func(_ context.Context, _ *harness.Workspace, resume *harness.ConversationRef) error {
			if resume != nil && failed.CompareAndSwap(false, true) {
				return errors.New("the harness wouldn't come up")
			}
			return nil
		}
	})

	_, err := f.mgr.HandBack(f.ctx(), a.ID, holder, "the person quit the TUI")
	require.ErrorContains(t, err, "the harness wouldn't come up")
	crashed := f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == a.ID && toState(state.StateCrashed)(e) })
	assert.Contains(t, reason(crashed), "couldn't resume after an attach")
	f.await(agents.EventUserTold, toldContaining("couldn't be resumed after its attach"))

	resumed := f.session()
	assert.True(t, resumed.Resumed)
	assert.Equal(t, s.ID, resumed.ID, "the same conversation, by id")
	assert.Contains(t, f.user(resumed).Text, "Your session ended unexpectedly")
}

// A done the agent declared that can't be carried out at its turn's end
// (its ticket went into discussion meanwhile) finishes nothing: the agent
// is told why, as its next turn, and stays live.
func TestADoneThatCantGoThroughAtTheTurnsEndIsToldToTheAgent(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, tk, agent := f.startedAgent("t", nil)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	require.NoError(t, f.mgr.Done(f.ctx(), agent, "shipped"))
	f.setStatus(tk.ID, tickets.StatusDiscussion)

	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
	got := f.user(s).Text
	assert.Contains(t, got, "`done` didn't go through")
	assert.Contains(t, got, "isn't finished")
	assert.Equal(t, tickets.StatusDiscussion, f.ticket(tk.ID).Status)
	assert.Equal(t, agent.Agent, f.agentFor(tk.ID).ID, "still live")
}

// A parked agent's ticket opened meanwhile has its work started without
// waking the agent: nothing in the change is for the agent to hear.
func TestAParkedAgentsOpenedTicketStartsItsWorkWithoutWakingIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, twoLive)
	_, a1 := f.waitingAgent("first", nil)
	f.clock.Advance(time.Minute)
	f.waitingAgent("second", nil)
	f.file("third", nil)
	f.await(agents.EventParked, of(a1.Agent))
	f.user(f.session())

	f.setStatus(a1.Ticket, tickets.StatusOpen)
	require.NoError(t, f.mgr.Sync(f.ctx(), a1.Ticket))

	assert.Equal(t, tickets.StatusInProgress, f.ticket(a1.Ticket).Status)
	assert.True(t, f.mgr.IsParked(a1.Agent), "not woken")
	assert.NotContains(t, f.queuedTickets(state.PoolNormal), a1.Ticket)
}

// A parked agent served its turn, whose room would come from parking an
// agent a person turns out to be in, stays parked with its place and its
// message: the next agent that can be parked makes the room.
func TestAParkedAgentWhoseRoomIsRefusedStaysQueuedUntilAnotherCanBeParked(t *testing.T) {
	t.Parallel()
	f := newFixture(t, twoLive)
	s1, a1 := f.waitingAgent("first", nil)
	f.clock.Advance(time.Minute)
	f.waitingAgent("second", nil)
	f.file("third", nil)
	f.await(agents.EventParked, of(a1.Agent))
	s3 := f.session()
	f.user(s3)
	a3 := f.agentFor(f.ticketTitled("third"))
	f.do(s3, fake.Command{Cmd: fake.CmdTurnStart}) // the third holds the slot
	f.tell(a1.Agent, "CSV")
	f.hooks.set(func(h *harnessHooks) { h.attached = true })

	// The slot frees: a1 is served, and each live agent's park is refused
	// in turn.
	f.ask(ident.AgentPrincipal(a3.ID, a3.Ticket))
	f.do(s3, fake.Command{Cmd: fake.CmdTurnEnd})
	refused := map[ident.AgentID]bool{}
	for len(refused) < 2 {
		refused[f.await(agents.EventParkRefused, nil).Agent] = true
	}
	// The refusal is logged on the victim's actor; the unpark's start puts
	// a1 back among the parked once it hears, and then settles.
	f.mgr.WaitStarts()
	assert.True(t, f.mgr.IsParked(a1.Agent))
	assert.Equal(t, 1, f.pending(a1.Agent))
	assert.Equal(t, []ident.TicketID{a1.Ticket}, f.queuedTickets(state.PoolNormal), "it keeps its place")

	// The person leaves the third's session, which takes a turn and settles:
	// parkable again, it makes the room.
	f.hooks.set(func(h *harnessHooks) { h.attached = false })
	f.turn(s3, nil)
	f.await(agents.EventParked, of(a3.ID))
	resumed := f.session()
	assert.Equal(t, s1.ID, resumed.ID)
	assert.Contains(t, f.user(resumed).Text, "CSV")
}

// A restart drops a queue place whose ticket has no live agent, or whose
// agent a person has attached (it holds a slot of its own): left, either
// would hold up its pool for good.
func TestARestartDropsQueuePlacesNothingWillServe(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	_, a1 := f.waitingAgent("first", nil)
	f.restartWith(func() {
		ctx := context.Background()
		require.NoError(t, f.state.Queue.PushFront(ctx, state.PoolNormal, "no-such-ticket"))
		require.NoError(t, f.state.Queue.PushFront(ctx, state.PoolNormal, a1.Ticket))
		require.NoError(t, f.state.Agents.AcquireLease(ctx, a1.Agent, &state.Lease{Holder: holder, ExpiresAt: t0.Add(time.Hour)}))
	})
	assert.Empty(t, f.queuedTickets(state.PoolNormal))
}

// An agent whose lease was taken but whose state wasn't moved (the daemon
// stopped between the two writes) is attached when the daemon starts, and
// its hand-back resumes it.
func TestAnAttachCutShortByARestartBeforeItsStateIsAttached(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, _, agent := f.startedAgent("t", nil)
	f.turn(s, func() { f.ask(agent) })
	f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == agent.Agent && toState(state.StateWaitingUser)(e) })
	f.restartWith(func() {
		require.NoError(t, f.state.Agents.AcquireLease(context.Background(), agent.Agent, &state.Lease{Holder: holder, ExpiresAt: t0.Add(time.Hour)}))
	})
	rec, err := f.state.Agents.Get(context.Background(), agent.Agent)
	require.NoError(t, err)
	assert.Equal(t, state.StateAttached, rec.State)

	out, err := f.mgr.HandBack(f.ctx(), agent.Agent, holder, "the CLI reconnected and quit")
	require.NoError(t, err)
	assert.Equal(t, agents.Resumed, out)
	resumed := f.session()
	assert.Equal(t, s.ID, resumed.ID)
	assert.Contains(t, f.user(resumed).Text, "A person worked with you directly")
}

// A conversation whose harness can't say how to hand it over is refused
// for attach, and keeps running as it was: not left attaching, which would
// refuse every later attach and hold its messages.
func TestAnAttachTheHarnessCantPlanLeavesTheAgentRunning(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a := f.working("t")
	f.hooks.set(func(h *harnessHooks) { h.attachPlan = func() error { return errors.New("no TUI here") } })

	_, err := f.mgr.Attach(f.ctx(), &agents.AttachRequest{Target: string(a.ID), Holder: holder})
	require.ErrorIs(t, err, agents.ErrNoHandOver)
	assert.ErrorContains(t, err, "no TUI here")

	f.tell(a.ID, "carry on")
	assert.Contains(t, f.user(s).Text, "carry on", "steered: it isn't held for an attach")
	_, err = f.mgr.Attach(f.ctx(), &agents.AttachRequest{Target: string(a.ID), Holder: holder})
	var held *state.LeaseHeldError
	assert.False(t, errors.As(err, &held), "a second attach isn't told one is pending")
}

// Draining for a daemon stop, a turn's end starts no new turn: the message
// that arrived during it waits, queued, for the next start.
func TestATurnEndingDuringTheDrainDeliversNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	// Read as the harness starts: a message mid-turn waits for its end.
	f.hooks.set(func(h *harnessHooks) { h.noSteer = true })
	s, a := f.working("t")
	f.tell(a.ID, "after the turn")

	draining := make(chan struct{})
	f.onStop(a.ID, func(n int32) {
		if n == 0 {
			close(draining)
		}
	})
	stopped := make(chan error, 1)
	go func() { stopped <- f.mgr.Stop(f.ctx()) }()
	<-draining
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
	require.NoError(t, <-stopped)

	assert.Equal(t, 1, f.pending(a.ID))
	evs, err := f.state.Events.ReadAfter(context.Background(), 0, 500)
	require.NoError(t, err)
	for _, e := range evs {
		assert.NotEqual(t, api.EventDelivered, api.EventType(e.Type), "nothing delivered during the drain")
	}
}
