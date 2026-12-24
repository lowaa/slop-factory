package state_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

func TestStartTimeoutsAreRecordedReplacedAndCleared(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	all, err := f.StartTimeouts.All(ctx)
	require.NoError(t, err)
	assert.Empty(t, all)

	first := &state.StartTimeout{Ticket: "7", Tries: 1, RetryAt: t0.Add(time.Minute), TicketVersion: "3"}
	require.NoError(t, f.StartTimeouts.Record(ctx, first))
	require.NoError(t, f.StartTimeouts.Record(ctx, &state.StartTimeout{Ticket: "8", Tries: 1, RetryAt: t0, TicketVersion: "1"}))
	second := &state.StartTimeout{Ticket: "7", Tries: 2, RetryAt: t0.Add(3 * time.Minute), TicketVersion: "4"}
	require.NoError(t, f.StartTimeouts.Record(ctx, second))

	all, err = f.StartTimeouts.All(ctx)
	require.NoError(t, err)
	require.Len(t, all, 2)
	got := all["7"]
	assert.Equal(t, 2, got.Tries)
	assert.True(t, second.RetryAt.Equal(got.RetryAt), "retry at %v, want %v", got.RetryAt, second.RetryAt)
	assert.Equal(t, "4", got.TicketVersion)

	require.NoError(t, f.StartTimeouts.Clear(ctx, "7"))
	require.NoError(t, f.StartTimeouts.Clear(ctx, "7"), "clearing nothing")
	all, err = f.StartTimeouts.All(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"8"}, keys(all))
}

func TestStartTimeoutStorageFailures(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newFixture(t)
	require.NoError(t, f.exec(t, "DROP TABLE start_timeouts"))
	require.Error(t, f.StartTimeouts.Record(ctx, &state.StartTimeout{Ticket: "7", Tries: 1, RetryAt: t0}))
	require.Error(t, f.StartTimeouts.Clear(ctx, "7"))
	_, err := f.StartTimeouts.All(ctx)
	require.Error(t, err)
}

func keys[V any](m map[ident.TicketID]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, string(k))
	}
	return out
}
