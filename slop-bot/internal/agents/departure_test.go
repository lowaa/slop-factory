package agents_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Tests of one ticket leaving a host that stays in service.

// leave asks for ticket to leave, and requires that it was taken on.
func (f *fixture) leave(req *agents.HostMoveRequest) *api.MovedOffHost {
	f.t.Helper()
	got, err := f.mgr.MoveOffHost(f.ctx(), ident.UserPrincipal(), req)
	require.NoError(f.t, err)
	require.NotNil(f.t, got.Waits, "the host is in service, so the agent is paused first")
	return got
}

func (f *fixture) left(ticket ident.TicketID) *api.MovedOffHostPayload {
	f.t.Helper()
	ev := f.await(string(api.EventMovedOffHost), func(e *state.Event) bool { return e.Ticket == ticket })
	f.mgr.WaitStarts()
	var p api.MovedOffHostPayload
	require.NoError(f.t, json.Unmarshal(ev.Payload, &p))
	return &p
}

func (f *fixture) stays(ticket ident.TicketID) string {
	f.t.Helper()
	ev := f.await(string(api.EventStaysOnHost), func(e *state.Event) bool { return e.Ticket == ticket })
	f.mgr.WaitStarts()
	var p api.StaysOnHostPayload
	require.NoError(f.t, json.Unmarshal(ev.Payload, &p))
	return p.Why
}

func (f *fixture) requireInService() {
	f.t.Helper()
	h, err := f.mgr.Host(f.ctx())
	require.NoError(f.t, err)
	assert.Equal(f.t, state.HostInService, h.State)
}

func TestOneTicketLeavesAHostInServiceAndTheOthersCarryOn(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	other, o := f.working("stays")
	s, a := f.working("leaves")
	got := f.leave(&agents.HostMoveRequest{Ticket: a.Ticket})
	assert.Equal(t, string(agents.DoingTurn), got.Waits.Doing)
	f.quiet()
	assert.Empty(t, f.wts.published.all(), "its turn is left to end")
	assert.Equal(t, machine, f.ticket(a.Ticket).ClaimedBy)

	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
	assert.Len(t, f.left(a.Ticket).Pushed, 1)
	now := f.ticket(a.Ticket)
	assert.Empty(t, now.ClaimedBy)
	assert.Contains(t, now.Comments[len(now.Comments)-1].Body, "## Handover from host den")
	f.noLiveAgent(a.Ticket)
	assert.Equal(t, []ident.TicketID{a.Ticket}, f.wts.cleanups.all())

	f.requireInService()
	assert.False(t, f.mgr.IsParked(o.ID))
	assert.Equal(t, machine, f.ticket(o.Ticket).ClaimedBy)
	f.do(other, fake.Command{Cmd: fake.CmdText, Text: "still here"})
	// New work starts here as before.
	next := f.file("new", nil)
	assert.Equal(t, next.ID, f.await(agents.EventSpawned, nil).Ticket)
}

// The host has room and all the ticket needs, and still leaves it be, a
// restart later too, until the user pins it here.
func TestAHostDoesNotTakeBackATicketItLetGo(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	_, p := f.waitingAgent("t", nil)
	f.leave(&agents.HostMoveRequest{Ticket: p.Ticket})
	f.left(p.Ticket)
	f.quiet()
	assert.True(t, f.mgr.LetGo(p.Ticket))
	f.restartWith(nil)
	f.quiet()
	require.NoError(t, f.mgr.Sync(f.ctx(), p.Ticket))
	f.quiet()
	assert.Empty(t, f.ticket(p.Ticket).ClaimedBy)

	f.setNeeds(p.Ticket, "host:den")
	assert.Equal(t, p.Ticket, f.await(agents.EventSpawned, nil).Ticket)
	assert.False(t, f.mgr.LetGo(p.Ticket))
}

// Once another host has had it, it is any host's again when that lets it go.
func TestATicketAnotherHostHadMayComeBack(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	_, p := f.waitingAgent("t", nil)
	f.leave(&agents.HostMoveRequest{Ticket: p.Ticket})
	f.left(p.Ticket)
	f.claimFromAttic(p.Ticket)
	require.NoError(t, f.mgr.Sync(f.ctx(), p.Ticket))
	f.quiet()
	assert.False(t, f.mgr.LetGo(p.Ticket))
	_, err := f.tickets.Release(f.ctx(), ident.UserPrincipal(), p.Ticket, attic)
	require.NoError(t, err)
	f.mgr.Kick()
	assert.Equal(t, p.Ticket, f.await(agents.EventSpawned, nil).Ticket)
}

func TestATicketThatCannotLeaveCarriesOnHere(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	s, p := f.waitingAgent("t", nil)
	f.wts.publish = func(bool) (*worktree.Published, error) {
		return &worktree.Published{Kept: []worktree.Reason{{Kind: worktree.Uncommitted, Detail: "2 files with uncommitted changes"}}}, nil
	}
	f.tell(p.Agent, "CSV")
	f.user(s)
	f.leave(&agents.HostMoveRequest{Ticket: p.Ticket})
	// Held while it is leaving: it would make the turn run on.
	f.tell(p.Agent, "and keep the header")
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart}, fake.Command{Cmd: fake.CmdTurnEnd})
	assert.Contains(t, f.stays(p.Ticket), "2 files with uncommitted changes (--wip commits and pushes it)")
	assert.Equal(t, machine, f.ticket(p.Ticket).ClaimedBy)
	assert.Empty(t, f.wts.cleanups.all())
	resumed := f.session()
	assert.Equal(t, s.ID, resumed.ID, "the same conversation")
	assert.Contains(t, f.user(resumed).Text, "and keep the header")
	assert.False(t, f.mgr.Leaving(p.Ticket))
	ds, err := f.state.Settings.Departures(f.ctx())
	require.NoError(t, err)
	assert.Empty(t, ds)
}

func TestALeavingAgentsTurnIsCutShortAtItsTimeout(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	s, a := f.working("t")
	f.leave(&agents.HostMoveRequest{Ticket: a.Ticket, Timeout: 10 * time.Minute})
	f.quiet()
	f.clock.Advance(10 * time.Minute)
	f.mgr.Kick()
	_, err := s.Expect(f.ctx(), fake.RepInterrupt)
	require.NoError(t, err)
	f.left(a.Ticket)
	assert.Empty(t, f.ticket(a.Ticket).ClaimedBy)

	_, err = f.mgr.MoveOffHost(f.ctx(), ident.UserPrincipal(), &agents.HostMoveRequest{Ticket: a.Ticket, Timeout: -1})
	require.ErrorIs(t, err, agents.ErrDrainTimeout)
}

// A restart while its turn runs doesn't lose the move, nor have the agent
// carry on.
func TestARestartKeepsATicketLeaving(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	_, p := f.waitingAgent("t", nil)
	f.restartWith(func() {
		require.NoError(t, f.state.Settings.SetDeparture(f.ctx(), p.Ticket, &state.Departure{Agent: p.Agent, Since: f.clock.Now()}))
	})
	f.left(p.Ticket)
	assert.Empty(t, f.ticket(p.Ticket).ClaimedBy)
	assert.True(t, f.mgr.LetGo(p.Ticket))
}

// The daemon died as it released the claim: the ticket is free, its agent
// here still recorded as live. The next start finishes the move, where it
// would have taken the ticket back.
func TestARestartFinishesAMoveCutShortByTheRelease(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		after func(f *fixture, id ident.TicketID)
		owner ident.MachineID
	}{
		{"nobody has it", func(*fixture, ident.TicketID) {}, ""},
		{"another host has it", func(f *fixture, id ident.TicketID) { f.claimFromAttic(id) }, attic},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, sharedYAML)
			s, tk, p := f.openAndStarted("t")
			f.turn(s, func() { f.ask(p) })
			f.await(agents.EventState, toState(state.StateWaitingUser))
			f.restartWith(func() {
				require.NoError(t, f.state.Settings.SetDeparture(f.ctx(), tk.ID, &state.Departure{Agent: p.Agent, Since: f.clock.Now(), LeftAt: f.clock.Now()}))
				_, err := f.tickets.Release(f.ctx(), ident.UserPrincipal(), tk.ID, machine)
				require.NoError(t, err)
				tc.after(f, tk.ID)
			})
			f.await(agents.EventFinished, of(p.Agent))
			f.quiet()
			now := f.ticket(tk.ID)
			assert.Equal(t, tc.owner, now.ClaimedBy)
			if tc.owner == "" {
				assert.Equal(t, tickets.StatusOpen, now.Status, "another host can start it")
			}
			f.noLiveAgent(tk.ID)
		})
	}
}

// Until that move is finished, a sync leaves the free ticket free. The agent
// is attached so that the move has to wait.
func TestASyncDoesNotTakeBackATicketBeingLetGo(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	s, a := f.working("t")
	f.attached(s, a, &agents.AttachRequest{Holder: holder})
	f.restartWith(func() {
		require.NoError(t, f.state.Settings.SetDeparture(f.ctx(), a.Ticket, &state.Departure{Agent: a.ID, Since: f.clock.Now(), LeftAt: f.clock.Now()}))
		_, err := f.tickets.Release(f.ctx(), ident.UserPrincipal(), a.Ticket, machine)
		require.NoError(t, err)
	})
	require.NoError(t, f.mgr.Sync(f.ctx(), a.Ticket))
	assert.True(t, f.mgr.Leaving(a.Ticket))
	assert.Empty(t, f.ticket(a.Ticket).ClaimedBy)
}

// The claim is let go but the ticket can't be reopened, so no host would
// start it: this one takes it back.
func TestALeavingTicketNotReopenedIsTakenBack(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	s, tk, p := f.openAndStarted("t")
	f.turn(s, func() { f.ask(p) })
	f.await(agents.EventState, toState(state.StateWaitingUser))
	_, heal := f.racing.updatesAway(tk.ID)
	f.leave(&agents.HostMoveRequest{Ticket: tk.ID})
	assert.Contains(t, f.stays(tk.ID), "reopening ticket")
	heal()
	require.NoError(t, f.mgr.Sync(f.ctx(), tk.ID))
	assert.Equal(t, machine, f.ticket(tk.ID).ClaimedBy)
	assert.Equal(t, p.Agent, f.agentFor(tk.ID).ID)
}

func TestALeavingTicketsAgentIsLeftToIt(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, moveCfg+sharedYAML, bothHarnesses)
	_, a := f.working("t")
	f.leave(&agents.HostMoveRequest{Ticket: a.Ticket})
	_, err := f.moveTo(a.Ticket, "codex")
	require.ErrorIs(t, err, agents.ErrLeavingHost)
	// Asked again, it is the one move still, on the new terms.
	f.leave(&agents.HostMoveRequest{Ticket: a.Ticket, WIP: true})
	ds, err := f.state.Settings.Departures(f.ctx())
	require.NoError(t, err)
	assert.True(t, ds[a.Ticket].WIP)

	// Its ticket ends first: there is nothing to move.
	f.setStatus(a.Ticket, tickets.StatusCancelled)
	f.stays(a.Ticket)
	assert.False(t, f.mgr.Leaving(a.Ticket))
	assert.False(t, f.mgr.LetGo(a.Ticket))
}

func TestALeavingIsRefusedBeforeItsAgentIsPaused(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	_, a := f.working("t")
	f.setNeeds(a.Ticket, "host:den")
	_, err := f.moveOff(a.Ticket, false)
	require.ErrorIs(t, err, agents.ErrStaysHere)
	assert.False(t, f.mgr.Leaving(a.Ticket))
}

// The user reads that work would be lost and asks again with --wip, just as
// the first request is being seen to.
func TestAskingAgainCountsForAMoveAlreadyTakenUp(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	_, a := f.working("t")
	f.leave(&agents.HostMoveRequest{Ticket: a.Ticket, WIP: true})
	var asked []bool
	f.wts.publish = func(wip bool) (*worktree.Published, error) {
		asked = append(asked, wip)
		return &worktree.Published{Kept: []worktree.Reason{{Kind: worktree.Uncommitted, Detail: "a file"}}}, nil
	}
	err := f.mgr.LeaveHostAs(f.ctx(), a.ID, state.Departure{Agent: a.ID})
	require.ErrorIs(t, err, agents.ErrStaysHere)
	assert.Equal(t, []bool{true}, asked)
}

func (f *fixture) keepWork() {
	f.wts.publish = func(bool) (*worktree.Published, error) {
		return &worktree.Published{Kept: []worktree.Reason{{Kind: worktree.Uncommitted, Detail: "a file"}}}, nil
	}
}

// No message waits for it: the turn it was cut from is what it goes back to.
func TestATicketThatStaysGoesBackToTheTurnItWasCutFrom(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	s, a := f.working("t")
	f.keepWork()
	f.leave(&agents.HostMoveRequest{Ticket: a.Ticket, Timeout: 10 * time.Minute})
	f.quiet()
	f.clock.Advance(10 * time.Minute)
	f.mgr.Kick()
	_, err := s.Expect(f.ctx(), fake.RepInterrupt)
	require.NoError(t, err)
	f.stays(a.Ticket)
	resumed := f.session()
	assert.Equal(t, s.ID, resumed.ID, "the same conversation")
	assert.Contains(t, f.user(resumed).Text, "cut short")
}

// It ended its turn without saying why, which a pause doesn't hide.
func TestATicketThatStaysHasItsAgentNudgedOn(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	s, a := f.working("t")
	f.keepWork()
	f.leave(&agents.HostMoveRequest{Ticket: a.Ticket})
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
	f.stays(a.Ticket)
	resumed := f.session()
	assert.Equal(t, s.ID, resumed.ID, "the same conversation")
	assert.Contains(t, f.user(resumed).Text, "without saying why")
}

func TestAPinCallsOffALeavingWithoutTouchingTheTurn(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	s, a := f.working("t")
	f.leave(&agents.HostMoveRequest{Ticket: a.Ticket, Timeout: 10 * time.Minute})
	f.setNeeds(a.Ticket, "host:den")
	assert.Contains(t, f.stays(a.Ticket), "pinned to this host")
	assert.False(t, f.mgr.Leaving(a.Ticket))
	f.clock.Advance(10 * time.Minute)
	f.quiet()
	assert.Zero(t, f.mgr.ParksAsked())
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
	assert.Contains(t, f.user(s).Text, "without saying why", "in the same process")
}
