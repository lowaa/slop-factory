package local

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// feedBatch bounds what the follower holds in memory however far behind
// the consumer is: the rest stays in the events table.
const feedBatch = 256

// feedRetry is how long the follower waits to read the log again after a
// failed read, if no write wakes it first.
const feedRetry = time.Second

// feed follows the events table and sends each row on events, blocking on
// the consumer (see tickets.TicketingSystem for why it blocks).
type feed struct {
	s      *System
	events chan tickets.TicketEvent

	mu      sync.Mutex
	started bool
	stopped bool
	cancel  context.CancelFunc
	// done is closed once the follower has exited and closed events.
	done chan struct{}
	// offering is the seq of the event being offered to the consumer, or
	// one past the cursor the feed started from: every event before it has
	// been taken (the channel is unbuffered), so PruneFeed keeps it and
	// everything after.
	offering atomic.Int64
	// onOffer, set only by tests before Start, runs once offering is set,
	// before the send.
	onOffer func(seq int64)

	healthMu sync.Mutex
	health   tickets.FeedHealth
	// onRead, set only by tests before Start, runs after each read of the
	// log has been recorded in health.
	onRead func(err error)
}

// Health implements tickets.TicketingSystem.
func (s *System) Health() tickets.FeedHealth {
	f := s.feed
	f.healthMu.Lock()
	defer f.healthMu.Unlock()
	return f.health
}

// read records how the follower's last read of the log went.
func (f *feed) read(err error) {
	f.healthMu.Lock()
	defer f.healthMu.Unlock()
	switch {
	case err == nil:
		f.health = tickets.FeedHealth{}
	case f.health.Err == nil:
		f.health = tickets.FeedHealth{Err: err, Since: f.s.clock.Now()}
	default:
		f.health.Err = err
	}
}

func newFeed(s *System) *feed {
	// Unbuffered: the follower's position is exactly what the consumer has
	// taken, which keeps "blocked on the consumer" literal.
	return &feed{s: s, events: make(chan tickets.TicketEvent), done: make(chan struct{})}
}

// Events implements tickets.TicketingSystem.
func (s *System) Events() <-chan tickets.TicketEvent { return s.feed.events }

// Start implements tickets.TicketingSystem.
func (s *System) Start(ctx context.Context, after tickets.Cursor) error {
	seq, err := decodeCursor(after)
	if err != nil {
		return err
	}
	// A cursor past the end came from another database. Following it would
	// silently skip that many events here.
	last, err := feedEnd(ctx, s.db.Reader())
	if err != nil {
		return err
	}
	if seq > last {
		return fmt.Errorf("%w: %s is past this feed's end", tickets.ErrInvalidCursor, after)
	}
	f := s.feed
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopped {
		return tickets.ErrStopped
	}
	if f.started {
		return tickets.ErrAlreadyStarted
	}
	// Not Start's ctx: that bounds the setup, and the feed runs until Stop.
	runCtx, cancel := context.WithCancel(context.Background())
	f.started, f.cancel = true, cancel
	f.offering.Store(seq + 1)
	go f.follow(runCtx, seq)
	return nil
}

// feedEnd is the seq of the last event ever recorded, pruned or not.
func feedEnd(ctx context.Context, q sqlitex.Q) (int64, error) {
	var last int64
	if err := q.NewRaw("SELECT coalesce(max(seq), 0) FROM sqlite_sequence WHERE name='events'").Scan(ctx, &last); err != nil {
		return 0, fmt.Errorf("local: reading the feed's end: %w", err)
	}
	return last, nil
}

// Stop implements tickets.TicketingSystem.
func (s *System) Stop(ctx context.Context) error {
	f := s.feed
	f.mu.Lock()
	if !f.stopped {
		f.stopped = true
		if f.started {
			f.cancel()
		} else {
			close(f.events)
			close(f.done)
		}
	}
	f.mu.Unlock()
	select {
	case <-f.done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("local: waiting for the feed to stop: %w", ctx.Err())
	}
}

func (f *feed) follow(ctx context.Context, after int64) {
	defer close(f.done)
	defer close(f.events)
	for {
		// Taken before the read, so a write committing after the read
		// still wakes this loop.
		wake := f.s.wake.Wait()
		batch, err := f.s.eventsAfter(ctx, after)
		if ctx.Err() != nil {
			return
		}
		f.read(err)
		if f.onRead != nil {
			f.onRead(err)
		}
		var retry <-chan time.Time
		if err != nil {
			f.s.log.ErrorContext(ctx, "reading the ticket feed", "after", after, "err", err)
			retry = f.s.clock.After(feedRetry)
		}
		for i := range batch {
			f.offering.Store(batch[i].Seq)
			if f.onOffer != nil {
				f.onOffer(batch[i].Seq)
			}
			select {
			case f.events <- batch[i].toEvent(f.s):
				after = batch[i].Seq
			case <-ctx.Done():
				return
			}
		}
		if len(batch) == feedBatch {
			continue
		}
		select {
		case <-wake:
		case <-retry:
		case <-ctx.Done():
			return
		}
	}
}

func (s *System) eventsAfter(ctx context.Context, after int64) ([]eventRow, error) {
	var rows []eventRow
	err := s.db.Reader().NewSelect().Model(&rows).Where("seq > ?", after).Order("seq").Limit(feedBatch).Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("local: reading events after %d: %w", after, err)
	}
	return rows, nil
}

// pruneChunk is how many feed events one of PruneFeed's transactions
// deletes, so the writes queued behind it wait milliseconds.
const pruneChunk = 500

// PruneFeed deletes the feed's events from before before, and returns how
// many it deleted. It keeps every event after handled, the cursor the
// consumer has stored as handled, so a restart that resumes from it misses
// nothing, however far behind the consumer is or however long it took to
// store it. It also keeps what the feed hasn't yet handed over (nothing is
// handed over before Start: a stored cursor from some other database must
// not prune this one), and the newest event, the feed's end that Start
// checks a cursor against.
func (s *System) PruneFeed(ctx context.Context, before time.Time, handled tickets.Cursor) (int64, error) {
	stored, err := decodeCursor(handled)
	if err != nil {
		return 0, err
	}
	return s.pruneEvents(ctx, before, "?", min(stored, s.feed.offering.Load()-1))
}

// pruneEvents deletes events from before before, up to and including the seq
// that the SQL expression upTo gives, but never the newest. upTo is judged
// in each chunk's own transaction.
func (s *System) pruneEvents(ctx context.Context, before time.Time, upTo string, args ...any) (int64, error) {
	var total int64
	for {
		var n int64
		err := s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
			res, err := tx.NewRaw(`DELETE FROM events WHERE seq IN (
					SELECT seq FROM events WHERE at < ? AND seq <= `+upTo+` AND seq < (SELECT max(seq) FROM events)
					ORDER BY seq LIMIT ?)`, slices.Concat([]any{sqlitex.Nanos.Encode(before)}, args, []any{s.pruneChunk})...).Exec(ctx)
			if err != nil {
				return err
			}
			n, err = res.RowsAffected()
			return err
		})
		if err != nil {
			return total, fmt.Errorf("local: pruning the feed: %w", err)
		}
		total += n
		if n < int64(s.pruneChunk) {
			return total, nil
		}
	}
}
