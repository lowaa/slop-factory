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
}

// A machine claims a ticket before working it; another machine is refused
// until the claim is released, and releasing names the holder.
func testClaimOneMachine(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	work := f.ticket("work")
	assert.Empty(t, work.ClaimedBy)

	claimed, err := f.sys.Claim(f.ctx, user, work.ID, "m1")
	require.NoError(t, err)
	assert.Equal(t, ident.MachineID("m1"), claimed.ClaimedBy)
	assert.Equal(t, claimed, f.get(work.ID), "Claim answers with what Get reads")
	listed, err := f.list(nil)
	require.NoError(t, err)
	assert.Equal(t, claimed.ClaimedBy, listed[0].ClaimedBy, "List carries the claim")

	again, err := f.sys.Claim(f.ctx, user, work.ID, "m1")
	require.NoError(t, err, "claiming what the machine holds is a no-op")
	assert.Equal(t, claimed, again)
	_, err = f.sys.Claim(f.ctx, user, work.ID, "m2")
	require.ErrorIs(t, err, tickets.ErrClaimed)
	_, err = f.sys.Release(f.ctx, user, work.ID, "m2")
	require.ErrorIs(t, err, tickets.ErrClaimed, "only the holder's claim is released")
	assert.Equal(t, claimed.ClaimedBy, f.get(work.ID).ClaimedBy)

	released, err := f.sys.Release(f.ctx, user, work.ID, "m1")
	require.NoError(t, err)
	assert.Empty(t, released.ClaimedBy)
	_, err = f.sys.Release(f.ctx, user, work.ID, "m1")
	require.NoError(t, err, "releasing an unclaimed ticket is a no-op")
	taken, err := f.sys.Claim(f.ctx, user, work.ID, "m2")
	require.NoError(t, err)
	assert.Equal(t, ident.MachineID("m2"), taken.ClaimedBy)

	_, err = f.sys.Claim(f.ctx, user, missing, "m1")
	require.ErrorIs(t, err, tickets.ErrNotFound)
	_, err = f.sys.Release(f.ctx, user, missing, "m1")
	require.ErrorIs(t, err, tickets.ErrNotFound)
	_, err = f.sys.Claim(f.ctx, user, work.ID, "")
	require.ErrorIs(t, err, tickets.ErrInvalid)
}

// Where work runs is the scheduler's call, made for the user: an agent
// claiming or releasing, even its own ticket, is refused.
func testClaimUserOnly(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	a := f.agent("builder-1")
	_, err := f.sys.Claim(f.ctx, a, a.Ticket, "m1")
	require.ErrorIs(t, err, tickets.ErrNotPermitted)
	_, err = f.sys.Claim(f.ctx, user, a.Ticket, "m1")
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
	claimed, err := f.sys.Claim(f.ctx, user, work.ID, "m1")
	require.NoError(t, err)
	assert.Equal(t, work.Version, claimed.Version)
	_, err = f.sys.Update(f.ctx, user, work.ID, &tickets.TicketChange{Title: ptr("edited"), IfVersion: &work.Version})
	require.NoError(t, err, "an edit from before the claim still applies")
	released, err := f.sys.Release(f.ctx, user, work.ID, "m1")
	require.NoError(t, err)
	assert.Equal(t, "edited", released.Title)
}
