package agents

import "sync"

// queueWriter records the slot queue's changes in state.db off the
// slotScheduler's goroutine, one at a time and in the order they were made,
// so state.db's order is the queue's without a contended write holding up
// every request. The request that made a change waits for it to be written
// before replying (do), so its caller sees state.db as it left it.
type queueWriter struct {
	mu     sync.Mutex
	writes []queueWrite
	closed bool
	ready  chan struct{}
	done   chan struct{}
}

// queueWrite is one change and the channel closed once it is written.
type queueWrite struct {
	write   func()
	written chan struct{}
}

func newQueueWriter() *queueWriter {
	w := &queueWriter{ready: make(chan struct{}, 1), done: make(chan struct{})}
	go w.run()
	return w
}

// add queues write, returning the channel closed once it has run. A writer
// that has closed runs nothing more, and reports it written at once.
func (w *queueWriter) add(write func()) <-chan struct{} {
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
			next.write()
			close(next.written)
		}
	}
}

// close writes what is queued, then stops.
func (w *queueWriter) close() {
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		select {
		case w.ready <- struct{}{}:
		default:
		}
	}
	w.mu.Unlock()
	<-w.done
}
