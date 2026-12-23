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
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketsvc"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// liveAgent records a live agent on ticket and returns a client acting as it.
func liveAgent(t *testing.T, d *Daemon, p *paths.Paths, ticket string) *control.Client {
	t.Helper()
	token, err := control.NewToken()
	require.NoError(t, err)
	_, err = d.state.Agents.Create(context.Background(), &state.NewAgent{
		ID: "a1", Ticket: ident.TicketID(ticket), Harness: "claude-code", Driver: "stream-json",
		Pool: state.PoolNormal, State: state.StateStarting, TokenHash: control.HashToken(token),
	})
	require.NoError(t, err)
	return agentClient(p, token)
}

// usersTicket files an open ticket assigned to slop-bot's user, for a test's
// liveAgent: a ticket not the user's has its agent stopped and its merges
// refused. It waits on a blocker, so the scheduler starts no agent of its
// own for it.
func usersTicket(t *testing.T, user *control.Client, n *api.NewTicket) string {
	t.Helper()
	blocker, err := control.Call(context.Background(), user, api.CreateTicketRoute, &api.NewTicket{Title: "blocker"})
	require.NoError(t, err)
	n.Status, n.Assign, n.BlockedOn = "open", true, []string{blocker.ID}
	tk, err := control.Call(context.Background(), user, api.CreateTicketRoute, n)
	require.NoError(t, err)
	return tk.ID
}

func TestASpecChangeIsRefusedWhileTheTicketsAgentLives(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	ctx := context.Background()
	user := userClient(p)

	tk, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "t"})
	require.NoError(t, err)
	effort := "low"
	change := &api.TicketChange{Agent: &api.AgentSpecChange{Effort: &effort}}
	_, err = control.Call(ctx, user, api.UpdateTicketRoute, change, control.Params(tk.ID))
	require.NoError(t, err, "no agent yet")

	liveAgent(t, d, p, tk.ID)
	effort = "high"
	_, err = control.Call(ctx, user, api.UpdateTicketRoute, change, control.Params(tk.ID))
	var apiErr *control.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusConflict, apiErr.Status)
	assert.ErrorIs(t, err, ticketsvc.ErrAgentLive)

	title := "renamed"
	_, err = control.Call(ctx, user, api.UpdateTicketRoute, &api.TicketChange{Title: &title}, control.Params(tk.ID))
	require.NoError(t, err, "other edits are fine")
}

func TestTellAllRefusesInterrupt(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	_, err := control.Call(context.Background(), userClient(p), api.TellRoute, &api.Tell{All: true, Interrupt: true, Text: "stop"})
	assert.ErrorIs(t, err, control.ErrBadRequest)
	assert.ErrorContains(t, err, "--interrupt")
}

func TestAnAgentsInboxSkipsWhatWasAlreadyPushedToIt(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	ctx := context.Background()
	user := userClient(p)

	tk, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "t"})
	require.NoError(t, err)
	agent := liveAgent(t, d, p, tk.ID)
	msgs := d.state.Messages
	toAgent, err := msgs.Enqueue(ctx, &state.NewMessage{From: state.UserParty, To: "a1", Kind: state.KindTell, Body: "old instruction"})
	require.NoError(t, err)
	require.NoError(t, msgs.MarkDelivered(ctx, toAgent.ID, state.DeliveryTurn))
	_, err = msgs.Enqueue(ctx, &state.NewMessage{From: state.UserParty, To: "a1", Kind: state.KindTell, Body: "new instruction"})
	require.NoError(t, err)

	got, err := control.Call(ctx, agent, api.InboxRoute, nil)
	require.NoError(t, err)
	require.Len(t, *got, 1)
	assert.Equal(t, "new instruction", (*got)[0].Body)

	// The user's inbox is every unread message, delivered or not.
	toUser, err := msgs.Enqueue(ctx, &state.NewMessage{From: "a1", To: state.UserParty, Kind: state.KindTell, Body: "fyi"})
	require.NoError(t, err)
	require.NoError(t, msgs.MarkDelivered(ctx, toUser.ID, state.DeliveryInbox))
	mine, err := control.Call(ctx, user, api.InboxRoute, nil)
	require.NoError(t, err)
	require.Len(t, *mine, 1)
	assert.Equal(t, "fyi", (*mine)[0].Body)
}

// An ?after= that isn't a seq is refused: read as 0, it would replay the
// whole log to a follower that meant to start somewhere else.
func TestABadAfterIsRefusedNotReadAsTheStart(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	run(t, newDaemon(t, p), p)
	for _, after := range []string{"abc", "-1", "1.5"} {
		_, err := control.OpenStream(context.Background(), userClient(p), api.EventsRoute, nil, control.Query(url.Values{"after": {after}}))
		assert.ErrorIs(t, err, control.ErrBadRequest, after)
	}
	_, err := control.OpenStream(context.Background(), userClient(p), api.WatchRoute, nil, control.Params("t1-aaaaaa"), control.Query(url.Values{"after": {"x"}}))
	assert.ErrorIs(t, err, control.ErrBadRequest)
	// A transcript's are counts, which the CLI sends as numbers.
	for _, name := range []string{"after", "tail"} {
		_, err = control.OpenStream(context.Background(), userClient(p), api.TranscriptRoute, nil, control.Params("t1-aaaaaa"), control.Query(url.Values{name: {"-1"}}))
		assert.ErrorIs(t, err, control.ErrBadRequest, name)
	}
}

// Reading the inbox marks nothing: a reader that loses the answer reads the
// same messages again. Only an ack marks them read, and only the caller's.
func TestTheInboxIsReadThenAcknowledged(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	ctx := context.Background()
	user := userClient(p)
	tk, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "t"})
	require.NoError(t, err)
	agent := liveAgent(t, d, p, tk.ID)
	msg, err := d.state.Messages.Enqueue(ctx, &state.NewMessage{From: "a1", To: state.UserParty, Kind: state.KindTell, Body: "fyi"})
	require.NoError(t, err)

	for range 2 {
		got, err := control.Call(ctx, user, api.InboxRoute, nil)
		require.NoError(t, err)
		require.Len(t, *got, 1, "unread until acknowledged")
	}
	acked, err := control.Call(ctx, agent, api.InboxAckRoute, &api.InboxAck{IDs: []int64{msg.ID}})
	require.NoError(t, err)
	assert.Zero(t, acked.Read, "an agent can't mark the user's messages")

	acked, err = control.Call(ctx, user, api.InboxAckRoute, &api.InboxAck{IDs: []int64{msg.ID}})
	require.NoError(t, err)
	assert.Equal(t, int64(1), acked.Read)
	got, err := control.Call(ctx, user, api.InboxRoute, nil)
	require.NoError(t, err)
	assert.Empty(t, *got)
}
