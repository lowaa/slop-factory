package conformance

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var shareTests = []test{
	{"Share/RoundTrip", testShare},
	{"Share/OnlyTheUserShares", testOnlyTheUserShares},
	{"Share/OneOfTwoMachinesReservesIt", testShareReserved},
	{"Share/AnIssueIsOneTickets", testIssueIsOneTickets},
}

func (f *fixture) share(id ident.TicketID, share tickets.Share) error {
	f.t.Helper()
	_, err := f.sys.Update(f.ctx, user, id, &tickets.TicketChange{Share: &share})
	return err
}

func testShare(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	work := f.ticket("work")
	assert.Zero(t, work.Share, "a ticket isn't shared unless someone asks")
	link := tickets.Share{Project: "o/app", Issue: 7, Machine: "m1"}
	shared, err := f.sys.Update(f.ctx, user, work.ID, &tickets.TicketChange{Share: &link})
	require.NoError(t, err)
	assert.Equal(t, link, shared.Share)
	assert.NotEqual(t, work.Version, shared.Version)

	_, err = f.sys.Update(f.ctx, user, work.ID, &tickets.TicketChange{Title: ptr("renamed")})
	require.NoError(t, err)
	assert.Equal(t, link, f.get(work.ID).Share, "another edit leaves it")

	for name, bad := range map[string]tickets.Share{
		"no machine": {Project: "o/app", Issue: 1}, "no project": {Issue: 1, Machine: "m1"},
		"not a project": {Project: "app", Machine: "m1"}, "capitals": {Project: "O/app", Machine: "m1"},
		"a negative issue": {Project: "o/app", Issue: -1, Machine: "m1"},
	} {
		require.ErrorIs(t, f.share(work.ID, bad), tickets.ErrInvalid, name)
	}
	require.NoError(t, f.share(work.ID, tickets.Share{}))
	assert.Zero(t, f.get(work.ID).Share)
}

// Two machines asked to share one ticket: the second learns of the first
// before it makes an issue.
func testShareReserved(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	work := f.ticket("work")
	reserve := func(m ident.MachineID) error {
		_, err := f.sys.Update(f.ctx, user, work.ID, &tickets.TicketChange{
			IfShare: &tickets.Share{}, Share: &tickets.Share{Project: "o/app", Machine: m},
		})
		return err
	}
	require.NoError(t, reserve("m1"))
	require.ErrorIs(t, reserve("m2"), tickets.ErrShareChanged)
	assert.Equal(t, tickets.Share{Project: "o/app", Machine: "m1"}, f.get(work.ID).Share)
}

func testIssueIsOneTickets(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	first, second := f.ticket("first"), f.ticket("second")
	link := tickets.Share{Project: "o/app", Issue: 7, Machine: "m1"}
	require.NoError(t, f.share(first.ID, link))
	require.ErrorIs(t, f.share(second.ID, link), tickets.ErrIssueShared)
	require.ErrorIs(t, f.share(second.ID, tickets.Share{Project: "o/app", Issue: 7, Machine: "m2"}), tickets.ErrIssueShared)
	assert.Zero(t, f.get(second.ID).Share)

	require.NoError(t, f.share(second.ID, tickets.Share{Project: "o/lib", Issue: 7, Machine: "m1"}), "another project's 7")
	require.NoError(t, f.share(first.ID, tickets.Share{Project: "o/app", Issue: 7, Machine: "m2"}), "another machine takes its own over")
	reserved := tickets.Share{Project: "o/app", Machine: "m1"}
	third, fourth := f.ticket("third"), f.ticket("fourth")
	require.NoError(t, f.share(third.ID, reserved))
	require.NoError(t, f.share(fourth.ID, reserved), "reservations have no issue to clash over")
}

// Sharing publishes a ticket, so no agent does it: not on its own ticket, not
// with a status it may set, and not to the value it has.
func testOnlyTheUserShares(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	a := f.agent("builder-1")
	share := &tickets.Share{Project: "o/app", Issue: 7, Machine: "m1"}
	_, err := f.sys.Update(f.ctx, a, a.Ticket, &tickets.TicketChange{Share: share})
	require.ErrorIs(t, err, tickets.ErrShareUserOnly)
	_, err = f.sys.Update(f.ctx, a, a.Ticket, &tickets.TicketChange{Status: ptr(tickets.StatusDone), Share: share})
	require.ErrorIs(t, err, tickets.ErrShareUserOnly)
	assert.Zero(t, f.get(a.Ticket).Share)

	_, err = f.sys.Update(f.ctx, user, a.Ticket, &tickets.TicketChange{Share: share})
	require.NoError(t, err)
	_, err = f.sys.Update(f.ctx, a, a.Ticket, &tickets.TicketChange{Share: &tickets.Share{}})
	require.ErrorIs(t, err, tickets.ErrShareUserOnly, "nor does one stop the sharing")
	assert.Equal(t, *share, f.get(a.Ticket).Share)
}
