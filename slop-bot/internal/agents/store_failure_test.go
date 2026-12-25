package agents_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentstore"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// These tests are for the manager's reaction to a store that can't write
// (state.db made to refuse the one write by a trigger) or a ticketing system
// that can't answer: it warns and carries on, or gives the failure back,
// never leaves a half-done change it doesn't say.

// noAgentTicket files a ticket nobody is assigned, so the scheduler starts
// nothing for it: for a test in which no agent runs (a start that fails
// first, a record nothing drives). One whose agent runs takes
// usersBlockedTicket, since a pass stops the agent of a ticket that isn't
// the user's.
//
// It returns once the scheduler is done with the ticket's creation, so a test
// that then gives it an agent doesn't race the creation's sync, which would
// find that agent on a ticket that isn't the user's and stop it.
func (f *fixture) noAgentTicket() *tickets.Ticket {
	f.t.Helper()
	tk := f.file("t", func(nt *tickets.NewTicket) { nt.Assignee = "" })
	// The scheduler records a ticket event, syncs its ticket and evaluates
	// in one pass: the event recorded, the next pass to end follows them.
	f.passIfStepped()
	f.await(string(api.EventTicketCreated), func(e *state.Event) bool { return e.Ticket == tk.ID })
	f.pass()
	return tk
}

// usersBlockedTicket files a ticket of the user's, so its agent isn't
// stopped and its recovery resumes it, but blocked, so the scheduler doesn't
// start one of its own.
func (f *fixture) usersBlockedTicket() *tickets.Ticket {
	f.t.Helper()
	return f.usersBlockedTicketWith(nil)
}

// usersBlockedTicketWith is usersBlockedTicket with mut applied to it first.
func (f *fixture) usersBlockedTicketWith(mut func(*tickets.NewTicket)) *tickets.Ticket {
	f.t.Helper()
	blocker := f.unassigned("blocker")
	return f.file("t", func(nt *tickets.NewTicket) {
		if mut != nil {
			mut(nt)
		}
		nt.Status, nt.BlockedOn = tickets.StatusOpen, []ident.TicketID{blocker.ID}
	})
}

// deadAgent records a live agent for tk that no process runs, as one whose
// harness died and nothing has resumed yet.
func (f *fixture) deadAgent(tk *tickets.Ticket) *state.Agent {
	f.t.Helper()
	a, err := f.state.Agents.Create(context.Background(), &state.NewAgent{
		ID: ident.AgentID("dead-" + string(tk.ID)), Ticket: tk.ID, Harness: "claude-code", Driver: fake.Driver,
		Pool: state.PoolNormal, State: state.StateIdle, Reason: "test", TokenHash: control.HashToken("token"),
	})
	require.NoError(f.t, err)
	return a
}

func TestAFailedMergeRevokeIsWarnedOf(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.noAgentTicket()
	require.NoError(t, f.state.MergeGrants.Grant(f.ctx(), tk.ID, state.UserParty, nil))
	f.failOn("BEFORE DELETE ON merge_grants")

	f.mgr.RevokeMerge(f.ctx(), tk.ID)

	assert.Contains(t, f.logs.String(), "clearing a merge authorisation")
	assert.Contains(t, f.logs.String(), string(tk.ID))
}

func TestANoticeThatCantBeQueuedIsNotDelivered(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, _, agent := f.startedAgent("t", nil)
	f.failOn("BEFORE INSERT ON messages WHEN NEW.kind = 'system'")

	assert.False(t, f.mgr.EnqueueNotice(f.ctx(), agent.Agent, "a notice"))

	assert.Contains(t, f.logs.String(), "queueing a notice")
	pending, err := f.state.Messages.Pending(f.ctx(), state.AgentParty(agent.Agent))
	require.NoError(t, err)
	assert.Empty(t, pending)
	_ = s
}

// A harness that can't take a message mid-turn gets it at the turn's end,
// not at once.
func TestAMidTurnMessageWaitsForTheTurnsEndWhenTheDriverCantSteer(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	f.hooks.set(func(h *harnessHooks) { h.noSteer = true })
	s, tk, agent := f.startedAgent("t", nil)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	f.await(agents.EventState, toState(state.StateRefining))

	_, err := f.mgr.Tell(f.ctx(), ident.UserPrincipal(), string(tk.ID), "main is red", false)
	require.NoError(t, err)

	pending, err := f.state.Messages.Pending(f.ctx(), state.AgentParty(agent.Agent))
	require.NoError(t, err)
	require.Len(t, pending, 1, "held, not sent mid-turn")
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
	got := f.user(s)
	assert.False(t, got.MidTurn)
	assert.Contains(t, got.Text, "main is red")
}

// A nudge whose count can't be written still goes: the machine counts it,
// and its record is written again once state.db takes it.
func TestANudgeWhoseCountCantBeWrittenGoesAndIsWrittenLater(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, tk, _ := f.startedAgent("t", nil)
	f.failOn("BEFORE UPDATE OF nudges ON agent_runs")

	f.turn(s, nil)
	nudged := f.await(agents.EventNudged, nil)
	assert.Contains(t, string(nudged.Payload), `"nudge":1`)
	assert.Contains(t, f.logs.String(), "recording a state")
	assert.Zero(t, f.agentFor(tk.ID).Nudges, "not written yet")

	f.dropFailure()
	f.clock.Advance(agentstore.DefaultBackoff.First)
	f.await(agents.EventState, toState(state.StateIdle))
	assert.Equal(t, 1, f.agentFor(tk.ID).Nudges)
}

// A state that can't be recorded is warned of, and the agent's life goes
// on; the log says the move only once state.db has it, when the record is
// written again, so the two never disagree.
func TestAStateThatCantBeRecordedIsWarnedOfAndLoggedOnceWritten(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, tk, _ := f.startedAgent("t", nil)
	a := f.agentFor(tk.ID)
	f.failOn("BEFORE UPDATE OF state ON agents")

	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	<-f.logs.seen("recording a state")
	// Taken after the move, and its rewrite armed.
	f.tell(a.ID, "carry on")
	assert.Equal(t, state.StateStarting, f.agentFor(tk.ID).State, "the record kept the last state it could write")
	assert.Zero(t, f.refinings(a.ID), "not logged while state.db hasn't it")

	f.dropFailure()
	f.clock.Advance(agentstore.DefaultBackoff.First)
	f.await(agents.EventState, toState(state.StateRefining))
	assert.Equal(t, state.StateRefining, f.agentFor(tk.ID).State)
	assert.Equal(t, 1, f.refinings(a.ID))
}

// refinings counts the agent's logged moves to refining.
func (f *fixture) refinings(id ident.AgentID) int {
	f.t.Helper()
	evs, err := f.state.Events.ReadAfter(f.ctx(), 0, 1000)
	require.NoError(f.t, err)
	n := 0
	for i := range evs {
		if evs[i].Agent == id && string(evs[i].Type) == agents.EventState && strings.Contains(string(evs[i].Payload), `"to":"refining"`) {
			n++
		}
	}
	return n
}

// A blocker notice whose record can't be written is told once all the same:
// the machine knows it told it, whatever state.db has yet.
func TestABlockerNoticeWhoseRecordCantBeWrittenIsToldOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	blocker := f.unassigned("blocker")
	s, tk, agent := f.openAndStarted("t")
	f.failOn("BEFORE UPDATE OF blocked_told ON agent_runs")
	_, err := f.tickets.AddBlocker(context.Background(), ident.UserPrincipal(), tk.ID, blocker.ID)
	require.NoError(t, err)
	assert.Contains(t, f.user(s).Text, "now blocked")
	// The notice can go out before the told mark whose record fails.
	require.True(t, f.mgr.Handled(f.ctx(), agent.Agent))

	require.NoError(t, f.mgr.Sync(f.ctx(), tk.ID), "offered again")

	assert.Equal(t, 1, f.systemMessages(agent.Agent, "now blocked"), "told once")
	assert.Contains(t, f.logs.String(), "recording a state")
	assert.False(t, f.agentFor(tk.ID).BlockedTold, "not written yet")
}

// A blocker notice that can't be queued isn't recorded told until it is,
// so a restart before then tells it again; once it lands it is delivered
// and recorded.
func TestABlockerNoticeIsRecordedToldOnlyOnceQueued(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	blocker := f.unassigned("blocker")
	s, tk, agent := f.openAndStarted("t")
	f.failOn("BEFORE INSERT ON messages WHEN NEW.kind = 'system'")
	queueing := f.logs.seen("queueing a notice")

	_, err := f.tickets.AddBlocker(context.Background(), ident.UserPrincipal(), tk.ID, blocker.ID)
	require.NoError(t, err)
	<-queueing
	// The failure is logged before its retry's timer is set: the clock is
	// moved on below only once the step that set it is done.
	require.True(t, f.mgr.Handled(f.ctx(), agent.Agent))
	require.NoError(t, f.mgr.Sync(f.ctx(), tk.ID), "offered again while it is owed")
	assert.False(t, f.agentFor(tk.ID).BlockedTold, "not told yet")

	f.dropFailure()
	f.clock.Advance(agentstore.DefaultBackoff.First)
	assert.Contains(t, f.user(s).Text, "now blocked")
	// The notice can go out before its told mark is handled: a delivery
	// queued ahead of the mark, by the Sync, finds it once it is queued.
	require.True(t, f.mgr.Handled(f.ctx(), agent.Agent))
	assert.True(t, f.agentFor(tk.ID).BlockedTold, "recorded once queued")
	assert.Equal(t, 1, f.systemMessages(agent.Agent, "now blocked"), "told once")
}

func TestAConversationIdThatCantBeRecordedDoesntStopTheAgent(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	f.failOn("BEFORE UPDATE OF conversation_id ON agents")
	f.file("t", nil)

	f.await(agents.EventSpawned, nil)

	assert.Contains(t, f.logs.String(), "recording the conversation id")
	assert.Contains(t, f.user(f.session()).Text, "assigned ticket", "the agent is running and was given its ticket")
}

func TestAnAgentThatCantBeRecordedIsNotStarted(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.noAgentTicket()
	f.failOn("BEFORE INSERT ON agents")

	err := f.mgr.SpawnAgent(f.ctx(), tk, state.PoolNormal)

	require.ErrorContains(t, err, "injected failure")
	_, err = f.state.Agents.LiveForTicket(f.ctx(), tk.ID)
	assert.ErrorIs(t, err, state.ErrNotFound)
}

func TestAnAgentThatCantBeEndedInItsRecordIsWarnedOf(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.noAgentTicket()
	a := f.deadAgent(tk)
	f.failOn("BEFORE UPDATE OF ended_at ON agents")
	f.setStatus(tk.ID, tickets.StatusCancelled)

	// Its ticket ended while nothing ran it: its machine, restored, ends
	// it, and the write that fails is warned of, for its store to retry.
	require.NoError(t, f.mgr.Sync(f.ctx(), tk.ID), "a write after the reads is warned of")

	assert.Contains(t, f.logs.String(), "recording a state; it is written again later")
	got, err := f.state.Agents.Get(f.ctx(), a.ID)
	require.NoError(t, err)
	assert.Nil(t, got.EndedAt)
}

func TestASyncThatCantReadItsTicketLeavesTheAgentAlone(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.noAgentTicket()
	a := f.deadAgent(tk)
	f.racing.failGet(tk.ID, errors.New("tickets are gone"))
	f.setStatus(tk.ID, tickets.StatusCancelled)

	// The ticket ended, but the manager can't see that: it doesn't guess.
	require.Error(t, f.mgr.Sync(f.ctx(), tk.ID), "and says so, for the scheduler to try again")

	got, err := f.state.Agents.Get(f.ctx(), a.ID)
	require.NoError(t, err)
	assert.Nil(t, got.EndedAt)
}

func TestRecoveringAnAgentThatIsGoneOrEndedDoesNothing(t *testing.T) {
	t.Parallel()
	f := newSteppedFixture(t, "")
	var starts atomic.Int32
	f.hooks.set(func(h *harnessHooks) {
		h.start = func(context.Context, *harness.Workspace, *harness.ConversationRef) error {
			starts.Add(1)
			return nil
		}
	})
	tk := f.usersBlockedTicket()
	f.mgr.Recover(f.ctx(), "no-such-agent")

	a := f.deadAgent(tk)
	_, err := f.state.Agents.SetState(f.ctx(), &state.Transition{Agent: a.ID, To: state.StateDone, Reason: "ended"})
	require.NoError(t, err)
	f.mgr.Recover(f.ctx(), a.ID)

	got, err := f.state.Agents.Get(f.ctx(), a.ID)
	require.NoError(t, err)
	assert.Zero(t, got.Recoveries, "no resume was counted")
	assert.Zero(t, starts.Load(), "no harness was started")
	assert.Equal(t, state.StateDone, got.State)
	assert.False(t, f.mgr.Handled(f.ctx(), a.ID), "no machine was restored for it")
	assert.Empty(t, f.logs.String(), "nothing was tried, so nothing failed")
}

func TestAnAgentThatCantBeResumedIsGivenUpOnUnlessTheDaemonIsStopping(t *testing.T) {
	t.Parallel()
	cantStart := func(context.Context, *harness.Workspace, *harness.ConversationRef) error {
		return errors.New("no such harness")
	}
	t.Run("running", func(t *testing.T) {
		t.Parallel()
		f := newSteppedFixture(t, "")
		f.hooks.set(func(h *harnessHooks) { h.start = cantStart })
		tk := f.usersBlockedTicket()
		a := f.deadAgent(tk)

		f.mgr.Recover(f.ctx(), a.ID)

		got, err := f.state.Agents.Get(f.ctx(), a.ID)
		require.NoError(t, err)
		assert.Equal(t, state.StateReleased, got.State)
		assert.NotNil(t, got.EndedAt)
	})
	t.Run("stopping", func(t *testing.T) {
		t.Parallel()
		f := newSteppedFixture(t, "")
		f.hooks.set(func(h *harnessHooks) { h.start = cantStart })
		tk := f.usersBlockedTicket()
		a := f.deadAgent(tk)
		f.mgr.CancelBase()

		f.mgr.Recover(f.ctx(), a.ID)

		got, err := f.state.Agents.Get(f.ctx(), a.ID)
		require.NoError(t, err)
		assert.Nil(t, got.EndedAt, "left for the next start to try again")
		assert.Equal(t, 1, got.Recoveries)
	})
}

// An agent given up on whose ticket is under way (not waiting to be
// started) leaves the ticket as it is: the user is told it has no agent,
// and how to start one.
func TestAnAgentGivenUpOnAnInProgressTicketTellsTheUser(t *testing.T) {
	t.Parallel()
	f := newSteppedFixture(t, "")
	f.hooks.set(func(h *harnessHooks) {
		h.start = func(context.Context, *harness.Workspace, *harness.ConversationRef) error {
			return errors.New("no such harness")
		}
	})
	tk := f.noAgentTicket()
	f.setStatus(tk.ID, tickets.StatusOpen)
	f.setStatus(tk.ID, tickets.StatusInProgress)
	// The user's, so its recovery isn't refused.
	f.assign(tk.ID, "ada")
	a := f.deadAgent(tk)

	f.mgr.Recover(f.ctx(), a.ID)

	told := f.await(agents.EventUserTold, func(e *state.Event) bool { return strings.Contains(string(e.Payload), "was released") })
	assert.Contains(t, string(told.Payload), "--status open")
	assert.Equal(t, tickets.StatusInProgress, f.ticket(tk.ID).Status, "left under way, not parked")
}

// A recovery whose count can't be written is tried all the same: the
// machine counts it, and bounds the crash loop, whatever state.db has yet.
func TestARecoveryWhoseCountCantBeWrittenIsTried(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.usersBlockedTicket()
	a := f.deadAgent(tk)
	f.failOn("BEFORE UPDATE OF recoveries ON agent_runs")

	f.mgr.Recover(f.ctx(), a.ID)

	f.await(agents.EventResumed, nil)
	assert.Contains(t, f.logs.String(), "recording a state")
	assert.Zero(t, f.agentFor(tk.ID).Recoveries, "not written yet")
}

// A harness that dies while a start for its ticket is in flight is recovered
// once that start settles, not before and not never.
func TestARecoveryThatWaitedForAStartRunsWhenItSettles(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.usersBlockedTicket()
	a := f.deadAgent(tk)
	hold := make(chan struct{})

	require.True(t, f.mgr.RecoverWhenStartSettles(a.ID, tk.ID, hold))
	got, err := f.state.Agents.Get(f.ctx(), a.ID)
	require.NoError(t, err)
	require.Zero(t, got.Recoveries, "waiting for the start in flight")
	close(hold)
	f.mgr.WaitStarts()

	got, err = f.state.Agents.Get(f.ctx(), a.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, got.Recoveries, "recovered once the start settled")
}

func TestAdvanceToGivesBackWhyATicketCantBeWalked(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	by := ident.UserPrincipal()

	t.Run("it can't be read", func(t *testing.T) {
		tk := f.noAgentTicket()
		f.racing.failGet(tk.ID, errors.New("tickets are gone"))
		err := f.mgr.AdvanceTo(f.ctx(), by, tk.ID, tickets.StatusInProgress)
		require.ErrorContains(t, err, "tickets are gone")
	})
	t.Run("it is off the path", func(t *testing.T) {
		tk := f.noAgentTicket()
		f.setStatus(tk.ID, tickets.StatusDiscussion)
		err := f.mgr.AdvanceTo(f.ctx(), by, tk.ID, tickets.StatusInProgress)
		require.ErrorIs(t, err, agents.ErrCantFinish)
		assert.Equal(t, tickets.StatusDiscussion, f.ticket(tk.ID).Status, "not moved")
	})
	t.Run("a step is refused", func(t *testing.T) {
		tk := f.noAgentTicket()
		f.racing.failUpdate(tk.ID, errors.New("the ticket is locked"))
		err := f.mgr.AdvanceTo(f.ctx(), by, tk.ID, tickets.StatusInProgress)
		require.ErrorContains(t, err, "moving ticket "+string(tk.ID)+" to open")
		require.ErrorContains(t, err, "the ticket is locked")
	})
}

// The lease sweep gives up on an agent whose lease it can't release, rather
// than handing back one it doesn't hold.
// A sweep's hand-back is the machine's: the lease is let go of by the step
// that takes it, and one that can't be written is owed, tried again until
// it lands, rather than holding the hand-back up.
func TestASweepWhoseLeaseCantBeReleasedHandsBackAndOwesTheRelease(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "agents: {attach_lease: 30s}\n")
	s, a := f.working("t")
	f.attached(s, a, &agents.AttachRequest{})
	f.failOn("BEFORE UPDATE ON agents WHEN OLD.mode = 'attached' AND NEW.mode = 'programmatic'")
	f.clock.Advance(time.Hour)

	f.mgr.SweepLeases(f.ctx())

	resumed := f.session()
	assert.True(t, resumed.Resumed, "handed back, and resumed")
	<-f.logs.seen("releasing an attach lease; tried again later")
	got, err := f.state.Agents.Get(f.ctx(), a.ID)
	require.NoError(t, err)
	assert.NotNil(t, got.Lease, "held while its release can't be written")
	f.dropFailure()
}

// A message is claimed before it is sent: one whose claim can't be written
// isn't sent, so it goes once, with the next delivery, rather than once now
// and again when the queue it never left is next delivered.
func TestAMessageWhoseClaimFailsIsSentOnceLater(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, tk, agent := f.startedAgent("t", nil)
	f.turn(s, func() { require.NoError(t, f.mgr.ReadyToMerge(f.ctx(), agent, "")) })
	f.await(agents.EventState, toState(state.StateWaitingMerge))
	var mu sync.Mutex
	sent := map[int64]int{}
	f.hooks.set(func(h *harnessHooks) {
		h.send = func(_ context.Context, a ident.AgentID, msg *harness.Message) error {
			if a == agent.Agent {
				mu.Lock()
				defer mu.Unlock()
				for _, id := range msg.IDs {
					sent[id]++
				}
			}
			return nil
		}
	})
	f.failOn("BEFORE UPDATE OF status ON messages WHEN NEW.status = 'delivered'")
	first, err := f.mgr.Tell(f.ctx(), ident.UserPrincipal(), string(tk.ID), "first", false)
	require.NoError(t, err, "queued, whatever the delivery did")
	f.dropFailure()
	second, err := f.mgr.Tell(f.ctx(), ident.UserPrincipal(), string(tk.ID), "second", false)
	require.NoError(t, err)

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, map[int64]int{first.ID: 1, second.ID: 1}, sent)
}

// A pointer sends the agent to its inbox, so messages it couldn't be
// recorded for stay where the inbox shows them.
func TestAPointerThatCantBeRecordedLeavesItsMessagesInTheInbox(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	a := f.deadAgent(f.noAgentTicket())
	msg, err := f.state.Messages.Enqueue(f.ctx(), &state.NewMessage{From: state.UserParty, To: state.AgentParty(a.ID), Kind: state.KindTell, Body: "hi"})
	require.NoError(t, err)
	require.NoError(t, f.state.Messages.MarkDelivered(f.ctx(), msg.ID, state.DeliveryTurn))
	f.failOn("BEFORE UPDATE OF delivery_path ON messages WHEN NEW.delivery_path = 'pointer'")

	f.mgr.Pointer([]*harness.Message{{IDs: []int64{msg.ID}}})

	inbox, err := f.state.Messages.AgentInbox(f.ctx(), a.ID)
	require.NoError(t, err)
	require.Len(t, inbox, 1)
	assert.Equal(t, msg.ID, inbox[0].ID)
}
