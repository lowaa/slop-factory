package agents

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

// held is how many tickets have a lock held or waited on.
func (l *ticketLocks) held() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.locks)
}

// waiters is how many hold or wait on ticket's lock.
func (l *ticketLocks) waiters(ticket ident.TicketID) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if t, ok := l.locks[ticket]; ok {
		return t.refs
	}
	return 0
}

func TestATicketLockIsHeldByOneAtATime(t *testing.T) {
	t.Parallel()
	var l ticketLocks
	unlock, err := l.lock(context.Background(), "1")
	require.NoError(t, err)

	got := make(chan func())
	go func() {
		u, err := l.lock(context.Background(), "1")
		assert.NoError(t, err)
		got <- u
	}()
	// Waiting once it counts as a waiter: it can't take the lock until the
	// first lets go.
	for l.waiters("1") < 2 {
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
	var l ticketLocks
	u1, err := l.lock(context.Background(), "1")
	require.NoError(t, err)
	u2, err := l.lock(context.Background(), "2")
	require.NoError(t, err)
	assert.Equal(t, 2, l.held())
	u1()
	u2()
	assert.Zero(t, l.held())
}

func TestWaitingForATicketLockEndsWithTheContext(t *testing.T) {
	t.Parallel()
	var l ticketLocks
	unlock, err := l.lock(context.Background(), "1")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = l.lock(ctx, "1")
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 1, l.waiters("1"), "the waiter that gave up no longer counts")
	unlock()
	assert.Zero(t, l.held())
}
