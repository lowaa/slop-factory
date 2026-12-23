package state_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/google/uuid"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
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

func TestUnconfirmedDecisionDoesNotReplayAfterRestart(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opts := &state.Options{Path: t.TempDir() + "/state.db", Logger: discardLogger(), Clock: newFakeClock()}
	s, err := state.Open(ctx, opts)
	require.NoError(t, err)
	defer func() { _ = s.Close() }()
	d := &state.Decision{RequestID: "call", Digest: []byte("input")}
	replay, err := s.Messages.BeginDecision(ctx, d)
	require.NoError(t, err)
	assert.False(t, replay)
	require.NoError(t, s.Close())
	reopened, err := state.Open(ctx, opts)
	require.NoError(t, err)
	defer func() { _ = reopened.Close() }()
	_, err = reopened.Messages.BeginDecision(ctx, d)
	require.ErrorIs(t, err, state.ErrUnconfirmed)
	require.NoError(t, reopened.Messages.FinishDecision(ctx, d, true))
	require.ErrorIs(t, reopened.Messages.FinishDecision(ctx, d, false), state.ErrConflict)
	_, err = reopened.Agents.Create(ctx, newAgent("a1", "1"))
	require.NoError(t, err)
	_, _, err = reopened.Messages.QueueUserMessage(ctx, &state.UserMessage{RequestID: "msg", Agent: "a1", Body: "hi"}, 0)
	require.NoError(t, err)
	d.RequestID = "msg"
	_, err = reopened.Messages.BeginDecision(ctx, d)
	require.ErrorIs(t, err, state.ErrConflict)
}

func TestApprovalRollsBackOnWriteFailure(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newFixture(t)
	f.createAgent(t, "a1", "7")
	f.setState(t, "a1", state.StateWaitingMerge)
	move, err := f.Agents.LatestMove(ctx, "a1")
	require.NoError(t, err)
	d := &state.Decision{RequestID: "approval", Digest: []byte("input"), AgentID: "a1"}
	_, err = f.Messages.BeginDecision(ctx, d)
	require.NoError(t, err)
	assert.Equal(t, "7", d.TicketID)
	a := &state.MergeApproval{Agent: "a1", Ticket: "7", Since: t0, WaitID: move, Receipt: d}
	for _, op := range []string{"INSERT ON merge_grants", "INSERT ON messages", "UPDATE ON decision_receipts"} {
		require.NoError(t, f.exec(t, "CREATE TRIGGER refuse BEFORE "+op+" BEGIN SELECT RAISE(ABORT, 'write failed'); END"))
		err = f.Messages.ApproveMerge(ctx, a, "go ahead", func(context.Context) error { return nil })
		require.ErrorContains(t, err, "write failed")
		assert.Zero(t, f.count(t, "merge_grants"))
		assert.Zero(t, f.count(t, "messages"))
		_, err = f.Messages.BeginDecision(ctx, d)
		assert.ErrorIs(t, err, state.ErrUnconfirmed)
		require.NoError(t, f.exec(t, "DROP TRIGGER refuse"))
	}
}

func TestUnavailableDecisionStateBlocksWrites(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newFixture(t)
	d := &state.Decision{RequestID: "call", Digest: []byte("input"), AgentID: "a1"}
	require.NoError(t, f.exec(t, "DROP TABLE agents"))
	_, err := f.Messages.BeginDecision(ctx, d)
	require.ErrorContains(t, err, "no such table")
	assert.Zero(t, f.count(t, "decision_receipts"))
	err = f.Messages.ApproveMerge(ctx, &state.MergeApproval{Agent: "a1", Ticket: "7", Receipt: d}, "go ahead", nil)
	require.ErrorContains(t, err, "no such table")
	assert.Zero(t, f.count(t, "merge_grants"))
	require.NoError(t, f.exec(t, "DROP TABLE decision_receipts"))
	_, err = f.Messages.BeginDecision(ctx, d)
	require.ErrorContains(t, err, "no such table")
	_, _, err = f.Messages.QueueUserMessage(ctx, &state.UserMessage{RequestID: "call", Agent: "a1", Body: "hello"}, 0)
	require.ErrorContains(t, err, "decision_receipts")
	assert.Zero(t, f.count(t, "messages"))
}

func TestWorkerFileOwnership(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	f.createAgent(t, "from", "1")
	f.createAgent(t, "other", "2")
	req := &state.UserMessage{RequestID: "files", Agent: "from", Files: []harness.FileRef{{RevisionID: uuid.NewString(), Delivery: harness.Native}}}
	id, _, err := f.Messages.QueueUserMessage(ctx, req, 0)
	require.NoError(t, err)
	refs, err := f.Messages.Files(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, req.Files, refs)
	inbox, err := f.Messages.AgentInbox(ctx, "from")
	require.NoError(t, err)
	assert.Empty(t, inbox)
	f.setState(t, "from", state.StateDone)
	f.createAgent(t, "next", "1")
	moved, err := f.Messages.Readdress(ctx, "from", "other")
	require.NoError(t, err)
	assert.Zero(t, moved)
	moved, err = f.Messages.Readdress(ctx, "from", "next")
	require.NoError(t, err)
	assert.EqualValues(t, 1, moved)
	pending, err := f.Messages.Pending(ctx, "next")
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, refs, pending[0].Files.Refs)
	assert.EqualValues(t, "1", pending[0].Files.Ticket)
	retry, err := f.Messages.FileReceipt(ctx, req, 0)
	require.NoError(t, err)
	assert.Equal(t, id, retry)
	req.Files[0].Ticket = "1"
	_, err = f.Messages.FileReceipt(ctx, req, 0)
	require.ErrorIs(t, err, state.ErrConflict)
}

func TestDecisionRefusesAnotherBodyOrAStaleReplay(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	pending := func(digest string) *state.Decision {
		return &state.Decision{RequestID: "one", Digest: []byte(digest)}
	}
	_, err := f.Messages.BeginDecision(ctx, pending("yes"))
	require.NoError(t, err)
	_, err = f.Messages.BeginDecision(ctx, pending("yes"))
	require.ErrorIs(t, err, state.ErrUnconfirmed)
	_, err = f.Messages.BeginDecision(ctx, pending("no"))
	require.ErrorIs(t, err, state.ErrConflict, "a different body under the same request id")

	require.NoError(t, f.Messages.FinishDecision(ctx, pending("yes"), false))
	_, err = f.Messages.BeginDecision(ctx, pending("yes"))
	require.ErrorIs(t, err, state.ErrConflict, "a stale decision can't be replayed")
}

func TestDecisionTakesItsAgentsTicketOnlyWhenItNamesNone(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	f.createAgent(t, "a1", "1")
	for _, tc := range []struct{ request, ticket, want string }{
		{"named", "9", "9"},
		{"unnamed", "", "1"},
	} {
		d := &state.Decision{RequestID: tc.request, Digest: []byte("x"), TicketID: tc.ticket, AgentID: "a1"}
		_, err := f.Messages.BeginDecision(ctx, d)
		require.NoError(t, err)
		assert.Equal(t, tc.want, d.TicketID)
	}
}

func TestFilesOfAMessageWithoutAny(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	f.createAgent(t, "a1", "1")
	id, _, err := f.Messages.QueueUserMessage(ctx, &state.UserMessage{RequestID: "one", Agent: "a1", Body: "hello"}, 0)
	require.NoError(t, err)
	refs, err := f.Messages.Files(ctx, id)
	require.NoError(t, err)
	assert.Empty(t, refs)
}
