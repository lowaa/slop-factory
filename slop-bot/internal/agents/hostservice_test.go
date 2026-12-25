package agents_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Tests of taking the host out of service: what a cordon and a drain stop,
// what they leave alone, and that both outlive the daemon.

const (
	hostCordoned   = string(api.EventHostCordoned)
	hostDraining   = string(api.EventHostDraining)
	hostDrained    = string(api.EventHostDrained)
	hostUncordoned = string(api.EventHostUncordoned)
)

func (f *fixture) cordon() *agents.HostReport {
	f.t.Helper()
	r, err := f.mgr.Cordon(f.ctx(), ident.UserPrincipal())
	require.NoError(f.t, err)
	return r
}

func (f *fixture) drain(timeout time.Duration) *agents.HostReport {
	f.t.Helper()
	r, err := f.mgr.Drain(f.ctx(), ident.UserPrincipal(), timeout)
	require.NoError(f.t, err)
	return r
}

func (f *fixture) uncordon() *agents.HostReport {
	f.t.Helper()
	r, err := f.mgr.Uncordon(f.ctx(), ident.UserPrincipal())
	require.NoError(f.t, err)
	return r
}

func (f *fixture) host() *agents.HostReport {
	f.t.Helper()
	r, err := f.mgr.Host(f.ctx())
	require.NoError(f.t, err)
	return r
}

// quiet runs a pass of the scheduler to its end, and requires that nothing
// has started an agent, or a turn, since the event log's cursor.
func (f *fixture) quiet() {
	f.t.Helper()
	f.pass()
	f.mgr.WaitStarts()
	evs, err := f.state.Events.ReadAfter(f.ctx(), f.cursor, 10000)
	require.NoError(f.t, err)
	started := ofType("", agents.EventSpawned, agents.EventResumed, agents.EventDelivered)
	for i := range evs {
		require.False(f.t, started(&evs[i]), "%s of agent %s", evs[i].Type, evs[i].Agent)
	}
}

func TestACordonedHostStartsNoNewTicketAndItsAgentsCarryOn(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "concurrency: {max_active: 2, max_live: 4}\n")
	s, a := f.waitingAgent("mine", nil)
	r := f.cordon()
	assert.True(t, r.Changed)
	assert.Equal(t, state.HostCordoned, r.State)
	assert.Equal(t, t0, r.Since)
	f.await(hostCordoned, nil)

	f.file("new", nil)
	f.file("new and urgent", func(nt *tickets.NewTicket) { nt.Urgent = true })
	f.quiet()

	f.tell(a.Agent, "CSV")
	assert.Contains(t, f.user(s).Text, "CSV", "the agent it has takes messages")
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart}, fake.Command{Cmd: fake.CmdExit, Code: 3})
	assert.Contains(t, f.user(f.session()).Text, "may have been cut short", "and is resumed after a crash")

	f.uncordon()
	f.awaitExcept(hostUncordoned, nil, ofType("", agents.EventSpawned))
	f.await(agents.EventSpawned, nil)
	f.await(agents.EventSpawned, nil)
}

// A ticket the user moves is one the host had: its next agent starts.
func TestACordonedHostStartsTheNextAgentOfAMovedTicket(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, moveCfg, bothHarnesses)
	_, agent := f.waitingAgent("mine", nil)
	f.cordon()
	_, err := f.moveTo(agent.Ticket, "codex")
	require.NoError(t, err)
	f.awaitMoved(agent.Agent, agent.Ticket, "codex")
}

func TestADrainWaitsForTheTurnThenHoldsEverythingForTheUncordon(t *testing.T) {
	t.Parallel()
	f := newSteppedFixture(t, oneSlot)
	s, a := f.working("mid-turn")
	f.clock.Advance(time.Minute)
	r := f.drain(0)
	assert.True(t, r.Changed)
	assert.False(t, r.Drained())
	assert.Equal(t, []agents.HostAgent{{ID: a.ID, Ticket: a.Ticket, Doing: agents.DoingTurn, Since: t0}}, r.Left)
	f.quiet()
	f.file("new", nil)

	// Not steered into the turn either, which would then go on for longer.
	f.tell(a.ID, "use CSV")
	f.mgr.Handled(f.ctx(), a.ID)
	f.quiet()

	// The turn ends without a reason, which nudges an agent in service.
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
	none := ofType("", agents.EventDelivered, agents.EventSpawned)
	f.awaitExcept(agents.EventState, func(e *state.Event) bool { return e.Agent == a.ID && toState(state.StateIdle)(e) }, none)
	f.pass() // parks it
	f.awaitExcept(agents.EventParked, of(a.ID), none)
	f.startsOver()
	f.pass() // finds nothing left to wait for
	f.awaitExcept(hostDrained, nil, none)
	assert.True(t, f.mgr.IsParked(a.ID))
	r = f.host()
	assert.True(t, r.Drained())
	assert.Empty(t, r.Left)
	assert.Empty(t, f.wts.cleanups.all(), "its worktree is kept")

	f.tell(a.ID, "and quote the fields")
	f.quiet()
	assert.Equal(t, 2, f.pending(a.ID))

	f.uncordon()
	f.pass()
	f.awaitExcept(agents.EventResumed, of(a.ID), ofType("", agents.EventSpawned))
	resumed := f.session()
	assert.Equal(t, s.ID, resumed.ID, "the same conversation")
	got := f.user(resumed).Text
	assert.Contains(t, got, "use CSV")
	assert.Contains(t, got, "and quote the fields")
	// The one slot went to the paused agent before the new ticket.
	f.startsOver()
	f.turn(resumed, func() { f.ask(ident.AgentPrincipal(a.ID, a.Ticket)) })
	f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == a.ID && toState(state.StateWaitingUser)(e) })
	f.pass()
	f.await(agents.EventSpawned, nil)
}

// The nudge a turn's end calls for is queued like any message: it starts
// nothing until the host is back.
func TestAnAgentPausedAtATurnsEndIsNudgedAfterTheUncordon(t *testing.T) {
	t.Parallel()
	f := freeRunning(t, oneSlot)
	s, _ := f.working("t")
	f.drain(0)
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
	f.awaitExcept(hostDrained, nil, ofType("", agents.EventDelivered))
	f.quiet()
	f.uncordon()
	assert.Contains(t, f.user(f.session()).Text, "without saying why")
}

func TestADrainPausesAWaitingAgentAtOnceAndKeepsWhatItWaitsOn(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	s, a := f.waitingAgent("t", nil)
	f.drain(0)
	f.await(hostDrained, nil)
	rec := f.agentFor(a.Ticket)
	assert.Equal(t, state.StateWaitingUser, rec.State)
	assert.NotNil(t, rec.ParkedAt)
	assert.Equal(t, 1, f.openAsks(a.Agent))

	f.uncordon()
	f.quiet()
	assert.True(t, f.mgr.IsParked(a.Agent), "it has no work: nothing resumes it")
	f.tell(a.Agent, "CSV")
	resumed := f.session()
	assert.Equal(t, s.ID, resumed.ID)
	assert.Contains(t, f.user(resumed).Text, "CSV")
}

func TestAPlanLimitsResetStartsNothingOnADrainedHost(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	s, _, a := f.startedAgent("t", nil)
	reset := t0.Add(time.Hour)
	f.failAtLimit(s, a, reset)
	f.drain(0)
	f.await(hostDrained, nil)
	f.clock.Advance(2 * time.Hour)
	f.quiet()
	f.uncordon()
	assert.Contains(t, f.user(f.session()).Text, "plan limit")
}

func TestADrainsTimeoutCutsTheTurnShortAndTheUncordonPicksItUp(t *testing.T) {
	t.Parallel()
	f := freeRunning(t, oneSlot)
	s, a := f.working("t")
	r := f.drain(10 * time.Minute)
	assert.Equal(t, t0.Add(10*time.Minute), r.Deadline)
	f.quiet()
	f.clock.Advance(10*time.Minute - time.Second)
	f.quiet()
	assert.Zero(t, f.mgr.ParksAsked())
	assert.Len(t, f.host().Left, 1, "not before its deadline")

	f.clock.Advance(time.Second)
	f.mgr.Kick()
	_, err := s.Expect(f.ctx(), fake.RepInterrupt)
	require.NoError(t, err)
	f.await(hostDrained, nil)
	assert.True(t, f.mgr.IsParked(a.ID))

	f.uncordon()
	resumed := f.session()
	assert.Equal(t, s.ID, resumed.ID)
	assert.Contains(t, f.user(resumed).Text, "cut short")
}

// A drain already waiting can be given a deadline: it is the same drain.
func TestADrainAskedAgainWithATimeoutKeepsWhenItBegan(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	s, _ := f.working("t")
	f.drain(0)
	f.clock.Advance(time.Hour)
	assert.False(t, f.drain(0).Changed)
	r := f.drain(time.Minute)
	assert.True(t, r.Changed)
	assert.Equal(t, t0, r.Since)
	assert.Equal(t, t0.Add(time.Hour+time.Minute), r.Deadline)
	f.clock.Advance(time.Minute)
	f.mgr.Kick()
	_, err := s.Expect(f.ctx(), fake.RepInterrupt)
	require.NoError(t, err)
	f.await(hostDrained, nil)
	assert.False(t, f.drain(time.Minute).Changed, "nothing is left to cut short")
	assert.True(t, f.host().Drained())
}

func TestCordonAndUncordonAskedAgainChangeNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	assert.False(t, f.uncordon().Changed)
	f.cordon()
	f.clock.Advance(time.Hour)
	r := f.cordon()
	assert.False(t, r.Changed)
	assert.Equal(t, t0, r.Since)

	f.drain(0)
	f.await(hostDrained, nil)
	r = f.cordon()
	assert.False(t, r.Changed)
	assert.Equal(t, state.HostDraining, r.State, "a cordon doesn't undo a drain")
	assert.True(t, r.Drained())
	assert.True(t, f.uncordon().Changed)
	assert.False(t, f.uncordon().Changed)
	assert.Equal(t, 1, f.count(ofType("", hostCordoned)))
	assert.Equal(t, 1, f.count(ofType("", hostUncordoned)))
}

func TestOnlyTheUserTakesTheHostOutOfService(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	agent := ident.AgentPrincipal("a", "1")
	_, err := f.mgr.Cordon(f.ctx(), agent)
	require.ErrorIs(t, err, agents.ErrUserOnly)
	_, err = f.mgr.Drain(f.ctx(), agent, 0)
	require.ErrorIs(t, err, agents.ErrUserOnly)
	_, err = f.mgr.Uncordon(f.ctx(), agent)
	require.ErrorIs(t, err, agents.ErrUserOnly)
	_, err = f.mgr.Drain(f.ctx(), ident.UserPrincipal(), -time.Second)
	require.ErrorIs(t, err, agents.ErrDrainTimeout)
	assert.Equal(t, state.HostInService, f.host().State)
}

func TestACordonOutlivesARestart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "concurrency: {max_active: 2, max_live: 4}\n")
	s, a := f.waitingAgent("mine", nil)
	f.cordon()
	f.restartWith(func() { f.file("new", nil) })
	f.await(hostCordoned, nil)
	resumed := f.session()
	assert.Equal(t, s.ID, resumed.ID, "the agent it has is resumed")
	f.awaitExcept(agents.EventResumed, of(a.Agent), ofType("", agents.EventSpawned))
	f.quiet()
	assert.Equal(t, t0, f.host().Since)
	f.uncordon()
	f.await(agents.EventSpawned, nil)
}

func TestADrainedHostComesBackDrained(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	s, a := f.working("t")
	f.drain(0)
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
	f.await(hostDrained, nil)
	since := f.host().DrainedAt
	f.clock.Advance(time.Hour)

	f.restartWith(func() { f.file("new", nil) })
	f.quiet()
	r := f.host()
	assert.True(t, r.Drained())
	assert.True(t, since.Equal(r.DrainedAt))
	f.tell(a.ID, "use CSV")
	f.quiet()

	f.uncordon()
	resumed := f.session()
	assert.Equal(t, s.ID, resumed.ID)
	assert.Contains(t, f.user(resumed).Text, "use CSV")
}

// A restart mid-drain stops the turn itself: with no session to take back,
// the agent comes back paused, and the drain is over.
func TestADrainingHostRestartedPausesTheAgentWhoseSessionIsGone(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	s, a := f.working("t")
	f.drain(0)
	f.onStop(a.ID, func(int32) {})
	require.Error(t, f.stopPastTheGrace())
	f.startAgain()
	f.awaitExcept(hostDrained, nil, ofType(a.ID, agents.EventResumed, agents.EventDelivered))
	assert.True(t, f.mgr.IsParked(a.ID))
	assert.Zero(t, f.active(state.PoolNormal), "a paused agent holds no slot")

	f.uncordon()
	resumed := f.session()
	assert.Equal(t, s.ID, resumed.ID)
	assert.Contains(t, f.user(resumed).Text, "restarted")
}

// A crash while draining leaves nothing to wait for: the agent is paused
// rather than recovered.
func TestAnAgentThatCrashesDuringADrainIsPausedNotRestarted(t *testing.T) {
	t.Parallel()
	f := freeRunning(t, oneSlot)
	s, a := f.working("t")
	f.drain(0)
	f.do(s, fake.Command{Cmd: fake.CmdExit, Code: 3})
	f.await(hostDrained, nil)
	assert.True(t, f.mgr.IsParked(a.ID))
	f.uncordon()
	resumed := f.session()
	assert.Equal(t, s.ID, resumed.ID)
	f.user(resumed)
}

// The start a drain finds under way finishes, and the agent it made is
// paused once its first turn ends.
func TestADrainWaitsForAnAgentThatIsStarting(t *testing.T) {
	t.Parallel()
	f := freeRunning(t, oneSlot)
	entered, release := make(chan struct{}), make(chan struct{})
	f.hooks.set(func(h *harnessHooks) {
		h.start = func(context.Context, *harness.Workspace, *harness.ConversationRef) error {
			close(entered)
			<-release
			return nil
		}
	})
	tk := f.file("t", nil)
	<-entered
	r := f.drain(0)
	require.Len(t, r.Left, 1)
	assert.Equal(t, tk.ID, r.Left[0].Ticket)
	assert.Equal(t, agents.DoingStart, r.Left[0].Doing)
	f.hooks.set(func(h *harnessHooks) { h.start = nil })
	close(release)
	s := f.session()
	a := f.kickedOff(s, tk.ID)
	f.turn(s, func() { f.ask(ident.AgentPrincipal(a.ID, tk.ID)) })
	f.await(hostDrained, nil)
	assert.True(t, f.mgr.IsParked(a.ID))
}

func TestADrainWaitsForAnAttachedPersonPastItsTimeout(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	s, a := f.working("t")
	f.attached(s, a, &agents.AttachRequest{})
	f.await(agents.EventState, toState(state.StateAttached))
	r := f.drain(time.Second)
	require.Len(t, r.Left, 1)
	assert.Equal(t, agents.DoingAttached, r.Left[0].Doing)
	f.clock.Advance(2 * time.Second)
	f.quiet()
	assert.False(t, f.host().Drained())

	_, err := f.mgr.HandBack(f.ctx(), a.ID, holder, "the person quit the TUI")
	require.NoError(t, err)
	f.awaitExcept(hostDrained, nil, ofType(a.ID, agents.EventDelivered))
	assert.True(t, f.mgr.IsParked(a.ID))
}

// Someone typing in an unattached TUI session refuses its stop. They are
// waited for, and asked again.
func TestADrainWaitsForAPersonInTheSession(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	_, a := f.waitingAgent("t", nil)
	f.hooks.set(func(h *harnessHooks) { h.attached = true })
	f.drain(time.Minute)
	f.await(agents.EventParkRefused, of(a.Agent))
	f.mgr.WaitStarts()
	r := f.host()
	require.Len(t, r.Left, 1)
	assert.Equal(t, agents.DoingPersonIn, r.Left[0].Doing)

	f.hooks.set(func(h *harnessHooks) { h.attached = false })
	f.clock.Advance(time.Hour)
	f.mgr.Kick()
	f.await(hostDrained, nil)
}

func TestATicketCancelledOrDoneDuringADrainEndsAsNormal(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "concurrency: {max_active: 2, max_live: 4}\n")
	s1, tk1, a1 := f.startedAgent("done", func(nt *tickets.NewTicket) { nt.Status = tickets.StatusOpen })
	f.do(s1, fake.Command{Cmd: fake.CmdTurnStart})
	f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == a1.Agent && toState(state.StateWorking)(e) })
	_, a2 := f.waitingAgent("cancelled", nil)
	require.NoError(t, f.mgr.Done(f.ctx(), a1, "built"))
	f.drain(0)
	f.await(agents.EventParked, of(a2.Agent))
	f.do(s1, fake.Command{Cmd: fake.CmdTurnEnd})
	f.await(agents.EventFinished, of(a1.Agent))
	f.await(hostDrained, nil)
	assert.Equal(t, tickets.StatusDone, f.ticket(tk1.ID).Status)

	cancelled := tickets.StatusCancelled
	_, err := f.tickets.Update(f.ctx(), ident.UserPrincipal(), a2.Ticket, &tickets.TicketChange{Status: &cancelled})
	require.NoError(t, err)
	f.await(agents.EventFinished, of(a2.Agent))
	assert.True(t, f.host().Drained())
}

// Once drained, a host doesn't go back to draining for a cleanup: nothing
// would say when that was over.
func TestADrainedHostStaysDrainedWhileAnEndedAgentIsCleanedUp(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	_, a := f.waitingAgent("t", nil)
	f.drain(0)
	f.await(hostDrained, nil)
	cleaning, release := make(chan struct{}), make(chan struct{})
	f.wts.beforeCleanup = func() { close(cleaning); <-release }
	cancelled := tickets.StatusCancelled
	_, err := f.tickets.Update(f.ctx(), ident.UserPrincipal(), a.Ticket, &tickets.TicketChange{Status: &cancelled})
	require.NoError(t, err)
	<-cleaning
	r := f.host()
	close(release)
	assert.True(t, r.Drained())
	assert.Len(t, r.Left, 1)
	f.await(agents.EventFinished, of(a.Agent))
}

func TestAttachingAPausedAgentIsRefusedWhileTheHostDrains(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	_, a := f.waitingAgent("t", nil)
	f.drain(0)
	f.await(hostDrained, nil)
	_, err := f.mgr.Attach(f.ctx(), &agents.AttachRequest{Target: string(a.Agent), Holder: holder})
	require.ErrorIs(t, err, agents.ErrHostDraining)
	assert.Contains(t, err.Error(), "slop-bot uncordon")
}

// A drain only in memory would be forgotten by a restart: one that can't be
// recorded isn't begun.
func TestADrainThatCantBeRecordedIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	f.failOn("BEFORE INSERT ON settings")
	_, err := f.mgr.Drain(f.ctx(), ident.UserPrincipal(), 0)
	require.Error(t, err)
	f.dropFailure()
	assert.Equal(t, state.HostInService, f.host().State)
	f.file("t", nil)
	f.await(agents.EventSpawned, nil)
}

// A scheduler pass reads the queue and the tickets before it starts what it
// found: a cordon or a drain made meanwhile holds for what it goes on to
// start.
func TestAPassUnderWayStartsNothingOnceTheHostIsOutOfService(t *testing.T) {
	t.Parallel()
	f := freeRunning(t, oneSlot)
	_, a := f.waitingAgent("t", nil)
	next := f.unassigned("next")
	f.cordon()
	assert.False(t, f.mgr.Admits(next.ID))
	f.drain(0)
	f.await(hostDrained, nil)
	assert.False(t, f.mgr.Admits(next.ID))
	f.tell(a.Agent, "CSV")
	f.mgr.UnparkWhenServed(a.Agent)
	f.quiet()
	assert.True(t, f.host().Drained())
	f.uncordon()
	f.user(f.session())
}
