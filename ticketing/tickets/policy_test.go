package tickets_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestOpenBlocker(t *testing.T) {
	t.Parallel()
	for _, s := range tickets.Statuses() {
		assert.Equal(t, s != tickets.StatusDone, tickets.OpenBlocker(s), "%s", s)
	}
}

func TestApplyChangeAndSameEditable(t *testing.T) {
	t.Parallel()
	cur := &tickets.Ticket{ID: "1", Title: "t", Status: tickets.StatusOpen, Repos: []string{"a"}, Version: "3"}
	assert.True(t, tickets.SameEditable(cur, tickets.ApplyChange(cur, &tickets.TicketChange{})))
	title, body, st := "u", "b", tickets.StatusInProgress
	spec := tickets.AgentSpec{Harness: "pi"}
	next := tickets.ApplyChange(cur, &tickets.TicketChange{
		Title: &title, Body: &body, Status: &st, Agent: &spec, AutoMerge: new(bool),
		Urgent: &tickets.UrgentChange{Urgent: true, Reason: " red "}, Repos: &[]string{"b"},
	})
	assert.Equal(t, &tickets.Ticket{
		ID: "1", Title: "u", Body: "b", Status: st, Agent: spec, Urgent: true, UrgentReason: "red",
		Repos: []string{"b"}, Version: "3",
	}, next)
	assert.Equal(t, "t", cur.Title, "cur is left as it is")
	assert.False(t, tickets.SameEditable(cur, next))
	assert.True(t, tickets.UrgentNews(cur, next))
	assert.False(t, tickets.UrgentNews(next, next))
}

func TestUpdateEvent(t *testing.T) {
	t.Parallel()
	kind, ok := tickets.UpdateEvent(true, true)
	assert.True(t, ok)
	assert.Equal(t, tickets.EventUpdated, kind, "one write is one event: the change's")
	kind, ok = tickets.UpdateEvent(false, true)
	assert.True(t, ok)
	assert.Equal(t, tickets.EventCommented, kind)
	_, ok = tickets.UpdateEvent(false, false)
	assert.False(t, ok)
}

func TestBlockerPolicy(t *testing.T) {
	t.Parallel()
	open := &tickets.Ticket{ID: "1", Title: "b", Status: tickets.StatusInProgress}
	done := &tickets.Ticket{ID: "1", Title: "b", Status: tickets.StatusDone}
	cancelled := &tickets.Ticket{Status: tickets.StatusCancelled}
	assert.True(t, tickets.BlockerOpenChanged(open, done))
	assert.True(t, tickets.BlockerOpenChanged(done, open))
	assert.False(t, tickets.BlockerOpenChanged(open, cancelled), "a cancelled blocker still blocks")
	assert.True(t, tickets.RemovalMayUnblock(open))
	assert.False(t, tickets.RemovalMayUnblock(done))

	assert.True(t, tickets.Unblocked(&tickets.Ticket{Status: tickets.StatusOpen}))
	assert.False(t, tickets.Unblocked(&tickets.Ticket{Status: tickets.StatusOpen, BlockedBy: []tickets.TicketRef{{ID: "2"}}}))
	assert.False(t, tickets.Unblocked(cancelled), "a finished ticket has nothing to schedule")

	assert.Equal(t, "Blocked on #1: b", tickets.BlockedOnComment(open))
	assert.Equal(t, "No longer blocked on #1: b", tickets.UnblockedOnComment(open))
	assert.Equal(t, "Marked urgent: why", tickets.UrgentComment("why"))
}

func TestCheckClaimAndRelease(t *testing.T) {
	t.Parallel()
	free := &tickets.Ticket{ID: "1"}
	mine := &tickets.Ticket{ID: "1", ClaimedBy: "m1"}
	theirs := &tickets.Ticket{ID: "1", ClaimedBy: "m2"}

	changed, err := tickets.CheckClaim(user, free, &tickets.Machine{ID: "m1"})
	require.NoError(t, err)
	assert.True(t, changed)
	changed, err = tickets.CheckClaim(user, mine, &tickets.Machine{ID: "m1"})
	require.NoError(t, err)
	assert.False(t, changed, "claiming again is a no-op")
	_, err = tickets.CheckClaim(user, theirs, &tickets.Machine{ID: "m1"})
	require.ErrorIs(t, err, tickets.ErrClaimed)

	changed, err = tickets.CheckRelease(user, mine, "m1")
	require.NoError(t, err)
	assert.True(t, changed)
	changed, err = tickets.CheckRelease(user, free, "m1")
	require.NoError(t, err)
	assert.False(t, changed)
	_, err = tickets.CheckRelease(user, theirs, "m1")
	require.ErrorIs(t, err, tickets.ErrClaimed)

	_, err = tickets.CheckClaim(agent1, free, &tickets.Machine{ID: "m1"})
	require.ErrorIs(t, err, tickets.ErrUserOnly)
	_, err = tickets.CheckRelease(user, mine, " ")
	require.ErrorIs(t, err, tickets.ErrInvalid)
	_, err = tickets.CheckClaim(ident.Principal{}, free, &tickets.Machine{ID: "m1"})
	require.ErrorIs(t, err, tickets.ErrInvalidPrincipal)
}

func TestCheckChangeIfVersion(t *testing.T) {
	t.Parallel()
	cur := &tickets.Ticket{ID: "1", Title: "t", Status: tickets.StatusOpen, Version: "7"}
	title := "u"
	require.NoError(t, tickets.CheckChange(user, &tickets.Config{}, cur, &tickets.TicketChange{Title: &title, IfVersion: new("7")}))
	err := tickets.CheckChange(user, &tickets.Config{}, cur, &tickets.TicketChange{Title: &title, IfVersion: new("6")})
	require.ErrorIs(t, err, tickets.ErrVersionChanged)
	st := tickets.StatusOpen
	err = tickets.CheckChange(user, &tickets.Config{}, cur, &tickets.TicketChange{Status: &st, IfVersion: new("6")})
	require.ErrorIs(t, err, tickets.ErrVersionChanged, "even a retried move")
}

type pages struct {
	calls []tickets.Query
	err   error
}

func (p *pages) List(_ context.Context, q *tickets.Query) (*tickets.TicketPage, error) {
	p.calls = append(p.calls, *q)
	if p.err != nil {
		return nil, p.err
	}
	switch q.After {
	case "":
		return &tickets.TicketPage{Tickets: []*tickets.Ticket{{ID: "1"}}, Next: "p2"}, nil
	default:
		return &tickets.TicketPage{Tickets: []*tickets.Ticket{{ID: "2"}}}, nil
	}
}

func TestListAll(t *testing.T) {
	t.Parallel()
	p := &pages{}
	q := &tickets.Query{Limit: 1}
	all, err := tickets.ListAll(t.Context(), p, q)
	require.NoError(t, err)
	assert.Len(t, all, 2)
	assert.Equal(t, []tickets.Query{{Limit: 1}, {Limit: 1, After: "p2"}}, p.calls)
	assert.Equal(t, &tickets.Query{Limit: 1}, q, "q is left as it was")

	none, err := tickets.ListAll(t.Context(), &pages{}, nil)
	require.NoError(t, err)
	assert.Len(t, none, 2)

	broken := errors.New("down")
	_, err = tickets.ListAll(t.Context(), &pages{err: broken}, nil)
	require.ErrorIs(t, err, broken)
	assert.True(t, tickets.FeedHealth{}.Healthy())
	assert.False(t, tickets.FeedHealth{Err: broken}.Healthy())
}
