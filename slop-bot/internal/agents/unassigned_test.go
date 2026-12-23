package agents_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Tests of a ticket taken off slop-bot's user: its agent stops where it is,
// whatever it was doing, nothing wakes it, and assigning it back carries on.

// assign gives ticket id to who ("" for no one), as the user.
func (f *fixture) assign(id ident.TicketID, who tickets.UserID) {
	f.t.Helper()
	_, err := f.tickets.Assign(context.Background(), ident.UserPrincipal(), id, who)
	require.NoError(f.t, err)
}

// stopped waits for agent's stop for its ticket's assignment, and for it to
// be parked.
func (f *fixture) stopped(agent ident.AgentID) {
	f.t.Helper()
	f.await(agents.EventUnassigned, of(agent))
	f.mgr.WaitStarts()
	for !f.mgr.IsParked(agent) {
		f.await(agents.EventParked, of(agent))
	}
}

// A turn under way is cut short at once, not left to finish: what the
// agent did next could be someone else's work. Nothing it is told is
// delivered, its worktree stays, and assigned back it picks the turn up in
// its own conversation, told why it stopped.
func TestUnassigningATicketCutsItsAgentsTurnShortAndAssigningItBackCarriesOn(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	s, a := f.working("mid-turn")
	f.assign(a.Ticket, "")
	_, err := s.Expect(f.ctx(), fake.RepInterrupt)
	require.NoError(t, err, "its turn is cut short")
	f.stopped(a.ID)

	f.tell(a.ID, "use CSV")
	f.quiet()
	assert.True(t, f.mgr.IsParked(a.ID), "a message doesn't wake it")
	assert.Positive(t, f.pending(a.ID), "it waits")
	assert.Empty(t, f.wts.cleanups, "its worktree is kept")
	rec := f.agentFor(a.Ticket)
	assert.Nil(t, rec.EndedAt, "stopped, not ended")
	assert.Zero(t, f.active(state.PoolNormal), "a stopped agent holds no slot")
	assert.Equal(t, a.Ticket, f.ticket(a.Ticket).ID)
	assert.False(t, f.ticket(a.Ticket).Status.Terminal())

	f.assign(a.Ticket, "ada")
	f.await(agents.EventReassigned, of(a.ID))
	resumed := f.session()
	assert.Equal(t, s.ID, resumed.ID, "the same conversation")
	got := f.user(resumed).Text
	assert.Contains(t, got, "cut short")
	for !containsAll(got, "use CSV", "assigned to them again") {
		f.do(resumed, fake.Command{Cmd: fake.CmdTurnStart}, fake.Command{Cmd: fake.CmdTurnEnd})
		got += f.user(resumed).Text
	}
	assert.Equal(t, 1, f.count(ofType(a.ID, agents.EventUnassigned)))
}

// A ticket given to someone else stops its agent as an unassigned one does:
// one waiting on the user stops at once, and keeps what it waits on.
func TestGivingATicketToSomeoneElseStopsItsWaitingAgent(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	s, a := f.waitingAgent("t", nil)
	f.assign(a.Ticket, "grace")
	f.stopped(a.Agent)
	rec := f.agentFor(a.Ticket)
	assert.Equal(t, state.StateWaitingUser, rec.State)
	assert.Equal(t, 1, f.openAsks(a.Agent))

	// The user's own attach is refused too: assign it back first.
	_, err := f.mgr.Attach(f.ctx(), &agents.AttachRequest{Target: string(a.Agent), Holder: holder})
	require.ErrorIs(t, err, agents.ErrNotAssigned)

	// Its ticket's comments, and its answer, wait with it.
	f.mgr.NoticeComment(f.ctx(), ident.UserPrincipal(), a.Ticket, "a comment")
	f.tell(a.Agent, "CSV")
	f.quiet()
	assert.True(t, f.mgr.IsParked(a.Agent))

	f.assign(a.Ticket, "ada")
	resumed := f.session()
	assert.Equal(t, s.ID, resumed.ID)
	got := f.user(resumed).Text
	assert.Contains(t, got, "CSV")
	assert.Contains(t, got, "assigned to them again")
}

// The case that asked for this: an agent parked on its ticket's blocker,
// the ticket unassigned meanwhile. The blocker finishing doesn't wake it,
// nor does a restart; assigning the ticket back does.
func TestAnUnassignedAgentWaitingOnABlockerIsntWokenByItNorByARestart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	blocker := f.unassigned("blocker")
	s, tk, agent := f.startedAgent("t", func(nt *tickets.NewTicket) { nt.BlockedOn = []ident.TicketID{blocker.ID} })
	f.turn(s, nil)
	f.await(agents.EventState, withReason(state.StateIdle, "waiting on its ticket's blockers"))
	f.assign(tk.ID, "")
	f.stopped(agent.Agent)

	f.restartWith(nil)
	f.quiet()
	assert.True(t, f.mgr.IsParked(agent.Agent), "a restart leaves it stopped")
	f.toDone(blocker.ID)
	require.NoError(t, f.mgr.Sync(f.ctx(), tk.ID))
	f.quiet()
	assert.True(t, f.mgr.IsParked(agent.Agent), "its blocker done doesn't wake it")
	assert.Nil(t, f.agentFor(tk.ID).EndedAt)

	f.assign(tk.ID, "ada")
	resumed := f.session()
	assert.Equal(t, s.ID, resumed.ID)
	got := f.user(resumed).Text
	for !containsAll(got, "blockers are done", "assigned to them again") {
		f.do(resumed, fake.Command{Cmd: fake.CmdTurnStart}, fake.Command{Cmd: fake.CmdTurnEnd})
		got += f.user(resumed).Text
	}
}

// A ticket unassigned while the daemon was down comes back with its agent
// stopped: the restart resumes nothing of it.
func TestATicketUnassignedWhileTheDaemonIsDownComesBackStopped(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	s, a := f.waitingAgent("t", nil)
	f.restartWith(func() { f.assign(a.Ticket, "") })
	f.quiet()
	assert.True(t, f.mgr.IsParked(a.Agent))
	f.tell(a.Agent, "CSV")
	f.quiet()

	f.assign(a.Ticket, "ada")
	resumed := f.session()
	assert.Equal(t, s.ID, resumed.ID)
	assert.Contains(t, f.user(resumed).Text, "CSV")
}

// No go-ahead is taken for a ticket that isn't the user's, and one given
// before is gone once it is taken off them.
func TestAMergeGoAheadNeedsTheTicketToBeTheUsers(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	_, a := f.waitingAgent("t", nil)
	require.NoError(t, f.mgr.AuthoriseMerge(f.ctx(), ident.UserPrincipal(), string(a.Agent)))
	f.assign(a.Ticket, "grace")
	f.stopped(a.Agent)
	granted, err := f.state.MergeGrants.Granted(f.ctx(), a.Ticket)
	require.NoError(t, err)
	assert.False(t, granted, "the go-ahead was for the user's work")
	err = f.mgr.AuthoriseMerge(f.ctx(), ident.UserPrincipal(), string(a.Agent))
	require.ErrorIs(t, err, agents.ErrNotAssigned)
	assert.ErrorContains(t, err, "assigned to grace")
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}

// A ticket cancelled while its agent is stopped ends the agent as usual, and
// leaves nothing of the stop behind: reopened and assigned, it gets a new
// agent that starts at once, told nothing of an assignment it never lost.
func TestAStoppedAgentsTicketCancelledAndReopenedStartsAfresh(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	_, a := f.waitingAgent("t", nil)
	f.assign(a.Ticket, "")
	f.stopped(a.Agent)
	f.setStatus(a.Ticket, tickets.StatusCancelled)
	f.await(agents.EventFinished, of(a.Agent))

	f.setStatus(a.Ticket, tickets.StatusPreparing)
	f.assign(a.Ticket, "ada")
	f.await(agents.EventSpawned, func(e *state.Event) bool { return e.Ticket == a.Ticket && e.Agent != a.Agent })
	next := f.session()
	kickoff := f.user(next).Text
	assert.NotContains(t, kickoff, "assigned to them again")
	require.NoError(t, f.mgr.Sync(f.ctx(), a.Ticket))
	f.mgr.WaitStarts()
	assert.Zero(t, f.count(ofType("", agents.EventReassigned)))
	assert.Zero(t, f.pending(f.agentFor(a.Ticket).ID), "nothing told it of a stop")
}
