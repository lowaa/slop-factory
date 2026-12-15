package agents

import (
	"context"
	"sync"
)

// pumpProgress numbers the conversation events the pumps have read, and
// tracks which have reached the machine, so a caller can wait for every
// event read so far without holding anything the pump needs: the pump
// writes the event's records and waits on the actor between the two, and a
// lock held across that would make every waiter queue behind the I/O, with
// no way to give up. Its mutex guards only the counters.
type pumpProgress struct {
	mu sync.Mutex
	// next is the number the next event read takes.
	next uint64
	// pending are the events read whose handling hasn't finished. There
	// is one per pump at most, and a replaced conversation's pump can
	// overlap its successor's, so it is a set rather than a high-water mark.
	pending map[uint64]struct{}
	// changed is closed and replaced as an event's handling finishes.
	changed chan struct{}
}

// read records an event a pump has read, returning its number for done.
func (p *pumpProgress) read() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pending == nil {
		p.pending = map[uint64]struct{}{}
	}
	n := p.next
	p.next++
	p.pending[n] = struct{}{}
	return n
}

// done records that event n has reached the machine, or was dropped before
// it.
func (p *pumpProgress) done(n uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.pending, n)
	if p.changed != nil {
		close(p.changed)
		p.changed = nil
	}
}

// wait returns once every event read before it was called is done, or
// with ctx's error once ctx is.
func (p *pumpProgress) wait(ctx context.Context) error {
	p.mu.Lock()
	upTo := p.next
	for {
		if !p.pendingBefore(upTo) {
			p.mu.Unlock()
			return nil
		}
		if p.changed == nil {
			p.changed = make(chan struct{})
		}
		changed := p.changed
		p.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
		p.mu.Lock()
	}
}

func (p *pumpProgress) pendingBefore(upTo uint64) bool {
	for n := range p.pending {
		if n < upTo {
			return true
		}
	}
	return false
}
