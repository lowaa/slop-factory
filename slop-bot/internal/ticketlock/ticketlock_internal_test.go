package ticketlock

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// held is how many tickets have a lock held or waited on.
func (l *Locks) held() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.locks)
}

func TestATicketLockIsHeldByOneAtATime(t *testing.T) {
	t.Parallel()
	var l Locks
	unlock, err := l.Lock(context.Background(), "1")
	require.NoError(t, err)

	got := make(chan func())
	go func() {
		u, err := l.Lock(context.Background(), "1")
		assert.NoError(t, err)
		got <- u
	}()
	// Waiting once it counts as a waiter: it can't take the lock until the
	// first lets go.
	for l.Waiters("1") < 2 {
		select {
		case <-got:
			t.Fatal("took a lock another held")
		default:
		}
	}
	unlock()
	(<-got)()
	assert.Zero(t, l.held(), "no entry left once nothing holds or waits on it")
}

func TestDifferentTicketsDontWaitOnEachOther(t *testing.T) {
	t.Parallel()
	var l Locks
	u1, err := l.Lock(context.Background(), "1")
	require.NoError(t, err)
	u2, err := l.Lock(context.Background(), "2")
	require.NoError(t, err)
	assert.Equal(t, 2, l.held())
	u1()
	u2()
	assert.Zero(t, l.held())
}

func TestWaitingForATicketLockEndsWithTheContext(t *testing.T) {
	t.Parallel()
	var l Locks
	unlock, err := l.Lock(context.Background(), "1")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = l.Lock(ctx, "1")
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 1, l.Waiters("1"), "the waiter that gave up no longer counts")
	unlock()
	assert.Zero(t, l.held())
}

func TestTryLockTakesOnlyAFreeTicketLock(t *testing.T) {
	t.Parallel()
	var l Locks
	unlock, ok := l.TryLock("1")
	require.True(t, ok)
	_, ok = l.TryLock("1")
	assert.False(t, ok)
	other, ok := l.TryLock("2")
	require.True(t, ok)
	unlock()
	other()
	assert.Zero(t, l.held())
}
