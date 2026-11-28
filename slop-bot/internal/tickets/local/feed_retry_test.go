package local_test

import (
	"context"
	"testing"
	"time"

	"github.com/lowaa/slop-factory/go-clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/ident"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets"
)

// A feed whose read of the log fails reads it again after its retry delay,
// on the system's clock, and goes on from where it was: nothing is skipped
// and nothing waits for a write to nudge it.
func TestTheFeedReadsAgainAfterAFailedRead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fake := clock.NewFake(t0)
	b := newBackend(t, &tickets.Config{})
	b.clock = fake
	s := b.open(t)
	_, err := s.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "waiting in the log"})
	require.NoError(t, err)

	// The read selects every column, but Start needs only seq.
	require.NoError(t, sqlitextest.Exec(t, s.DB(), `ALTER TABLE events RENAME COLUMN at TO at_gone`))
	require.NoError(t, s.Start(ctx, ""))
	// The follower has failed its read and is waiting to retry. The timeout
	// is a safety net for a follower that never arms one.
	armed := make(chan struct{})
	go func() {
		defer close(armed)
		fake.BlockUntil(1)
	}()
	select {
	case <-armed:
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the follower never armed a retry after a failed read")
	}
	require.NoError(t, sqlitextest.Exec(t, s.DB(), `ALTER TABLE events RENAME COLUMN at_gone TO at`))
	fake.Advance(time.Minute)

	got := take(t, s, 1)
	assert.Equal(t, tickets.EventCreated, got[0].Kind)
}
