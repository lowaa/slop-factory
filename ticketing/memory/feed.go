package memory

import (
	"context"
	"fmt"
	"strconv"
	"sync"

	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// feedBatch bounds what the follower holds in memory however far behind
// the consumer is: the rest stays in the log.
const feedBatch = 256

// System is a TicketingSystem over a Store: the store's methods, and a feed
// of its own. Stop it when done.
type System struct {
	*Store
	feed *feed
}

var _ tickets.TicketingSystem = (*System)(nil)

// Open returns a new System over the store, which sees the tickets and the
// log every other System over it does, as a restarted daemon sees what the
// last one left.
func (s *Store) Open() *System {
	return &System{Store: s, feed: newFeed(s)}
}

// feed follows the store's log and sends each event on events, blocking on
// the consumer (see tickets.TicketingSystem for why it blocks).
type feed struct {
	store *Store
	// events is unbuffered, so the follower's position is exactly what the
	// consumer has taken.
	events chan tickets.TicketEvent

	mu      sync.Mutex
	started bool
	stopped bool
	stop    chan struct{}
	// done is closed once the follower has exited and closed events.
	done chan struct{}
}

func newFeed(s *Store) *feed {
	return &feed{store: s, events: make(chan tickets.TicketEvent), stop: make(chan struct{}), done: make(chan struct{})}
}

// Events implements tickets.TicketingSystem.
func (s *System) Events() <-chan tickets.TicketEvent { return s.feed.events }

// Health implements tickets.TicketingSystem. Nothing here can fail to read
// the log.
func (s *System) Health() tickets.FeedHealth { return tickets.FeedHealth{} }

// Start implements tickets.TicketingSystem.
func (s *System) Start(_ context.Context, after tickets.Cursor) error {
	f := s.feed
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopped {
		return tickets.ErrStopped
	}
	if f.started {
		return tickets.ErrAlreadyStarted
	}
	pos, err := f.store.position(after)
	if err != nil {
		return err
	}
	f.started = true
	go f.follow(pos)
	return nil
}

// Stop implements tickets.TicketingSystem.
func (s *System) Stop(ctx context.Context) error {
	f := s.feed
	f.mu.Lock()
	if !f.stopped {
		f.stopped = true
		close(f.stop)
		if !f.started {
			close(f.events)
			close(f.done)
		}
	}
	f.mu.Unlock()
	select {
	case <-f.done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("memory: waiting for the feed to stop: %w", ctx.Err())
	}
}

// position is the log position a cursor names, and refuses one that isn't
// a position this log has reached: it came from another store, and
// following it would silently skip that many events here.
func (s *Store) position(c tickets.Cursor) (int, error) {
	if c == "" {
		return 0, nil
	}
	p, err := strconv.Atoi(string(c))
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err != nil || p < 0 || strconv.Itoa(p) != string(c) || p > len(s.log) {
		return 0, fmt.Errorf("%w: %q", tickets.ErrInvalidCursor, c)
	}
	return p, nil
}

// eventsAfter is up to max events after position pos, and the channel the
// next write to the log closes.
func (s *Store) eventsAfter(pos, max int) ([]tickets.TicketEvent, <-chan struct{}) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	end := min(len(s.log), pos+max)
	return append([]tickets.TicketEvent(nil), s.log[pos:end]...), s.wake
}

func (f *feed) follow(pos int) {
	defer close(f.done)
	defer close(f.events)
	for {
		batch, wake := f.store.eventsAfter(pos, feedBatch)
		for _, ev := range batch {
			select {
			case f.events <- ev:
				pos++
			case <-f.stop:
				return
			}
		}
		if len(batch) == feedBatch {
			continue
		}
		select {
		case <-wake:
		case <-f.stop:
			return
		}
	}
}
