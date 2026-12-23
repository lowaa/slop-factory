package agents_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// cutOff ends a turn of a's for want of the network, and is its record once
// it waits. start starts the turn first.
func (f *fixture) cutOff(s *fake.Session, a ident.Principal, start bool) *state.Agent {
	f.t.Helper()
	if start {
		f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	}
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd, Outcome: "failed", Cause: "network"})
	f.awaitExcept(agents.EventState, func(e *state.Event) bool { return e.Agent == a.Agent && toState(state.StateIdle)(e) },
		func(e *state.Event) bool { return e.Agent == a.Agent && toState(state.StateStalled)(e) })
	rec := f.agentFor(a.Ticket)
	require.NotNil(f.t, rec.NetworkRetryAt)
	assert.Zero(f.t, rec.Nudges)
	return rec
}

// pass has the scheduler itself look again, and waits for it: the test's own
// pass would race it for the wake timer.
func (f *fixture) pass() {
	f.t.Helper()
	require.NoError(f.t, f.mgr.SchedulerPass(f.ctx()))
}

// advanceTo moves the clock to at, once the scheduler has set its timers.
func (f *fixture) advanceTo(at time.Time) {
	f.t.Helper()
	f.pass()
	f.clock.Advance(at.Sub(f.clock.Now()))
}

// outageNotices are what the user has been told of lost networks.
func (f *fixture) outageNotices() (out []string) {
	f.t.Helper()
	msgs, err := f.state.Messages.Pending(context.Background(), state.UserParty)
	require.NoError(f.t, err)
	for _, m := range msgs {
		if strings.Contains(m.Body, "can't reach its API") {
			out = append(out, m.Body)
		}
	}
	return out
}

func TestACutOffTurnIsTriedAgainForAsLongAsItTakes(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	s, _, a := f.startedAgent("cut off", nil)
	rec := f.cutOff(s, a, true)
	assert.Zero(t, f.mgr.PoolUsage()[0].Active, "it holds no slot")
	assert.Empty(t, f.mgr.Limits(), "no plan limit")
	since := *rec.NetworkSince
	for range 8 {
		wait := rec.NetworkRetryAt.Sub(f.clock.Now())
		assert.LessOrEqual(t, wait, agents.NetworkRetryMax)
		f.advanceTo(*rec.NetworkRetryAt)
		assert.Contains(t, f.user(s).Text, "cut off")
		rec = f.cutOff(s, a, true)
		assert.True(t, since.Equal(*rec.NetworkSince))
	}
	assert.Equal(t, 9, rec.NetworkTries)
	assert.GreaterOrEqual(t, rec.NetworkRetryAt.Sub(f.clock.Now()), agents.NetworkRetryMax/2, "it has grown to its limit")

	f.advanceTo(*rec.NetworkRetryAt)
	f.user(s)
	f.turn(s, func() { f.ask(a) })
	f.await(agents.EventState, toState(state.StateWaitingUser))
	rec = f.agentFor(a.Ticket)
	assert.Nil(t, rec.NetworkSince)
	assert.Zero(t, rec.NetworkTries)
}

// Nothing else may happen on the host until the retry is due.
func TestTheSchedulerWakesForANetworkRetry(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	s, _, a := f.startedAgent("wake", nil)
	due := *f.cutOff(s, a, true).NetworkRetryAt
	f.pass()
	require.NoError(t, f.mgr.Stop(f.ctx()))
	assert.True(t, due.Equal(f.mgr.WakeTime()), "due %s, wakes %s", due, f.mgr.WakeTime())
}

func TestANetworkWaitLetsOthersHaveItsSlot(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	s, _, a := f.startedAgent("cut off", nil)
	rec := f.cutOff(s, a, true)
	other, _, b := f.startedAgent("other", nil)
	f.do(other, fake.Command{Cmd: fake.CmdTurnStart})
	f.advanceTo(*rec.NetworkRetryAt)
	f.pass()
	require.NotNil(t, f.agentFor(a.Ticket).NetworkRetryAt, "it waits for a slot now")
	f.ask(b)
	f.do(other, fake.Command{Cmd: fake.CmdTurnEnd})
	assert.Contains(t, f.user(s).Text, "cut off")
	f.turn(s, func() { f.ask(a) })
}

// An agent whose retry only waits for a slot says nothing of the network.
func TestAQueuedNetworkRetryIsNoOutage(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "concurrency: {max_active: 1, max_live: 4}\nagents: {stall_after: 0s}\n")
	s, _, a := f.startedAgent("cut off", nil)
	rec := f.cutOff(s, a, true)
	other, _, b := f.startedAgent("other", nil)
	f.do(other, fake.Command{Cmd: fake.CmdTurnStart})
	f.advanceTo(*rec.NetworkRetryAt)
	f.advanceTo(rec.NetworkSince.Add(2 * agents.OutageNoticeAfter))
	f.pass()
	require.NotNil(t, f.agentFor(a.Ticket).NetworkRetryAt)
	assert.Empty(t, f.outageNotices())
	f.ask(b)
	f.do(other, fake.Command{Cmd: fake.CmdTurnEnd})
	f.user(s)
	f.turn(s, func() { f.ask(a) })
}

func TestAnOutageNoticeThatCantBeQueuedIsTriedAgain(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "agents: {stall_after: 0s}\n")
	s, _, a := f.startedAgent("codex-like", nil)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	f.do(s, fake.Command{Cmd: fake.CmdReconnecting})
	f.await(string(api.EventReconnecting), nil)
	require.True(t, f.mgr.Handled(f.ctx(), a.Agent))
	f.failOn("BEFORE INSERT ON messages")
	f.advanceTo(f.clock.Now().Add(agents.OutageNoticeAfter))
	f.pass()
	require.Empty(t, f.outageNotices())
	f.dropFailure()
	f.pass()
	assert.Len(t, f.outageNotices(), 1)
	f.turn(s, func() { f.ask(a) })
}

func TestANetworkWaitSurvivesARestart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	s, _, a := f.startedAgent("wait", nil)
	due := *f.cutOff(s, a, true).NetworkRetryAt
	f.tell(a.Agent, "queued")
	f.restartWith(nil)
	s = f.session()
	f.mgr.WaitStarts()
	rec := f.agentFor(a.Ticket)
	require.NotNil(t, rec.NetworkRetryAt)
	assert.True(t, due.Equal(*rec.NetworkRetryAt))
	assert.Equal(t, 1, f.pending(a.Agent))
	f.advanceTo(due)
	got := f.user(s).Text
	assert.Contains(t, got, "cut off")
	assert.Contains(t, got, "queued")
	f.turn(s, func() { f.ask(a) })
}

// An hour into an outage the user is told once, whoever and however many it
// stopped, and not again by a restart. The next outage is told of anew.
func TestALongOutageIsToldOnceForTheHost(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, twoSlots+"harnesses: {claude-code: {}, codex: {}}\n", []string{"claude-code", "codex"})
	s1, _, a1 := f.startedAgent("one", nil)
	s2, _, a2 := f.startedAgent("two", nil)
	sessions, who := []*fake.Session{s1, s2}, []ident.Principal{a1, a2}
	due := []time.Time{*f.cutOff(s1, a1, true).NetworkRetryAt, *f.cutOff(s2, a2, true).NetworkRetryAt}
	start := f.clock.Now()
	// next runs the retry due first, which fails too.
	next := func() {
		i := 0
		if due[1].Before(due[0]) {
			i = 1
		}
		f.advanceTo(due[i])
		f.user(sessions[i])
		due[i] = *f.cutOff(sessions[i], who[i], true).NetworkRetryAt
		f.pass()
	}
	for f.clock.Now().Sub(start) < agents.OutageNoticeAfter {
		require.Empty(t, f.outageNotices(), "after %s", f.clock.Now().Sub(start))
		next()
	}
	require.Len(t, f.outageNotices(), 1)
	for _, tk := range []ident.TicketID{a1.Ticket, a2.Ticket} {
		assert.Contains(t, f.outageNotices()[0], string(tk))
	}
	for range 4 {
		next()
	}
	require.Len(t, f.outageNotices(), 1)

	told, err := f.state.Settings.OutageTold(context.Background())
	require.NoError(t, err)
	assert.True(t, told)
	f.restartWith(nil)
	bySession := map[ident.AgentID]*fake.Session{}
	for range who {
		s := f.session()
		for _, a := range who {
			if f.agentFor(a.Ticket).ConversationID == s.ID {
				bySession[a.Agent] = s
			}
		}
	}
	f.mgr.WaitStarts()
	f.pass()
	require.Len(t, f.outageNotices(), 1)

	// Back: each agent's turn works, and the outage is over.
	last := due[0]
	if due[1].After(last) {
		last = due[1]
	}
	f.advanceTo(last)
	for _, a := range who {
		s := bySession[a.Agent]
		require.NotNil(t, s)
		f.user(s)
		f.turn(s, func() { f.ask(a) })
	}
	f.await(agents.EventState, toState(state.StateWaitingUser))
	f.await(agents.EventState, toState(state.StateWaitingUser))
	f.pass()
	told, err = f.state.Settings.OutageTold(context.Background())
	require.NoError(t, err)
	assert.False(t, told)
}

// A harness that waits for the network itself, its turn still open, isn't
// taken for one gone quiet.
func TestAReconnectingHarnessIsNotStalled(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "agents: {stall_after: 10m}\n")
	s, _, a := f.startedAgent("codex-like", nil)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	reconnecting := func(e *state.Event) bool { return e.Agent == a.Agent }
	for range 4 {
		f.do(s, fake.Command{Cmd: fake.CmdReconnecting})
		f.awaitExcept(string(api.EventReconnecting), reconnecting,
			func(e *state.Event) bool { return e.Agent == a.Agent && toState(state.StateStalled)(e) })
		require.True(t, f.mgr.Handled(f.ctx(), a.Agent))
		f.clock.Advance(6 * time.Minute)
	}
	rec := f.agentFor(a.Ticket)
	assert.Contains(t, []state.AgentState{state.StateRefining, state.StateWorking}, rec.State)
	require.NotNil(t, rec.NetworkSince)
	assert.Nil(t, rec.NetworkRetryAt)

	f.do(s, fake.Command{Cmd: fake.CmdToolStart, Tool: "shell"})
	f.await(string(api.EventToolStarted), nil)
	require.True(t, f.mgr.Handled(f.ctx(), a.Agent))
	assert.Nil(t, f.agentFor(a.Ticket).NetworkSince, "it is through")
	f.turn(s, func() { f.ask(a) })
}
