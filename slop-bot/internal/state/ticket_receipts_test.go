package state_test

import (
	"context"
	"testing"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTicketReceiptStorageFailures(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	hash := []byte("example")
	for _, tc := range []struct{ name, sql string }{
		{"read", "DROP TABLE ticket_receipts"},
		{"reserve", "CREATE TRIGGER refuse BEFORE INSERT ON ticket_receipts BEGIN SELECT RAISE(ABORT, 'refused'); END"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			require.NoError(t, f.exec(t, tc.sql))
			_, err := f.Receipts.Once(ctx, "request", hash, func() (string, error) {
				t.Fatal("ticket backend reached without a reservation")
				return "", nil
			})
			require.Error(t, err)
		})
	}
}

func TestTicketReceiptLostAfterCreation(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	hash := []byte("example")
	require.NoError(t, f.exec(t, "CREATE TRIGGER refuse BEFORE UPDATE ON ticket_receipts BEGIN SELECT RAISE(ABORT, 'refused'); END"))
	calls := 0
	write := func() (string, error) {
		calls++
		// A second caller arriving before this one returns can give up
		// without disturbing the original reservation.
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		_, err := f.Receipts.Once(cancelled, "request", hash, nil)
		require.ErrorIs(t, err, context.Canceled)
		return "42", nil
	}
	_, err := f.Receipts.Once(ctx, "request", hash, write)
	require.ErrorContains(t, err, "refused")
	require.NoError(t, f.exec(t, "DROP TRIGGER refuse"))
	_, err = f.Receipts.Once(ctx, "request", hash, write)
	require.ErrorIs(t, err, state.ErrUnconfirmed)
	assert.Equal(t, 1, calls)
}

func TestTicketKeysCannotBeReusedForInboxActions(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	f.askers(t, "a1")
	digest := []byte("input")
	_, err := f.Receipts.Once(ctx, "ticket", digest, func() (string, error) { return "7", nil })
	require.NoError(t, err)
	msg := &state.UserMessage{RequestID: "ticket", Agent: "a1", Body: "start"}
	_, _, err = f.Messages.QueueUserMessage(ctx, msg, 0)
	require.ErrorIs(t, err, state.ErrConflict)
	decision := &state.Decision{RequestID: "ticket", Digest: digest, AgentID: "a1"}
	_, err = f.Messages.BeginDecision(ctx, decision)
	require.ErrorIs(t, err, state.ErrConflict)

	msg.RequestID = "message"
	_, _, err = f.Messages.QueueUserMessage(ctx, msg, 0)
	require.NoError(t, err)
	decision.RequestID = "decision"
	_, err = f.Messages.BeginDecision(ctx, decision)
	require.NoError(t, err)
	for _, key := range []string{msg.RequestID, decision.RequestID} {
		_, err = f.Receipts.Once(ctx, key, digest, func() (string, error) {
			t.Fatal("inbox key reached the ticket backend")
			return "", nil
		})
		require.ErrorIs(t, err, state.ErrConflict)
	}
}
