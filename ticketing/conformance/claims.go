package conformance

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var claimTests = []test{
	{"Claims/OneMachineHoldsATicket", testClaimOneMachine},
	{"Claims/OnlyTheUserClaims", testClaimUserOnly},
	{"Claims/AClaimIsNotAnEdit", testClaimNotAnEdit},
	{"Claims/AMachineProvidesWhatTheTicketNeeds", testClaimNeeds},
	{"Claims/TheHolderKeepsATicketWhoseNeedsChange", testClaimKeptWhenNeedsChange},
}

// A machine claims a ticket before working it; another machine is refused
// until the claim is released, and releasing names the holder.
func testClaimOneMachine(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	work := f.ticket("work")
	assert.Empty(t, work.ClaimedBy)

	claimed, err := f.sys.Claim(f.ctx, user, work.ID, machine("m1"))
	require.NoError(t, err)
	assert.Equal(t, ident.MachineID("m1"), claimed.ClaimedBy)
	assert.Equal(t, claimed, f.get(work.ID), "Claim answers with what Get reads")
	listed, err := f.list(nil)
	require.NoError(t, err)
	assert.Equal(t, claimed.ClaimedBy, listed[0].ClaimedBy, "List carries the claim")

	again, err := f.sys.Claim(f.ctx, user, work.ID, machine("m1"))
	require.NoError(t, err, "claiming what the machine holds is a no-op")
	assert.Equal(t, claimed, again)
	_, err = f.sys.Claim(f.ctx, user, work.ID, machine("m2"))
	require.ErrorIs(t, err, tickets.ErrClaimed)
	_, err = f.sys.Release(f.ctx, user, work.ID, "m2")
	require.ErrorIs(t, err, tickets.ErrClaimed, "only the holder's claim is released")
	assert.Equal(t, claimed.ClaimedBy, f.get(work.ID).ClaimedBy)

	released, err := f.sys.Release(f.ctx, user, work.ID, "m1")
	require.NoError(t, err)
	assert.Empty(t, released.ClaimedBy)
	_, err = f.sys.Release(f.ctx, user, work.ID, "m1")
	require.NoError(t, err, "releasing an unclaimed ticket is a no-op")
	taken, err := f.sys.Claim(f.ctx, user, work.ID, machine("m2", "gpu", "host:den"))
	require.NoError(t, err)
	assert.Equal(t, ident.MachineID("m2"), taken.ClaimedBy)
	assert.Equal(t, "den", taken.ClaimedHost, "the claim says which host, for people")
	assert.Equal(t, taken, f.get(work.ID))
	renamed, err := f.sys.Claim(f.ctx, user, work.ID, machine("m2", "host:attic"))
	require.NoError(t, err)
	assert.Equal(t, "attic", renamed.ClaimedHost, "claiming again follows a host that was renamed")
	let, err := f.sys.Release(f.ctx, user, work.ID, "m2")
	require.NoError(t, err)
	assert.Empty(t, let.ClaimedHost)

	_, err = f.sys.Claim(f.ctx, user, missing, machine("m1"))
	require.ErrorIs(t, err, tickets.ErrNotFound)
	_, err = f.sys.Release(f.ctx, user, missing, "m1")
	require.ErrorIs(t, err, tickets.ErrNotFound)
	_, err = f.sys.Claim(f.ctx, user, work.ID, machine(""))
	require.ErrorIs(t, err, tickets.ErrInvalid)
}

// Where work runs is the scheduler's call, made for the user: an agent
// claiming or releasing, even its own ticket, is refused.
func testClaimUserOnly(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	a := f.agent("builder-1")
	_, err := f.sys.Claim(f.ctx, a, a.Ticket, machine("m1"))
	require.ErrorIs(t, err, tickets.ErrNotPermitted)
	_, err = f.sys.Claim(f.ctx, user, a.Ticket, machine("m1"))
	require.NoError(t, err)
	_, err = f.sys.Release(f.ctx, a, a.Ticket, "m1")
	require.ErrorIs(t, err, tickets.ErrNotPermitted)
	assert.Equal(t, ident.MachineID("m1"), f.get(a.Ticket).ClaimedBy)
}

// A claim is where the work runs, not what the ticket says: it leaves the
// version alone, so it never fails someone's conditional edit.
func testClaimNotAnEdit(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	work := f.ticket("work")
	claimed, err := f.sys.Claim(f.ctx, user, work.ID, machine("m1"))
	require.NoError(t, err)
	assert.Equal(t, work.Version, claimed.Version)
	_, err = f.sys.Update(f.ctx, user, work.ID, &tickets.TicketChange{Title: ptr("edited"), IfVersion: &work.Version})
	require.NoError(t, err, "an edit from before the claim still applies")
	released, err := f.sys.Release(f.ctx, user, work.ID, "m1")
	require.NoError(t, err)
	assert.Equal(t, "edited", released.Title)
}

// machine is a machine by its id, and what it provides.
func machine(id ident.MachineID, provides ...string) *tickets.Machine {
	return &tickets.Machine{ID: id, Provides: provides}
}

// The system refuses a machine that lacks something the ticket needs: the
// client's own filter may be working from an older read.
func testClaimNeeds(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	render := f.create(user, &tickets.NewTicket{Title: "render", Status: tickets.StatusOpen, Needs: []string{"gpu", "blender"}})
	for name, m := range map[string]*tickets.Machine{
		"provides nothing":        machine("m1"),
		"provides one of the two": machine("m1", "gpu"),
		"is a host named for it":  machine("m1", "blender", "host:gpu"),
		"provides something else": machine("m1", "gpu2", "blender"),
	} {
		_, err := f.sys.Claim(f.ctx, user, render.ID, m)
		require.ErrorIs(t, err, tickets.ErrUnmetNeeds, name)
	}
	assert.Empty(t, f.get(render.ID).ClaimedBy, "a refused claim leaves the ticket free")
	claimed, err := f.sys.Claim(f.ctx, user, render.ID, machine("m2", "host:den", "blender", "gpu"))
	require.NoError(t, err)
	assert.Equal(t, ident.MachineID("m2"), claimed.ClaimedBy)
	_, err = f.sys.Claim(f.ctx, user, render.ID, machine("m1"))
	require.ErrorIs(t, err, tickets.ErrClaimed, "a held ticket is held, whatever the other provides")

	pinned := f.create(user, &tickets.NewTicket{Title: "pinned", Needs: []string{"host:den"}})
	_, err = f.sys.Claim(f.ctx, user, pinned.ID, machine("m1", "den", "host:attic"))
	require.ErrorIs(t, err, tickets.ErrUnmetNeeds)
	_, err = f.sys.Claim(f.ctx, user, pinned.ID, machine("m2", "host:den"))
	require.NoError(t, err)

	anywhere := f.ticket("anywhere")
	_, err = f.sys.Claim(f.ctx, user, anywhere.ID, machine("m1", "not a label"))
	require.ErrorIs(t, err, tickets.ErrInvalid)
	_, err = f.sys.Claim(f.ctx, user, anywhere.ID, machine("m2", "gpu"))
	require.NoError(t, err, "a ticket that needs nothing runs anywhere")
}

// Needs gate taking a ticket up. The machine already working it keeps it,
// and may claim it again; once it lets go, the new needs count.
func testClaimKeptWhenNeedsChange(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	work := f.ticket("work")
	_, err := f.sys.Claim(f.ctx, user, work.ID, machine("m1"))
	require.NoError(t, err)
	changed, err := f.sys.Update(f.ctx, user, work.ID, &tickets.TicketChange{Needs: &[]string{"gpu"}})
	require.NoError(t, err)
	assert.Equal(t, ident.MachineID("m1"), changed.ClaimedBy)
	_, err = f.sys.Claim(f.ctx, user, work.ID, machine("m1"))
	require.NoError(t, err)
	_, err = f.sys.Release(f.ctx, user, work.ID, "m1")
	require.NoError(t, err)
	_, err = f.sys.Claim(f.ctx, user, work.ID, machine("m1"))
	require.ErrorIs(t, err, tickets.ErrUnmetNeeds)
}
