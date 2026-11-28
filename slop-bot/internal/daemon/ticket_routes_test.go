package daemon

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets"
)

func ids(ts *[]api.Ticket) []string {
	out := []string{}
	for _, t := range *ts {
		out = append(out, t.ID)
	}
	return out
}

// The ticket routes carry what the ticket service does over the socket:
// list's filters, a ticket's blockers both ways, assigning, and a blocker
// added and removed (with whether it changed anything).
func TestTheTicketRoutesRoundTrip(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	run(t, newDaemon(t, p), p)
	ctx := context.Background()
	user := userClient(p)

	// Neither is open and assigned at once, or the scheduler would start an
	// agent on it: this test is about the routes.
	first, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "first", Status: "open"})
	require.NoError(t, err)
	second, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "second", Status: "open"})
	require.NoError(t, err)
	_, err = control.Call(ctx, user, api.UpdateTicketRoute, &api.TicketChange{Status: new("cancelled")}, control.Params(second.ID))
	require.NoError(t, err)
	second, err = control.Call(ctx, user, api.AssignRoute, &api.Assign{Assignee: "me"}, control.Params(second.ID))
	require.NoError(t, err)
	assert.NotEmpty(t, second.Assignee)

	all, err := control.Call(ctx, user, api.ListTicketsRoute, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{first.ID, second.ID}, ids(all))

	mine, err := control.Call(ctx, user, api.ListTicketsRoute, nil, control.Query(url.Values{"assignee": {"me"}}))
	require.NoError(t, err)
	assert.Equal(t, []string{second.ID}, ids(mine), "me is the user")
	unassigned, err := control.Call(ctx, user, api.ListTicketsRoute, nil, control.Query(url.Values{"assignee": {""}}))
	require.NoError(t, err)
	assert.Equal(t, []string{first.ID}, ids(unassigned))

	inProgress, err := control.Call(ctx, user, api.ListTicketsRoute, nil, control.Query(url.Values{"status": {"in_progress,done"}}))
	require.NoError(t, err)
	assert.Empty(t, *inProgress)
	either, err := control.Call(ctx, user, api.ListTicketsRoute, nil, control.Query(url.Values{"status": {"cancelled", "open"}}))
	require.NoError(t, err)
	assert.Len(t, *either, 2, "a status filter repeats, and a value lists several")
	cancelled, err := control.Call(ctx, user, api.ListTicketsRoute, nil, control.Query(url.Values{"status": {"cancelled"}}))
	require.NoError(t, err)
	assert.Equal(t, []string{second.ID}, ids(cancelled))

	// Blockers, added and removed, are seen from both ends.
	added, err := control.Call(ctx, user, api.AddBlockerRoute, &api.NewBlocker{On: first.ID}, control.Params(second.ID))
	require.NoError(t, err)
	assert.True(t, added.Changed)
	assert.Equal(t, []api.TicketRef{{ID: first.ID, Title: "first", Status: "open"}}, added.Ticket.BlockedBy)
	again, err := control.Call(ctx, user, api.AddBlockerRoute, &api.NewBlocker{On: first.ID}, control.Params(second.ID))
	require.NoError(t, err)
	assert.False(t, again.Changed, "the same edge twice changes nothing")

	got, err := control.Call(ctx, user, api.GetTicketRoute, nil, control.Params(second.ID))
	require.NoError(t, err)
	require.NotNil(t, got.Blockers)
	require.Len(t, got.Blockers.BlockedBy, 1)
	assert.Equal(t, first.ID, got.Blockers.BlockedBy[0].Ticket.ID)
	assert.Equal(t, api.Principal{Kind: "user"}, got.Blockers.BlockedBy[0].AddedBy)
	blocker, err := control.Call(ctx, user, api.GetTicketRoute, nil, control.Params(first.ID))
	require.NoError(t, err)
	require.Len(t, blocker.Blockers.Blocks, 1)
	assert.Equal(t, second.ID, blocker.Blockers.Blocks[0].Ticket.ID)

	removed, err := control.Call(ctx, user, api.RemoveBlockerRoute, nil, control.Params(second.ID, first.ID))
	require.NoError(t, err)
	assert.True(t, removed.Changed)
	assert.Empty(t, removed.Ticket.BlockedBy)
	removed, err = control.Call(ctx, user, api.RemoveBlockerRoute, nil, control.Params(second.ID, first.ID))
	require.NoError(t, err)
	assert.False(t, removed.Changed)

	// Assigning and unassigning.
	cleared, err := control.Call(ctx, user, api.AssignRoute, &api.Assign{}, control.Params(second.ID))
	require.NoError(t, err)
	assert.Empty(t, cleared.Assignee)
}

func TestTheTicketRoutesAnswerWhatTheRulesRefuse(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	run(t, newDaemon(t, p), p)
	ctx := context.Background()
	user := userClient(p)
	tk, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "t", Status: "open"})
	require.NoError(t, err)

	_, err = control.Call(ctx, user, api.GetTicketRoute, nil, control.Params("999"))
	require.ErrorIs(t, err, tickets.ErrNotFound)
	var apiErr *control.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusNotFound, apiErr.Status)

	_, err = control.Call(ctx, user, api.AddBlockerRoute, &api.NewBlocker{On: tk.ID}, control.Params(tk.ID))
	assert.ErrorIs(t, err, tickets.ErrCycle, "a ticket waiting on itself")
	_, err = control.Call(ctx, user, api.AssignRoute, &api.Assign{}, control.Params("999"))
	assert.ErrorIs(t, err, tickets.ErrNotFound)
	_, err = control.Call(ctx, user, api.CommentRoute, &api.NewComment{Body: "a\x00b"}, control.Params(tk.ID))
	assert.ErrorIs(t, err, tickets.ErrInvalid)
	_, err = control.Call(ctx, user, api.UpdateTicketRoute, &api.TicketChange{Status: new("done")}, control.Params(tk.ID))
	assert.ErrorIs(t, err, tickets.ErrInvalidTransition, "open can't go straight to done")
}
