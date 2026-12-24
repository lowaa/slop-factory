package local_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/ticketing/tickets"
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
	// Each time the follower has failed its read, it is waiting to retry. The
	// timeout is a safety net for a follower that never arms one.
	failed := func() {
		armed := make(chan struct{})
		go func() {
			defer close(armed)
			fake.BlockUntil(1)
		}()
		select {
		case <-armed:
		case <-time.After(sqlitextest.WaitLimit):
			require.FailNow(t, "the follower never armed a retry after a failed read")
		}
	}
	failed()
	fake.Advance(time.Minute)
	failed()
	health := s.Health()
	require.Error(t, health.Err)
	assert.Equal(t, t0, health.Since, "since the first failure")
	require.NoError(t, sqlitextest.Exec(t, s.DB(), `ALTER TABLE events RENAME COLUMN at_gone TO at`))
	fake.Advance(time.Minute)

	got := take(t, s, 1)
	assert.Equal(t, tickets.EventCreated, got[0].Kind)
}

// A Stop whose own context ends before the follower has exited gives up
// waiting and says why, and the feed still stops once the follower is free.
// The follower is held in its offer hook, so the Stop's context is the only
// thing that can end the wait.
func TestStopGivesUpWhenItsContextEndsBeforeTheFeedHasStopped(t *testing.T) {
	t.Parallel()
	b := newBackend(t, &tickets.Config{})
	s := b.open(t)
	ctx := context.Background()
	_, err := s.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "held in the offer"})
	require.NoError(t, err)
	offering, release := make(chan struct{}), make(chan struct{})
	// Runs before the System's Close, so a failed assertion below can't
	// leave the follower held.
	releaseOnce := sync.OnceFunc(func() { close(release) })
	t.Cleanup(releaseOnce)
	local.SetOnOffer(s, func(int64) {
		close(offering)
		<-release
	})
	require.NoError(t, s.Start(ctx, ""))
	// A safety net, never a synchronisation.
	select {
	case <-offering:
	case <-time.After(sqlitextest.WaitLimit):
		require.FailNow(t, "the follower never offered the event")
	}

	expired, cancel := context.WithCancel(ctx)
	cancel()
	err = s.Stop(expired)
	require.ErrorIs(t, err, context.Canceled)
	assert.ErrorContains(t, err, "local: waiting for the feed to stop")

	releaseOnce()
	require.NoError(t, s.Stop(ctx))
}
