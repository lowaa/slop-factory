package local_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type deleteFixture struct {
	t               *testing.T
	s               *local.System
	blocker, w1, w2 *tickets.Ticket
	ctx             context.Context
}

// newDeleteFixture is a blocker two tickets wait on.
func newDeleteFixture(t *testing.T) *deleteFixture {
	t.Helper()
	ctx := context.Background()
	s := newBackend(t, &tickets.Config{}).open(t)
	f := &deleteFixture{t: t, s: s, ctx: ctx}
	f.blocker = f.create("blocker")
	f.w1, f.w2 = f.create("first"), f.create("second")
	for _, w := range []*tickets.Ticket{f.w1, f.w2} {
		_, err := s.AddBlocker(ctx, ident.UserPrincipal(), w.ID, f.blocker.ID)
		require.NoError(t, err)
	}
	return f
}

func (f *deleteFixture) create(title string) *tickets.Ticket {
	f.t.Helper()
	tk, err := f.s.Create(f.ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: title, Status: tickets.StatusOpen})
	require.NoError(f.t, err)
	return tk
}

func TestDeletingATicketOthersWaitOnIsRefusedNamingThem(t *testing.T) {
	t.Parallel()
	f := newDeleteFixture(t)
	err := f.s.Delete(f.ctx, ident.UserPrincipal(), f.blocker.ID, nil)
	require.ErrorIs(t, err, tickets.ErrWaitedOn)
	assert.ErrorContains(t, err, string(f.w1.ID)+", "+string(f.w2.ID)+" waits on "+string(f.blocker.ID))
	err = f.s.Delete(f.ctx, ident.UserPrincipal(), f.blocker.ID, &tickets.DeleteOptions{})
	require.ErrorIs(t, err, tickets.ErrWaitedOn)

	_, err = f.s.Get(f.ctx, f.blocker.ID)
	require.NoError(t, err, "nothing was deleted")
	got, err := f.s.Get(f.ctx, f.w1.ID)
	require.NoError(t, err)
	assert.Len(t, got.BlockedBy, 1, "still blocked")
}

// Only a ticket that holds others up is kept: a finished blocker, or one
// whose waiting tickets have ended, deletes as any other.
func TestDeletingABlockerThatHoldsNothingUpNeedsNoSetting(t *testing.T) {
	t.Parallel()
	f := newDeleteFixture(t)
	for _, w := range []*tickets.Ticket{f.w1, f.w2} {
		_, err := f.s.Update(f.ctx, ident.UserPrincipal(), w.ID, &tickets.TicketChange{Status: new(tickets.StatusCancelled)})
		require.NoError(t, err)
	}
	require.NoError(t, f.s.Delete(f.ctx, ident.UserPrincipal(), f.blocker.ID, nil))

	done := newDeleteFixture(t)
	for _, st := range []tickets.Status{tickets.StatusInProgress, tickets.StatusDone} {
		_, err := done.s.Update(done.ctx, ident.UserPrincipal(), done.blocker.ID, &tickets.TicketChange{Status: new(st)})
		require.NoError(t, err)
	}
	require.NoError(t, done.s.Delete(done.ctx, ident.UserPrincipal(), done.blocker.ID, nil))
}

func TestDeletingWithUnblockWaitingUnblocksThemAsARemovedBlockerWould(t *testing.T) {
	t.Parallel()
	f := newDeleteFixture(t)
	other := f.create("other blocker")
	_, err := f.s.AddBlocker(f.ctx, ident.UserPrincipal(), f.w2.ID, other.ID)
	require.NoError(t, err)

	require.NoError(t, f.s.Delete(f.ctx, ident.UserPrincipal(), f.blocker.ID, &tickets.DeleteOptions{UnblockWaiting: true}))
	_, err = f.s.Get(f.ctx, f.blocker.ID)
	require.ErrorIs(t, err, tickets.ErrNotFound)

	first, err := f.s.Get(f.ctx, f.w1.ID)
	require.NoError(t, err)
	assert.Empty(t, first.BlockedBy)
	require.NotEmpty(t, first.Comments)
	assert.Equal(t, tickets.UnblockedOnComment(f.blocker), first.Comments[len(first.Comments)-1].Body)
	second, err := f.s.Get(f.ctx, f.w2.ID)
	require.NoError(t, err)
	assert.Equal(t, []ident.TicketID{other.ID}, refIDs(second.BlockedBy), "its other blocker still holds it")

	kinds := feedKinds(t, f)
	assert.Equal(t, []tickets.EventKind{tickets.EventBlockersChanged, tickets.EventUnblocked}, last(kinds[f.w1.ID], 2))
	assert.Equal(t, []tickets.EventKind{tickets.EventBlockersChanged, tickets.EventBlockersChanged}, last(kinds[f.w2.ID], 2),
		"changed, and not unblocked: it waits on another")
}

func refIDs(rs []tickets.TicketRef) []ident.TicketID {
	out := make([]ident.TicketID, len(rs))
	for i, r := range rs {
		out[i] = r.ID
	}
	return out
}

// feedKinds is the kinds of each ticket's events in the feed so far. A
// comment written last marks the feed's end, so nothing waits on a clock
// for events that don't come.
func feedKinds(t *testing.T, f *deleteFixture) map[ident.TicketID][]tickets.EventKind {
	t.Helper()
	mark := f.create("mark")
	_, err := f.s.Comment(f.ctx, ident.UserPrincipal(), mark.ID, "end")
	require.NoError(t, err)
	require.NoError(t, f.s.Start(f.ctx, ""))
	out := map[ident.TicketID][]tickets.EventKind{}
	for ev := range f.s.Events() {
		if ev.Ticket == mark.ID && ev.Kind == tickets.EventCommented {
			break
		}
		out[ev.Ticket] = append(out[ev.Ticket], ev.Kind)
	}
	return out
}

func last(kinds []tickets.EventKind, n int) []tickets.EventKind {
	if len(kinds) < n {
		return kinds
	}
	return kinds[len(kinds)-n:]
}

func TestDeleteIsTheUsersAndOfALeafTicketThatExists(t *testing.T) {
	t.Parallel()
	f := newDeleteFixture(t)
	parent := f.create("parent")
	_, err := f.s.Create(f.ctx, ident.AgentPrincipal("a-1", parent.ID), &tickets.NewTicket{Title: "child"})
	require.NoError(t, err)

	require.ErrorIs(t, f.s.Delete(f.ctx, ident.AgentPrincipal("a-1", parent.ID), parent.ID, nil), tickets.ErrUserOnly)
	err = f.s.Delete(f.ctx, ident.UserPrincipal(), parent.ID, &tickets.DeleteOptions{UnblockWaiting: true})
	require.ErrorIs(t, err, tickets.ErrInvalid)
	assert.ErrorContains(t, err, "has 1 child ticket(s)")
	require.ErrorIs(t, f.s.Delete(f.ctx, ident.UserPrincipal(), "999", nil), tickets.ErrNotFound)
	require.Error(t, f.s.Delete(f.ctx, ident.UserPrincipal(), "not-a-number", nil))
	_, err = f.s.Get(f.ctx, parent.ID)
	require.NoError(t, err, "nothing was deleted")
}

// A delete that can't unblock a waiting ticket, or remove a row, rolls back
// whole: the blocker and every edge stay.
func TestADeleteThatFailsPartWayChangesNothing(t *testing.T) {
	t.Parallel()
	for name, trigger := range map[string]string{
		"the unblock comment": `CREATE TRIGGER stop BEFORE INSERT ON comments BEGIN SELECT RAISE(ABORT, 'refused'); END`,
		"a row's removal":     `CREATE TRIGGER stop BEFORE DELETE ON tickets BEGIN SELECT RAISE(ABORT, 'refused'); END`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newDeleteFixture(t)
			require.NoError(t, sqlitextest.Exec(t, f.s.DB(), trigger))
			err := f.s.Delete(f.ctx, ident.UserPrincipal(), f.blocker.ID, &tickets.DeleteOptions{UnblockWaiting: true})
			require.ErrorContains(t, err, "refused")
			_, err = f.s.Get(f.ctx, f.blocker.ID)
			require.NoError(t, err)
			got, err := f.s.Get(f.ctx, f.w1.ID)
			require.NoError(t, err)
			assert.Len(t, got.BlockedBy, 1)
		})
	}
}
