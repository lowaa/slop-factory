package memory

import (
	"context"
	"fmt"
	"strconv"

	"github.com/lowaa/slop-factory/ticketing/internal/feedrun"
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
var _ tickets.LocalMode = (*System)(nil)

// LocalMode reports that this is one host's own store, called directly.
func (*System) LocalMode() bool { return true }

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
	run   *feedrun.Runner
}

func newFeed(s *Store) *feed { return &feed{store: s, run: feedrun.New()} }

// Events implements tickets.TicketingSystem.
func (s *System) Events() <-chan tickets.TicketEvent { return s.feed.run.Events }

// Health implements tickets.TicketingSystem. Nothing here can fail to read
// the log.
func (s *System) Health() tickets.FeedHealth { return tickets.FeedHealth{} }

// Start implements tickets.TicketingSystem.
func (s *System) Start(_ context.Context, after tickets.Cursor) error {
	return s.feed.run.Start(func(ctx context.Context) (func(), error) {
		pos, err := s.position(after)
		return func() { s.feed.follow(ctx, pos) }, err
	})
}

// Stop implements tickets.TicketingSystem.
func (s *System) Stop(ctx context.Context) error {
	if err := s.feed.run.Stop(ctx); err != nil {
		return fmt.Errorf("memory: %w", err)
	}
	return nil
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

func (f *feed) follow(ctx context.Context, pos int) {
	for {
		batch, wake := f.store.eventsAfter(pos, feedBatch)
		for _, ev := range batch {
			select {
			case f.run.Events <- ev:
				pos++
			case <-ctx.Done():
				return
			}
		}
		if len(batch) == feedBatch {
			continue
		}
		select {
		case <-wake:
		case <-ctx.Done():
			return
		}
	}
}
