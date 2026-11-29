package agents

import (
	"context"
	"sync"
	"time"

	"github.com/lowaa/slop-factory/go-clock"
)

// queueWriter records the slot queue's changes in state.db off the
// slotScheduler's goroutine, one at a time and in the order they were made,
// so state.db's order is the queue's without a contended write holding up
// every request. The request that made a change waits for it to be written
// before replying (do), so its caller sees state.db as it left it.
type queueWriter struct {
	// ctx is every write's: cancelled flushGrace after close begins, so a
	// backlog on a contended state.db can't hold the drain up for ever.
	ctx    context.Context
	cancel context.CancelFunc
	clock  clock.Clock
	mu     sync.Mutex
	writes []queueWrite
	closed bool
	ready  chan struct{}
	done   chan struct{}
}

// queueWrite is one change and the channel closed once it is written.
type queueWrite struct {
	write   func(ctx context.Context)
	written chan struct{}
}

// storeWriteTimeout bounds one store write (a queue write, or storeWrite's):
// its own context, since Stop
// cancels the manager's and a queue place taken while the daemon drains must
// still be there when it starts again.
const storeWriteTimeout = 30 * time.Second

// flushGrace bounds what close waits for the writes still queued.
const flushGrace = ForceStopGrace

func newQueueWriter(clk clock.Clock) *queueWriter {
	ctx, cancel := context.WithCancel(context.Background())
	w := &queueWriter{ctx: ctx, cancel: cancel, clock: clk, ready: make(chan struct{}, 1), done: make(chan struct{})}
	go w.run()
	return w
}

// add queues write, returning the channel closed once it has run. A writer
// that has closed runs nothing more, and reports it written at once.
func (w *queueWriter) add(write func(ctx context.Context)) <-chan struct{} {
	written := make(chan struct{})
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		close(written)
		return written
	}
	w.writes = append(w.writes, queueWrite{write: write, written: written})
	select {
	case w.ready <- struct{}{}:
	default:
	}
	return written
}

func (w *queueWriter) run() {
	defer close(w.done)
	for range w.ready {
		for {
			w.mu.Lock()
			if len(w.writes) == 0 {
				closed := w.closed
				w.mu.Unlock()
				if closed {
					return
				}
				break
			}
			next := w.writes[0]
			w.writes = w.writes[1:]
			w.mu.Unlock()
			// On the injected clock, as the grace is.
			ctx, cancel := clock.WithDeadline(w.ctx, w.clock, w.clock.Now().Add(storeWriteTimeout))
			next.write(ctx)
			cancel()
			close(next.written)
		}
	}
}

// close writes what is queued, within flushGrace, then stops.
func (w *queueWriter) close() {
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		select {
		case w.ready <- struct{}{}:
		default:
		}
		go func() {
			select {
			case <-w.clock.After(flushGrace):
				w.cancel()
			case <-w.done:
			}
		}()
	}
	w.mu.Unlock()
	<-w.done
	w.cancel()
}
