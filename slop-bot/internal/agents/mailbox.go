package agents

import "sync"

// mailbox is an actor's queue of commands: unbounded, so posting never
// waits on the actor (the scheduler posts to every agent without being held
// up by one), and in order, so commands run as they were posted.
type mailbox struct {
	mu     sync.Mutex
	queue  []func()
	closed bool
	// ready has a token while the queue has commands.
	ready chan struct{}
}

func newMailbox() *mailbox { return &mailbox{ready: make(chan struct{}, 1)} }

// post queues f, reporting false once the mailbox is closed.
func (b *mailbox) post(f func()) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return false
	}
	b.queue = append(b.queue, f)
	select {
	case b.ready <- struct{}{}:
	default:
	}
	return true
}

// take is every command queued, oldest first.
func (b *mailbox) take() []func() {
	b.mu.Lock()
	defer b.mu.Unlock()
	q := b.queue
	b.queue = nil
	return q
}

// close refuses every later post; what is still queued is dropped.
func (b *mailbox) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed, b.queue = true, nil
}
