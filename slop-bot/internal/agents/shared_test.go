package agents_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/hosts"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// sharedYAML is a host whose tickets others work too. The fixture's own
// store stands in for the server: what matters here is what the manager
// makes of it.
const sharedYAML = "host: {name: den}\nticketing: {system: slop-tickets, url: 'http://127.0.0.1:1', token_file: /token}\n"

const attic = ident.MachineID("m-attic")

func (f *fixture) release(id ident.TicketID) {
	f.t.Helper()
	_, err := f.tickets.Release(f.ctx(), ident.UserPrincipal(), id, machine)
	require.NoError(f.t, err)
}

func (f *fixture) claimFromAttic(id ident.TicketID) {
	f.t.Helper()
	_, err := f.tickets.Claim(f.ctx(), ident.UserPrincipal(), id, &tickets.Machine{ID: attic, Provides: []string{tickets.HostLabel("attic")}})
	require.NoError(f.t, err)
}

func toldThat(text string) func(*state.Event) bool {
	return func(e *state.Event) bool { return strings.Contains(string(e.Payload), text) }
}

func TestALiveAgentsReleasedTicketIsClaimedAgain(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	_, tk, p := f.startedAgent("Add export", nil)
	f.release(tk.ID)
	require.NoError(t, f.mgr.Sync(f.ctx(), tk.ID))
	assert.Equal(t, machine, f.ticket(tk.ID).ClaimedBy)
	live, err := f.state.Agents.LiveForTicket(f.ctx(), tk.ID)
	require.NoError(t, err)
	assert.Equal(t, p.Agent, live.ID)
}

func TestAnAgentWhoseTicketAnotherHostTookIsStopped(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	s, tk, p := f.startedAgent("Add export", nil)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	f.release(tk.ID)
	f.claimFromAttic(tk.ID)
	require.NoError(t, f.mgr.Sync(f.ctx(), tk.ID))
	f.await(agents.EventUserTold, toldThat("is worked on attic now"))
	f.await(agents.EventFinished, ofType(p.Agent, agents.EventFinished))
	f.noLiveAgent(tk.ID)
	ended, err := f.state.Agents.Get(f.ctx(), p.Agent)
	require.NoError(t, err)
	assert.NotEmpty(t, ended.Worktrees, "only they have what it hadn't pushed")
	assert.Equal(t, attic, f.ticket(tk.ID).ClaimedBy, "and its claim is left alone")
}

// The host was down when its claim was released and another took the ticket:
// its agent isn't resumed.
func TestAnAgentWhoseTicketWasTakenWhileItsHostWasDownIsNotResumed(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	s, tk, p := f.startedAgent("Add export", nil)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	_, err := f.mgr.Ask(f.ctx(), p, "CSV or XLSX?", nil, "")
	require.NoError(t, err)
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
	f.await(agents.EventState, toState(state.StateWaitingUser))
	f.restartWith(func() {
		f.release(tk.ID)
		f.claimFromAttic(tk.ID)
	})
	f.awaitExcept(agents.EventFinished, ofType(p.Agent, agents.EventFinished), ofType(p.Agent, agents.EventResumed, agents.EventReleased))
	ended, err := f.state.Agents.Get(f.ctx(), p.Agent)
	require.NoError(t, err)
	assert.NotEmpty(t, ended.Worktrees)
}

func TestActingOnAnAgentElsewhereSaysWhereItIs(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	tk := f.file("theirs", needing("host:attic"))
	f.claimFromAttic(tk.ID)
	_, err := f.mgr.Tell(f.ctx(), ident.UserPrincipal(), string(tk.ID), "hurry", false)
	require.ErrorIs(t, err, hosts.ErrElsewhere)
	assert.ErrorContains(t, err, "is on attic")
	_, err = f.mgr.Move(f.ctx(), ident.UserPrincipal(), &agents.MoveRequest{Ticket: tk.ID, Spec: tickets.AgentSpec{Harness: "claude-code"}})
	require.ErrorIs(t, err, hosts.ErrElsewhere)
	require.NoError(t, f.mgr.Elsewhere(f.ctx(), "999"), "no such ticket is no other host's")
}

// The server goes away as the ticket is marked done: done was accepted, so
// the agent isn't told otherwise. It finishes when the server is back, and
// its summary is there once.
func TestFinishingWaitsOutAnOutage(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	s, tk, p := f.startedAgent("Add export", nil)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	require.NoError(t, f.mgr.Done(f.ctx(), p, "Exported."))
	failed, heal := f.racing.updatesAway(tk.ID)
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
	select {
	case <-failed:
	case <-f.ctx().Done():
		require.FailNow(t, "it never tried")
	}
	heal()
	stop := f.tick(time.Second)
	defer stop()
	f.awaitExcept(agents.EventFinished, ofType(p.Agent, agents.EventFinished), ofType(p.Agent, agents.EventNudged, agents.EventDelivered))
	done := f.ticket(tk.ID)
	assert.Equal(t, tickets.StatusDone, done.Status)
	require.Len(t, done.Comments, 1)
	assert.Equal(t, "**Done.** Exported.", lastComment(done))
}

// awaitElsewhere is where an agent whose ticket went to attic ends up,
// whoever finds out first: its sync, or its resume.
func (f *fixture) awaitElsewhere(id ident.TicketID, agent ident.AgentID) {
	f.t.Helper()
	f.await(agents.EventUserTold, toldThat("is worked on attic"))
	// The user can be told before the agent's end is saved, or after.
	var ended *state.Agent
	testwait.Until(f.t, "the agent's end to be saved", func() bool {
		var err error
		ended, err = f.state.Agents.Get(f.ctx(), agent)
		require.NoError(f.t, err)
		return ended.EndedAt != nil
	})
	f.noLiveAgent(id)
	assert.NotEmpty(f.t, ended.Worktrees)
	assert.Equal(f.t, attic, f.ticket(id).ClaimedBy)
}

// The server is away as the host comes back, and says only later that
// another host took the ticket.
func TestAnAgentWhoseTicketWasTakenInAnOutageIsNotResumed(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	_, p := f.waitingAgent("Add export", nil)
	tk := f.ticket(p.Ticket)
	// The outage's retries need the clock ticked, and the resume's own bound
	// is on that clock: at a second a millisecond, 2 minutes is less than a
	// loaded machine takes to read the agent's record, and a resume cut
	// short isn't the one that finds the ticket elsewhere.
	f.tune = func(o *agents.Options) { o.StartTimeout = 24 * time.Hour }
	f.restartWith(func() {
		f.release(tk.ID)
		f.claimFromAttic(tk.ID)
		f.racing.failGet(tk.ID, fmt.Errorf("%w: refused", tickets.ErrUnreachable))
	})
	f.racing.healGet(tk.ID)
	stop := f.tick(time.Second)
	defer stop()
	f.awaitElsewhere(tk.ID, p.Agent)
}

func TestTheAgentOfAReleasedTicketThisHostCantTakeBackIsStopped(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	_, tk, p := f.startedAgent("Add export", nil)
	f.release(tk.ID)
	needs := []string{"host:attic"}
	_, err := f.tickets.Update(f.ctx(), ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Needs: &needs})
	require.NoError(t, err)
	require.NoError(t, f.mgr.Sync(f.ctx(), tk.ID))
	f.await(agents.EventUserTold, toldThat("this host can't take it back"))
	f.await(agents.EventFinished, ofType(p.Agent, agents.EventFinished))
	f.noLiveAgent(tk.ID)
	ended, err := f.state.Agents.Get(f.ctx(), p.Agent)
	require.NoError(t, err)
	assert.NotEmpty(t, ended.Worktrees)
	assert.Empty(t, f.ticket(tk.ID).ClaimedBy, "free for a host that can")
}

// A claim that fails for want of an answer is tried again, and takes
// nothing from the agent.
func TestAClaimThatCantBeMadeNowFailsTheSync(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	_, tk, p := f.startedAgent("Add export", nil)
	f.racing.refuseClaims(fmt.Errorf("%w: refused", tickets.ErrUnreachable))
	f.release(tk.ID)
	require.ErrorIs(t, f.mgr.Sync(f.ctx(), tk.ID), tickets.ErrUnreachable)
	assert.Equal(t, p.Agent, f.agentFor(tk.ID).ID)

	f.racing.refuseClaims(tickets.ErrClaimed)
	require.ErrorContains(t, f.mgr.Sync(f.ctx(), tk.ID), "moved while it was read", "claimed by nobody after all")
	assert.Equal(t, p.Agent, f.agentFor(tk.ID).ID)
}

// The user may put a ticket in discussion, and end it, from anywhere, with
// or without a word.
func TestADiscussionHeldElsewhereReachesTheAgent(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	s, tk, _ := f.startedAgent("Add export", nil)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	f.setStatus(tk.ID, tickets.StatusDiscussion)
	require.NoError(t, f.mgr.Sync(f.ctx(), tk.ID))
	assert.True(t, f.agentFor(tk.ID).Discussing)
	f.setStatus(tk.ID, tickets.StatusOpen)
	require.NoError(t, f.mgr.Sync(f.ctx(), tk.ID))
	assert.False(t, f.agentFor(tk.ID).Discussing)
	assert.Contains(t, f.user(s).Text, "Your ticket is no longer in discussion")
}

// The user resolved it from another host as the agent's turn ended, and this
// host hasn't heard: the agent waits for that, and isn't asked why it
// stopped.
func TestADiscussionResolvedBeforeItsAgentSettlesIsWaitedFor(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	s, tk, p := f.startedAgent("Add export", nil)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	f.await(agents.EventState, toState(state.StateRefining))
	f.racing.lose(tk.ID)
	require.NoError(t, f.state.Agents.SetDiscussing(f.ctx(), p.Agent, true))
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
	f.awaitExcept(agents.EventState, toState(state.StateDiscussion), ofType(p.Agent, agents.EventNudged))
	require.NoError(t, f.mgr.Sync(f.ctx(), tk.ID))
	assert.Contains(t, f.user(s).Text, "Your ticket is no longer in discussion")
}

// A host back on its own tickets has nobody else to hear from: what the
// server's days left on the agent doesn't keep it from being nudged.
func TestAHostOnItsOwnTicketsWaitsForNoOtherHostsResolution(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, _, p := f.startedAgent("Add export", nil)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	require.NoError(t, f.state.Agents.SetDiscussing(f.ctx(), p.Agent, true))
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
	f.awaitExcept(agents.EventNudged, ofType(p.Agent, agents.EventNudged), toState(state.StateDiscussion))
}

// A discussion that was refused leaves the agent hearing of none; one that
// may have opened leaves it listening.
func TestAnAgentListensForADiscussionThatMayHaveOpened(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err       error
		listening bool
	}{
		"refused":      {tickets.ErrUnreachable, false},
		"not answered": {tickets.ErrOutcomeUnknown, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, sharedYAML)
			s, tk, p := f.startedAgent("Add export", nil)
			f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
			f.await(agents.EventState, toState(state.StateRefining))
			f.racing.failUpdate(tk.ID, tc.err)
			require.ErrorIs(t, f.mgr.Discuss(f.ctx(), p, "Drop the column?", nil, ""), tc.err)
			assert.Equal(t, tc.listening, f.agentFor(tk.ID).Discussing)
		})
	}
}

// Only the ticket says whether a move cut short by a restart went ahead: an
// agent marked as moving waits for the server, and then makes way.
func TestAMoveCutShortIsFinishedOnceTheServerIsBack(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, moveCfg+sharedYAML, bothHarnesses)
	s, tk, p := f.startedAgent("t", nil)
	f.turn(s, func() { f.ask(p) })
	f.await(agents.EventState, toState(state.StateWaitingUser))
	require.NoError(t, f.state.Agents.SetMovedTo(f.ctx(), p.Agent, state.MoveTarget{Harness: "codex"}))
	codex := tickets.AgentSpec{Harness: "codex"}
	_, err := f.tickets.Update(f.ctx(), ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Agent: &codex})
	require.NoError(t, err)
	f.restartWith(func() { f.racing.failGet(tk.ID, fmt.Errorf("%w: refused", tickets.ErrUnreachable)) })
	assert.Equal(t, p.Agent, f.agentFor(tk.ID).ID, "it is neither ended nor resumed yet")
	f.racing.healGet(tk.ID)
	stop, from := f.tick(100*time.Millisecond), f.cursor
	f.await(agents.EventFinished, ofType(p.Agent, agents.EventFinished))
	stop() // before its successor's start is timed out by it
	f.cursor = from
	_, kick := f.awaitMoved(p.Agent, tk.ID, "codex")
	assert.Contains(t, kick.Text, "## Handover")
}

// A server keeps the feed for each host until it says what it has handled.
func TestTheServerIsToldWhatOfTheFeedIsHandled(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	handled := f.racing.hearHandled()
	f.startedAgent("Add export", nil)
	stop := f.tick(time.Minute)
	defer stop()
	select {
	case upTo := <-handled:
		assert.NotEmpty(t, upTo)
	case <-f.ctx().Done():
		require.FailNow(t, "the server was never told")
	}
}

// tick advances the clock each time something waits on it, until stopped.
func (f *fixture) tick(d time.Duration) (stop func()) {
	done, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		for {
			select {
			case <-done:
				return
			default:
				f.clock.Advance(d)
				time.Sleep(time.Millisecond) // lets what it woke run; nothing is asserted by it
			}
		}
	}()
	return func() { close(done); <-ended }
}
