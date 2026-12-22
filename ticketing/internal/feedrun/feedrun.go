// Package feedrun starts and stops a system's feed, by the rules every
// tickets.TicketingSystem has for it: it runs once, and stopping it, started
// or not, closes its events.
package feedrun

import (
	"context"
	"fmt"
	"sync"

	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Runner runs one feed.
type Runner struct {
	// Events is what the feed sends on. It is unbuffered: an event sent is
	// one the consumer has taken.
	Events chan tickets.TicketEvent

	mu      sync.Mutex
	started bool
	stopped bool
	cancel  context.CancelFunc
	// done is closed once the feed has exited and Events is closed.
	done chan struct{}
}

// New is a feed that hasn't started.
func New() *Runner {
	return &Runner{Events: make(chan tickets.TicketEvent), done: make(chan struct{})}
}

// Start runs the feed that begin returns until Stop. begin's error is
// Start's, and leaves the feed to be started again. The context they are
// given ends with Stop, and not with Start's caller.
func (r *Runner) Start(begin func(ctx context.Context) (run func(), err error)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped {
		return tickets.ErrStopped
	}
	if r.started {
		return tickets.ErrAlreadyStarted
	}
	ctx, cancel := context.WithCancel(context.Background())
	run, err := begin(ctx)
	if err != nil {
		cancel()
		return err
	}
	r.started, r.cancel = true, cancel
	go func() {
		defer close(r.done)
		defer close(r.Events)
		run()
	}()
	return nil
}

// Stop ends the feed and waits for it, but no longer than ctx.
func (r *Runner) Stop(ctx context.Context) error {
	r.mu.Lock()
	if !r.stopped {
		r.stopped = true
		if r.started {
			r.cancel()
		} else {
			close(r.Events)
			close(r.done)
		}
	}
	r.mu.Unlock()
	select {
	case <-r.done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("waiting for the feed to stop: %w", ctx.Err())
	}
}
