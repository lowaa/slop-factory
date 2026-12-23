// Package ticketlock is a lock per ticket, for work on one ticket that
// must not interleave with other work on the same ticket.
package ticketlock

import (
	"context"
	"sync"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

// Locks is a lock per ticket. Waiting for one can be cancelled, and
// an entry is dropped once nothing holds or waits on it, so a long-lived
// daemon doesn't keep one for every ticket it has seen. The zero value is
// ready to use.
type Locks struct {
	mu    sync.Mutex
	locks map[ident.TicketID]*ticketLock
}

// ticketLock is a one-slot semaphore, full while held. refs counts its
// holder and waiters, and is guarded by Locks.mu.
type ticketLock struct {
	sem  chan struct{}
	refs int
}

// Lock takes ticket's lock, giving up when ctx is done. The caller must
// call the returned unlock exactly once.
func (l *Locks) Lock(ctx context.Context, ticket ident.TicketID) (unlock func(), err error) {
	t := l.ref(ticket)
	select {
	case t.sem <- struct{}{}:
		return func() {
			<-t.sem
			l.unref(ticket, t)
		}, nil
	case <-ctx.Done():
		l.unref(ticket, t)
		return nil, ctx.Err()
	}
}

// TryLock takes ticket's lock if nothing holds it, without waiting. ok is
// false when another caller holds it; the lock is left untouched then.
func (l *Locks) TryLock(ticket ident.TicketID) (unlock func(), ok bool) {
	t := l.ref(ticket)
	select {
	case t.sem <- struct{}{}:
		return func() {
			<-t.sem
			l.unref(ticket, t)
		}, true
	default:
		l.unref(ticket, t)
		return nil, false
	}
}

func (l *Locks) ref(ticket ident.TicketID) *ticketLock {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.locks == nil {
		l.locks = map[ident.TicketID]*ticketLock{}
	}
	t, ok := l.locks[ticket]
	if !ok {
		t = &ticketLock{sem: make(chan struct{}, 1)}
		l.locks[ticket] = t
	}
	t.refs++
	return t
}

func (l *Locks) unref(ticket ident.TicketID, t *ticketLock) {
	l.mu.Lock()
	defer l.mu.Unlock()
	t.refs--
	if t.refs == 0 {
		delete(l.locks, ticket)
	}
}

// Waiters is how many hold or wait on ticket's lock: a test's way to know
// a caller is queued behind another.
func (l *Locks) Waiters(ticket ident.TicketID) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if t, ok := l.locks[ticket]; ok {
		return t.refs
	}
	return 0
}
