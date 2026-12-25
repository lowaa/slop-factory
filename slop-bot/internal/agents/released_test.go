package agents_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Tests of how a host hears that another let a ticket go: the release is on
// the feed, and the periodic pass catches it from a server that doesn't say.

// heldElsewhere is a ticket for this host's user that attic holds, passed
// over by a pass that has read it so.
func (f *fixture) heldElsewhere(title string) *tickets.Ticket {
	f.t.Helper()
	tk := f.file(title, func(nt *tickets.NewTicket) { nt.Assignee = "" })
	f.claimFromAttic(tk.ID)
	_, err := f.tickets.Assign(f.ctx(), ident.UserPrincipal(), tk.ID, "ada")
	require.NoError(f.t, err)
	f.feedRead(tk.ID)
	f.noLiveAgent(tk.ID)
	return tk
}

// feedRead waits until the scheduler has heard and acted on everything the
// feed has had so far: a mark on ticket comes after it in the feed, and a
// pass that ends after the mark is recorded has evaluated what came with it.
func (f *fixture) feedRead(ticket ident.TicketID) {
	f.t.Helper()
	_, err := f.tickets.Comment(f.ctx(), ident.UserPrincipal(), ticket, "mark")
	require.NoError(f.t, err)
	f.await(string(api.EventTicketCommented), heldFor(ticket))
	f.quiet()
}

func (f *fixture) releaseFromAttic(id ident.TicketID) {
	f.t.Helper()
	_, err := f.tickets.Release(f.ctx(), ident.UserPrincipal(), id, attic)
	require.NoError(f.t, err)
}

// A ticket another host lets go is started here as soon as the feed says
// so, not at the next periodic pass: the clock here never moves.
func TestATicketLetGoElsewhereIsStartedOnHearingSo(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.heldElsewhere("Add export")
	f.releaseFromAttic(tk.ID)
	f.await(agents.EventSpawned, heldFor(tk.ID))
	assert.Equal(t, machine, f.ticket(tk.ID).ClaimedBy)
}

// A server from before releases were on the feed doesn't say, and with
// nothing else on the feed no pass runs: the periodic one finds the ticket
// free.
func TestATicketLetGoUnheardOfIsStartedByThePeriodicPass(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	f.racing.dontSend(tickets.EventReleased)
	tk := f.heldElsewhere("Add export")
	f.releaseFromAttic(tk.ID)
	f.clock.Advance(agents.ReconcileEvery)
	f.await(agents.EventSpawned, heldFor(tk.ID))
}

// A slop-bot from before releases were on the feed doesn't know the kind:
// for it, as for this one with a kind still to come, an event is only that
// its ticket changed. It reads the ticket, starts it, saves the cursor past
// it and goes on with the feed.
func TestAnEventOfAKindNotKnownHereIsActedOn(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.heldElsewhere("Add export")
	f.racing.relabel(tk.ID, "from_a_newer_server")
	held := f.feedCursor()
	f.releaseFromAttic(tk.ID)
	f.await(agents.EventSpawned, heldFor(tk.ID))
	// A kick already queued can start the ticket before the feed event is
	// read; the cursor still has to pass the event once the feed delivers it.
	const what = "the feed cursor saved past the unknown event"
	ctx := testwait.Step(t, what)
	testwait.Until(t, what, func() bool {
		c, _, err := f.state.Cursors.Get(ctx, cursorKey)
		return err == nil && c != held
	})

	other := f.file("Add import", func(nt *tickets.NewTicket) { nt.Assignee = "" })
	f.feedRead(other.ID)
}

// A host that let its ticket go hears of its own release too. Draining or
// drained, it starts nothing new, so it leaves the ticket for another host.
func TestAHostThatLetATicketGoDoesntTakeItBackOnHearingSo(t *testing.T) {
	t.Parallel()
	t.Run("drained", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, sharedYAML)
		tk, _ := f.pausedAtWork()
		_, err := f.moveOff(tk.ID, false)
		require.NoError(t, err)
		f.feedRead(tk.ID)
		f.noLiveAgent(tk.ID)
		assert.Empty(t, f.ticket(tk.ID).ClaimedBy)
	})
	t.Run("draining", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, sharedYAML+"concurrency: {max_active: 2, max_live: 4}\n")
		_, p := f.waitingAgent("Add export", nil)
		busy, _ := f.working("Add import")
		f.drain(0)
		// Refused, changing nothing, until the agent's own status says it
		// is paused, which comes after the pool has it parked.
		var err error
		testwait.Until(t, "the waiting agent to be movable", func() bool {
			_, err = f.moveOff(p.Ticket, false)
			return !errors.Is(err, agents.ErrNotMovable)
		})
		require.NoError(t, err)
		f.feedRead(p.Ticket)
		f.noLiveAgent(p.Ticket)
		assert.Empty(t, f.ticket(p.Ticket).ClaimedBy)
		assert.Equal(t, state.HostDraining, f.host().State, "the busy agent's turn holds the drain")
		f.do(busy, fake.Command{Cmd: fake.CmdTurnEnd})
	})
}
