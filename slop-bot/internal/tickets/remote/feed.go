package remote

import (
	"context"
	"crypto/rand"
	"errors"

	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func newID() string { return rand.Text() }

// Events implements tickets.TicketingSystem.
func (s *System) Events() <-chan tickets.TicketEvent { return s.c.Events() }

// Health implements tickets.TicketingSystem.
func (s *System) Health() tickets.FeedHealth {
	s.mu.Lock()
	h := s.feed
	s.mu.Unlock()
	if !h.Healthy() {
		return h
	}
	return s.c.Health()
}

// Start implements tickets.TicketingSystem. The client starts by itself with
// the server away, but not with a token the server refuses: that is tried
// again too, since the user may put it right while the daemon runs.
func (s *System) Start(ctx context.Context, after tickets.Cursor) error {
	if err := s.begin(); err != nil {
		return err
	}
	err := s.start(ctx, after)
	if !errors.Is(err, tickets.ErrUnreachable) {
		s.mu.Lock()
		s.begun = err == nil
		s.mu.Unlock()
		return err
	}
	s.report(err)
	s.starting.Go(func() { s.keepStarting(after) })
	return nil
}

// begin refuses a second start: the client hears of the first only once the
// server is back.
func (s *System) begin() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.stopped.Err() != nil:
		return tickets.ErrStopped
	case s.begun:
		return tickets.ErrAlreadyStarted
	}
	s.begun = true
	return nil
}

func (s *System) start(ctx context.Context, after tickets.Cursor) error {
	if err := s.Check(ctx); err != nil {
		return err
	}
	return classify(s.c.Start(ctx, after), false)
}

func (s *System) keepStarting(after tickets.Cursor) {
	for {
		select {
		case <-s.stopped.Done():
			return
		case <-s.o.Clock.After(feedRetry):
		}
		err := s.start(s.stopped, after)
		if errors.Is(err, tickets.ErrInvalidCursor) {
			s.o.Logger.Warn("remote: the server doesn't know the feed's cursor; replaying from the start", "cursor", after)
			after = ""
			err = s.start(s.stopped, after)
		}
		s.report(err)
		if err == nil || errors.Is(err, tickets.ErrStopped) {
			return
		}
	}
}

func (s *System) report(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case err == nil:
		s.feed = tickets.FeedHealth{}
	case s.feed.Err == nil:
		s.feed = tickets.FeedHealth{Err: err, Since: s.o.Clock.Now()}
	default:
		s.feed.Err = err
	}
}

// Stop implements tickets.TicketingSystem.
func (s *System) Stop(ctx context.Context) error {
	s.stop()
	err := s.c.Stop(ctx)
	s.starting.Wait()
	return err
}
