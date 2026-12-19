package state_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

func TestMessageReceiptSurvivesReopenAndAgentEnd(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts := &state.Options{Path: t.TempDir() + "/state.db", Logger: discardLogger(), Clock: newFakeClock()}
	s, err := state.Open(ctx, opts)
	require.NoError(t, err)
	defer func() { _ = s.Close() }()
	_, err = s.Agents.Create(ctx, newAgent("a1", "1"))
	require.NoError(t, err)
	ask, err := s.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "Proceed?"})
	require.NoError(t, err)
	req := &state.UserMessage{RequestID: "one", Agent: "a1", Body: "yes"}
	id, ticket, err := s.Messages.QueueUserMessage(ctx, req, ask.ID)
	require.NoError(t, err)
	assert.EqualValues(t, "1", ticket)
	_, err = s.Agents.SetState(ctx, &state.Transition{Agent: "a1", To: state.StateDone})
	require.NoError(t, err)
	require.NoError(t, s.Close())

	reopened, err := state.Open(ctx, opts)
	require.NoError(t, err)
	defer func() { _ = reopened.Close() }()
	retry, ticket, err := reopened.Messages.QueueUserMessage(ctx, req, ask.ID)
	require.NoError(t, err)
	assert.Equal(t, id, retry)
	assert.Empty(t, ticket)
	req.RequestID = "late"
	_, _, err = reopened.Messages.QueueUserMessage(ctx, req, ask.ID)
	require.ErrorIs(t, err, state.ErrConflict)
	pending, err := reopened.Messages.Pending(ctx, "a1")
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, state.KindAnswer, pending[0].Kind)
	assert.Equal(t, id, pending[0].ID)
}

func TestMessageReceiptBindsTextOperationAndTarget(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	f.askers(t, "a1", "a2")
	ask, err := f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "Include headers?"})
	require.NoError(t, err)
	req := &state.UserMessage{RequestID: "one", Agent: "a1", Body: "yes"}
	id, _, err := f.Messages.QueueUserMessage(ctx, req, 0)
	require.NoError(t, err)
	for _, tc := range []struct {
		in    state.UserMessage
		askID int64
	}{
		{*req, ask.ID},
		{state.UserMessage{RequestID: "one", Agent: "a2", Body: "yes"}, 0},
		{state.UserMessage{RequestID: "one", Agent: "a1", Body: "no"}, 0},
		{state.UserMessage{RequestID: "two", Agent: "a2", Body: "yes"}, ask.ID},
		{state.UserMessage{RequestID: "two", Agent: "a1", Body: "yes"}, id},
	} {
		_, _, err := f.Messages.QueueUserMessage(ctx, &tc.in, tc.askID)
		require.ErrorIs(t, err, state.ErrConflict)
	}
	_, _, err = f.Messages.QueueUserMessage(ctx, &state.UserMessage{Agent: "a1", Body: "yes"}, 0)
	require.Error(t, err)
	_, _, err = f.Messages.QueueUserMessage(ctx, &state.UserMessage{RequestID: "two", Agent: "a1", Body: " "}, 0)
	require.Error(t, err)
	assert.EqualValues(t, 2, f.count(t, "messages"))
	assert.EqualValues(t, 1, f.count(t, "message_receipts"))
	require.NoError(t, f.Messages.MarkDelivered(ctx, id, state.DeliveryTurn))
	_, err = f.Pruner.Prune(ctx, &state.PruneCutoffs{DeliveredMessages: t0.Add(time.Hour)})
	require.NoError(t, err)
	assert.Zero(t, f.count(t, "message_receipts"))
}

func TestAnswerAndReceiptRollBackTogether(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	f.askers(t, "a1")
	ask, err := f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "Proceed?"})
	require.NoError(t, err)
	req := &state.UserMessage{RequestID: "one", Agent: "a1", Body: "yes"}
	for _, op := range []string{"INSERT ON messages", "UPDATE ON asks", "INSERT ON message_receipts"} {
		require.NoError(t, f.exec(t, "CREATE TRIGGER refuse BEFORE "+op+" BEGIN SELECT RAISE(ABORT, 'refused'); END"))
		id, ticket, err := f.Messages.QueueUserMessage(ctx, req, ask.ID)
		require.ErrorContains(t, err, "refused")
		assert.Zero(t, id)
		assert.Empty(t, ticket)
		assert.EqualValues(t, 1, f.count(t, "messages"))
		assert.Zero(t, f.count(t, "message_receipts"))
		require.NoError(t, f.exec(t, "DROP TRIGGER refuse"))
	}
	id, _, err := f.Messages.QueueUserMessage(ctx, req, ask.ID)
	require.NoError(t, err)
	got, err := f.Messages.GetAsk(ctx, ask.ID)
	require.NoError(t, err)
	assert.Equal(t, id, got.AnswerID)
}
