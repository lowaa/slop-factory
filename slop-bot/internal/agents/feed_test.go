package agents_test

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Tests of how the scheduler keeps agents in step with their tickets when
// the ticket feed or the backend fails it: the feed is at-least-once, and
// an event lost would leave an agent behind its ticket until the next.

func (f *fixture) feedCursor() string {
	f.t.Helper()
	c, _, err := f.state.Cursors.Get(context.Background(), cursorKey)
	require.NoError(f.t, err)
	return c
}

// A sync that fails (a busy database, a remote backend away) holds the
// feed cursor back, so a restart replays the event, and is tried again on
// the clock: a cancel lost to it would leave the agent running.
func TestAFailedSyncHoldsTheCursorAndIsTriedAgain(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	_, a := f.working("t")
	f.racing.failGet(a.Ticket, errBackendAway)
	f.setStatus(a.Ticket, tickets.StatusCancelled)
	// Recorded once the failed pass has decided the cursor and the retry.
	f.awaitExcept(agents.EventSyncFailed, func(e *state.Event) bool { return e.Ticket == a.Ticket }, gone(a.ID))
	held := f.feedCursor()

	f.racing.healGet(a.Ticket)
	f.clock.Advance(agents.SyncRetryMax)
	f.await(agents.EventFinished, of(a.ID))
	// The scheduler has finished its pass once Stop returns.
	require.NoError(t, f.mgr.Stop(f.ctx()))
	assert.NotEqual(t, held, f.feedCursor(), "saved past the cancel only once its sync got through")
}

// restartWithFeed is restartWith for the daemon as a whole: the ticketing
// system is opened anew as well, and its feed starts from the saved cursor.
func (f *fixture) restartWithFeed() {
	f.t.Helper()
	f.restartWith(func() {
		ctx := context.Background()
		require.NoError(f.t, f.tickets.Stop(ctx))
		ts, err := local.Open(ctx, &local.Options{
			Path: filepath.Join(filepath.Dir(f.wts.dir), "tickets.db"), Logger: slog.New(slog.DiscardHandler), Clock: f.clock,
		})
		require.NoError(f.t, err)
		f.t.Cleanup(func() { _ = ts.Close() })
		require.NoError(f.t, ts.Start(ctx, tickets.Cursor(f.feedCursor())))
		f.tickets, f.racing = ts, &racingTickets{TicketingSystem: ts, done: f.t.Context().Done()}
	})
}

// A restart while a failed sync waits for its retry is given that ticket's
// event again, though a later event of another ticket had got through: the
// cursor saved is from before both. Seen in the event log, as a starting
// manager looks at every live agent's ticket whatever the feed brings.
func TestARestartReplaysTheEventOfAFailedSync(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	_, a := f.waitingAgent("t", nil)
	_, b := f.waitingAgent("other", nil)
	f.mgr.WaitStarts() // the spawns' own reads of the tickets are done
	ofTicket := func(id ident.TicketID) func(*state.Event) bool {
		return func(e *state.Event) bool { return e.Ticket == id }
	}
	comment := func(id ident.TicketID) {
		_, err := f.tickets.Comment(context.Background(), ident.UserPrincipal(), id, "an event")
		require.NoError(t, err)
	}
	f.racing.failGet(a.Ticket, errBackendAway)
	comment(a.Ticket)
	f.await(agents.EventSyncFailed, ofTicket(a.Ticket))
	comment(b.Ticket)
	f.await(string(api.EventTicketCommented), ofTicket(b.Ticket))
	f.pass() // b's sync is over, not cut short by the stop, which would hold the cursor by itself

	f.restartWithFeed()
	comment(b.Ticket) // the feed is in order: a's lost event would leave b's first
	f.awaitExcept(string(api.EventTicketCommented), ofTicket(a.Ticket), func(e *state.Event) bool {
		return string(e.Type) == string(api.EventTicketCommented) && e.Ticket == b.Ticket
	})
}

// Keeping an agent in step reads its ticket once, however many steps that
// takes: over a remote system each read is a round trip.
func TestASyncReadsItsTicketOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	_, a := f.waitingAgent("t", nil)
	_, b := f.waitingAgent("other", nil)
	f.mgr.WaitStarts() // the spawns' own reads of the tickets are done
	f.racing.countGets()
	_, err := f.tickets.Comment(context.Background(), ident.UserPrincipal(), a.Ticket, "an event for a")
	require.NoError(t, err)
	// The feed is per ticket, but local mode's is in order: b's cancel is
	// synced after a's event.
	f.setStatus(b.Ticket, tickets.StatusCancelled)
	f.await(agents.EventFinished, of(b.Agent))
	assert.Equal(t, 1, f.racing.getsOf(a.Ticket))
}

// A machine claims a ticket before starting its agent, leaves one another
// machine holds, and lets go of its claim once the ticket ends.
func TestTicketsAreClaimedByTheMachineThatWorksThem(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	ctx := context.Background()
	user := ident.UserPrincipal()
	elsewhere := f.file("claimed elsewhere", func(nt *tickets.NewTicket) { nt.Assignee = "" })
	_, err := f.tickets.Claim(ctx, user, elsewhere.ID, &tickets.Machine{ID: "another-machine"})
	require.NoError(t, err)
	_, err = f.tickets.Assign(ctx, user, elsewhere.ID, "ada")
	require.NoError(t, err)

	_, a := f.working("here")
	got, err := f.tickets.Get(ctx, a.Ticket)
	require.NoError(t, err)
	assert.Equal(t, machine, got.ClaimedBy, "claimed before its agent was made")
	// The scheduler evaluated both tickets in the pass that started a's.
	_, err = f.state.Agents.LiveForTicket(ctx, elsewhere.ID)
	require.ErrorIs(t, err, state.ErrNotFound, "another machine's ticket isn't started here")

	f.setStatus(a.Ticket, tickets.StatusCancelled)
	f.await(agents.EventFinished, of(a.ID))
	got, err = f.tickets.Get(ctx, a.Ticket)
	require.NoError(t, err)
	assert.Empty(t, got.ClaimedBy, "released once the ticket ended")
	got, err = f.tickets.Get(ctx, elsewhere.ID)
	require.NoError(t, err)
	assert.Equal(t, ident.MachineID("another-machine"), got.ClaimedBy, "another machine's claim is left alone")
}

// Another machine can claim a ticket after this one read it as free: the
// system refuses this one's claim, and nothing is made for the ticket here.
func TestAClaimLostToAnotherMachineStartsNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	refused := f.racing.refuseClaims(tickets.ErrClaimed)
	tk := f.file("raced", nil)
	assert.Equal(t, tk.ID, <-refused)
	f.mgr.WaitStarts()
	_, err := f.state.Agents.LiveForTicket(context.Background(), tk.ID)
	require.ErrorIs(t, err, state.ErrNotFound)
}

// A ticket the backend no longer has can't be synced, and never will be:
// it isn't retried, so it can't hold the feed cursor for good.
func TestAMissingTicketDoesntHoldTheCursor(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	// Waiting between turns, so the drain at the end has none to wait for.
	_, a := f.waitingAgent("t", nil)
	_, b := f.waitingAgent("other", nil)
	f.mgr.WaitStarts() // the spawns' own reads of the tickets are done
	f.racing.failGet(a.Ticket, tickets.ErrNotFound)
	_, err := f.tickets.Comment(context.Background(), ident.UserPrincipal(), a.Ticket, "an event for the missing ticket")
	require.NoError(t, err)
	held := f.feedCursor()
	// The feed is in order: b's cancel is synced after a's event.
	f.setStatus(b.Ticket, tickets.StatusCancelled)
	f.awaitExcept(agents.EventFinished, of(b.Agent), ofType("", agents.EventSyncFailed))
	require.NoError(t, f.mgr.Stop(f.ctx()))
	assert.NotEqual(t, held, f.feedCursor(), "saved past both events")
}

// A feed event lost to the backend can't leave an agent behind its ticket
// for ever: a periodic pass syncs every live agent with its ticket.
func TestAPeriodicPassCatchesALostTicketEvent(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	_, a := f.working("t")
	f.racing.lose(a.Ticket)
	f.setStatus(a.Ticket, tickets.StatusCancelled)
	f.clock.Advance(agents.ReconcileEvery)
	ended := f.await(agents.EventFinished, of(a.ID))
	assert.Equal(t, a.Ticket, ended.Ticket)
}

// A failed sync waits for its retry, with its backoff: other tickets'
// events, synced as they come, don't retry it early.
func TestOtherTicketsEventsDontRetryAFailedSyncEarly(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	_, a := f.waitingAgent("t", nil)
	_, b := f.waitingAgent("other", nil)
	f.mgr.WaitStarts() // the spawns' own reads of the tickets are done
	f.racing.failGet(a.Ticket, errBackendAway)
	_, err := f.tickets.Comment(context.Background(), ident.UserPrincipal(), a.Ticket, "a's event")
	require.NoError(t, err)
	f.await(agents.EventSyncFailed, func(e *state.Event) bool { return e.Ticket == a.Ticket })
	for _, body := range []string{"one", "two", "three"} {
		_, err := f.tickets.Comment(context.Background(), ident.UserPrincipal(), b.Ticket, body)
		require.NoError(t, err)
	}
	f.setStatus(b.Ticket, tickets.StatusCancelled)
	f.awaitExcept(agents.EventFinished, of(b.Agent), func(e *state.Event) bool {
		return string(e.Type) == agents.EventSyncFailed && e.Ticket == a.Ticket
	})
}

// A claim refused because another machine took the ticket is not tried
// again on every pass: the ticket's next read says who holds it, and it is
// no longer work here. Against a remote backend each try is a round trip.
func TestAClaimLostToAnotherMachineIsNotTriedAgain(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	// The ticket's id is known before it is filed: the first is "1".
	claims, lost := f.racing.claimElsewhere("1", "elsewhere")
	tk := f.file("raced", nil)
	require.Equal(t, ident.TicketID("1"), tk.ID)
	select {
	case <-lost:
	case <-f.ctx().Done():
		require.FailNow(t, "the raced ticket was never claimed")
	}
	// Every pass from here lists the raced ticket again: the one that
	// starts the next ticket has, by the time its start is waited for.
	next := f.file("next", nil)
	f.user(f.session())
	f.mgr.WaitStarts()

	assert.Equal(t, int32(2), claims.Load(), "the raced ticket once, the next once")
	assert.Equal(t, ident.MachineID("elsewhere"), f.ticket(tk.ID).ClaimedBy)
	assert.Equal(t, next.ID, f.agentFor(next.ID).Ticket)
}

// Kicks landing while the scheduler is mid-pass are one pass between them,
// not one each: a burst of state changes lists the tickets once more, not
// once per change.
func TestABurstOfKicksIsOnePass(t *testing.T) {
	t.Parallel()
	f := freeRunning(t, "")
	entered, release := make(chan struct{}, 2), make(chan struct{})
	f.racing.countLists(func() {
		entered <- struct{}{}
		<-release
	})
	f.mgr.Kick()
	<-entered // a pass is listing
	for range 20 {
		f.mgr.Kick()
	}
	release <- struct{}{}
	<-entered // the one pass the burst made is listing
	assert.Zero(t, f.mgr.KicksPending(), "the burst was one kick")
	f.racing.countLists(nil)
	close(release)
}

// With every slot taken, a pass lists no tickets: none could start. (The
// urgent pool is off here: its own free slot would be room for an urgent
// ticket.)
func TestAFullPoolListsNoTickets(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "concurrency: {max_active: 1, max_live: 4, urgent: {max_active: 0}}\n")
	s, _, _ := f.startedAgent("busy", nil)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart}) // it holds the only slot
	f.await(agents.EventState, toState(state.StateRefining))
	lists := f.racing.countLists(nil)

	f.pass()
	assert.Zero(t, lists.Load())

	f.ask(ident.AgentPrincipal(f.agentFor(f.ticketTitled("busy")).ID, f.ticketTitled("busy")))
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
	f.await(agents.EventState, toState(state.StateWaitingUser))
	f.pass()
	assert.Positive(t, lists.Load(), "a free slot lists")
}
