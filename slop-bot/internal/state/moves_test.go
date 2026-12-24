package state_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

func TestMovedIsEveryTicketWhoseNewestAgentEndedMoved(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	moved := func(id ident.AgentID) {
		t.Helper()
		require.NoError(t, f.Agents.SetMovedTo(ctx, id, state.MoveTarget{Harness: "codex"}))
		f.setState(t, id, state.StateDone)
	}
	// Moved, nothing since: wanted.
	f.createAgent(t, "a1", "1")
	moved("a1")
	// Moved, and its successor already started (same millisecond: creation
	// order decides).
	f.createAgent(t, "a2", "2")
	moved("a2")
	f.createAgent(t, "a3", "2")
	// Marked, but not ended yet.
	f.createAgent(t, "a4", "3")
	require.NoError(t, f.Agents.SetMovedTo(ctx, "a4", state.MoveTarget{Harness: "codex"}))
	// Ended without a move.
	f.createAgent(t, "a5", "4")
	f.setState(t, "a5", state.StateDone)
	// A move cleared before the end.
	f.createAgent(t, "a6", "5")
	require.NoError(t, f.Agents.SetMovedTo(ctx, "a6", state.MoveTarget{Harness: "codex"}))
	require.NoError(t, f.Agents.SetMovedTo(ctx, "a6", state.MoveTarget{}))
	f.setState(t, "a6", state.StateDone)

	got, err := f.Agents.Moved(ctx, []ident.TicketID{"1", "2", "3", "4", "5", "6"})
	require.NoError(t, err)
	assert.Equal(t, map[ident.TicketID]bool{"1": true}, got)
	none, err := f.Agents.Moved(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, none)

	a, err := f.Agents.Get(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, "codex", a.MovedTo.Harness)
}

func TestSetMovedToRefusesAnEndedAgent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.createAgent(t, "a1", "1")
	f.setState(t, "a1", state.StateDone)
	require.ErrorIs(t, f.Agents.SetMovedTo(context.Background(), "a1", state.MoveTarget{Harness: "codex"}), state.ErrEnded)
}

func TestForTicketIsTheHarnessHistoryOldestFirst(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	f.setState(t, "a1", state.StateDone)
	f.createAgent(t, "b1", "2")
	f.clock.Advance(time.Second)
	f.createAgent(t, "a2", "1")

	got, err := f.Agents.ForTicket(ctx, "1")
	require.NoError(t, err)
	ids := make([]ident.AgentID, len(got))
	for i, a := range got {
		ids[i] = a.ID
	}
	assert.Equal(t, []ident.AgentID{"a1", "a2"}, ids)
}

func TestClosedByEndIsTheQuestionsTheEndClosedUnanswered(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	answered, err := f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "answered"})
	require.NoError(t, err)
	_, _, err = f.Messages.Answer(ctx, &state.NewMessage{From: state.UserParty, To: state.AgentParty("a1"), Body: "yes"})
	require.NoError(t, err)
	_, err = f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "left open", Options: []string{"A", "B"}, Recommendation: "A"})
	require.NoError(t, err)
	_, err = f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "may I?", Permission: permission("r1")})
	require.NoError(t, err)
	f.clock.Advance(time.Minute)
	f.setState(t, "a1", state.StateDone)

	got, err := f.Messages.ClosedByEnd(ctx, "a1")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "left open", got[0].Body)
	assert.Equal(t, []string{"A", "B"}, got[0].Options)
	assert.Equal(t, "A", got[0].Recommendation)
	assert.NotEqual(t, answered.ID, got[0].ID)
}

func TestAnsweredByIsTheQuestionsOneAnswerClosed(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	ask := func(q string) {
		_, err := f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: q})
		require.NoError(t, err)
	}
	answer := func() int64 {
		msg, _, err := f.Messages.Answer(ctx, &state.NewMessage{From: state.UserParty, To: state.AgentParty("a1"), Body: "yes"})
		require.NoError(t, err)
		return msg.ID
	}
	ask("first")
	answer()
	ask("second")
	ask("third")
	id := answer()
	ask("still open")

	got, err := f.Messages.AnsweredBy(ctx, id)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, []string{"second", "third"}, []string{got[0].Body, got[1].Body})
}

func TestReaddressHandsWaitingTicketMessagesToTheSuccessor(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	// An ask is outgoing from the agent to the user, never in its inbox.
	ask, err := f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "queued ask"})
	require.NoError(t, err)
	f.setState(t, "a1", state.StateDone)
	f.createAgent(t, "a2", "1")
	f.createAgent(t, "other", "2")
	enqueue := func(to ident.AgentID, kind state.MessageKind, body string, files *state.MessageFiles, followsTicket bool) *state.Message {
		t.Helper()
		m, err := f.Messages.Enqueue(ctx, &state.NewMessage{
			From: state.UserParty, To: state.AgentParty(to), Kind: kind, Body: body,
			Files: files, FollowsTicket: followsTicket,
		})
		require.NoError(t, err)
		return m
	}
	enqueue("a1", state.KindTell, "queued tell", nil, false)
	answer, _, err := f.Messages.Answer(ctx, &state.NewMessage{
		From: state.UserParty, To: state.AgentParty("a1"), Body: "queued answer",
	})
	require.NoError(t, err)
	require.NotZero(t, answer.ID)
	// A ticket-following system notice (a merge or approval, say) moves.
	enqueue("a1", state.KindSystem, "queued ticket notice", nil, true)
	// Nudges and notices about the agent itself stay with the ended agent.
	enqueue("a1", state.KindNudge, "queued nudge", nil, false)
	enqueue("a1", state.KindSystem, "your turn failed", nil, false)
	enqueue("a1", state.KindTell, "attached to its ticket", &state.MessageFiles{Ticket: "1"}, false)

	// Delivered and read messages never move or duplicate.
	delivered := enqueue("a1", state.KindTell, "delivered tell", nil, false)
	require.NoError(t, f.Messages.MarkDelivered(ctx, delivered.ID, state.DeliveryTurn))
	read := enqueue("a1", state.KindSystem, "read ticket notice", nil, true)
	require.NoError(t, f.Messages.MarkDelivered(ctx, read.ID, state.DeliveryInbox))
	_, err = f.Messages.MarkRead(ctx, state.AgentParty("a1"), []int64{read.ID})
	require.NoError(t, err)

	// Another recipient and another ticket's attachment stay put.
	enqueue("other", state.KindTell, "someone else's tell", nil, false)
	enqueue("a1", state.KindTell, "attached to another ticket", &state.MessageFiles{Ticket: "2"}, false)

	n, err := f.Messages.Readdress(ctx, "a1", "a2")
	require.NoError(t, err)
	assert.Equal(t, int64(4), n)

	moved, err := f.Messages.Pending(ctx, state.AgentParty("a2"))
	require.NoError(t, err)
	bodies := make([]string, 0, len(moved))
	for _, m := range moved {
		bodies = append(bodies, m.Body)
	}
	assert.Equal(t, []string{
		"queued tell", "queued answer", "queued ticket notice", "attached to its ticket",
	}, bodies)

	// The agent-scoped notices, delivered message, wrong-ticket attachment
	// and other recipient remain on the old side; nothing queued that should
	// have moved is left behind.
	left, err := f.Messages.Unread(ctx, state.AgentParty("a1"))
	require.NoError(t, err)
	bodies = bodies[:0]
	for _, m := range left {
		bodies = append(bodies, m.Body)
	}
	assert.Equal(t, []string{
		"queued nudge", "your turn failed", "delivered tell", "attached to another ticket",
	}, bodies)

	// The ask stays addressed to the user and was not copied to a2.
	userInbox, err := f.Messages.Pending(ctx, state.UserParty)
	require.NoError(t, err)
	foundAsk := false
	for _, m := range userInbox {
		if m.ID == ask.ID {
			foundAsk = true
			assert.Equal(t, state.KindAsk, m.Kind)
			assert.Equal(t, state.UserParty, m.To)
		}
	}
	assert.True(t, foundAsk, "the outgoing ask stays with the user")

	kept, err := f.Messages.Unread(ctx, state.AgentParty("other"))
	require.NoError(t, err)
	require.Len(t, kept, 1)
	assert.Equal(t, "someone else's tell", kept[0].Body)

	// The read message is still on a1, not duplicated to a2.
	a1Read, err := f.db.Reader().NewSelect().Table("messages").
		Where("id = ? AND recipient = ? AND status = ?", read.ID, string(state.AgentParty("a1")), string(state.StatusRead)).
		Count(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), a1Read)
	a2Count, err := f.db.Reader().NewSelect().Table("messages").
		Where("recipient = ?", string(state.AgentParty("a2"))).Count(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(4), a2Count)
}
