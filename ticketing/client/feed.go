package client

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/ticketing/api"
	pb "github.com/lowaa/slop-factory/ticketing/api/gen/sloptickets/v1"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const (
	// The wait before a lost feed is opened again doubles from one to the
	// other while the server stays away.
	retryFirst = 250 * time.Millisecond
	retryMost  = 15 * time.Second
	// silences is how many of the server's heartbeats may be missed before
	// the connection counts as lost.
	silences = 3
)

// errSilent is a feed whose connection went without a word.
var errSilent = errors.New("client: the feed went silent")

// feed keeps a stream of the server's events open, and hands them on one at
// a time, blocking on the consumer (see tickets.TicketingSystem).
type feed struct {
	c      *Client
	clock  clock.Clock
	events chan tickets.TicketEvent

	mu      sync.Mutex
	started bool
	stopped bool
	cancel  context.CancelFunc
	done    chan struct{}

	healthMu sync.Mutex
	health   tickets.FeedHealth
}

func newFeed(c *Client, clk clock.Clock) *feed {
	return &feed{c: c, clock: clk, events: make(chan tickets.TicketEvent), done: make(chan struct{})}
}

// Events implements tickets.TicketingSystem.
func (c *Client) Events() <-chan tickets.TicketEvent { return c.feed.events }

// Health implements tickets.TicketingSystem.
func (c *Client) Health() tickets.FeedHealth {
	c.feed.healthMu.Lock()
	defer c.feed.healthMu.Unlock()
	return c.feed.health
}

func (f *feed) report(err error) {
	f.healthMu.Lock()
	defer f.healthMu.Unlock()
	switch {
	case err == nil:
		f.health = tickets.FeedHealth{}
	case f.health.Err == nil:
		f.health = tickets.FeedHealth{Err: err, Since: f.clock.Now()}
	default:
		f.health.Err = err
	}
}

// Start implements tickets.TicketingSystem. With the server away it starts
// all the same: Health says so, and the feed begins once the server is
// back. A cursor refused only then has nobody left to tell, so the feed
// replays from the start, which its consumer must allow for anyway.
func (c *Client) Start(ctx context.Context, after tickets.Cursor) error {
	f := c.feed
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
	setup := context.AfterFunc(ctx, cancel)
	s, err := f.open(runCtx, after)
	if !setup() && err == nil {
		// ctx ended as the stream opened, and took it along.
		s.close()
		err = ctx.Err()
	}
	if err != nil && (ctx.Err() != nil || !errors.Is(err, tickets.ErrUnreachable)) {
		cancel()
		return err
	}
	f.report(err)
	f.started, f.cancel = true, cancel
	go f.follow(runCtx, s, after)
	return nil
}

// Stop implements tickets.TicketingSystem.
func (c *Client) Stop(ctx context.Context) error {
	f := c.feed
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
		return fmt.Errorf("client: waiting for the feed to stop: %w", ctx.Err())
	}
}

// follow hands on s's events, and those of the streams it opens after it. s
// is nil when the first didn't open.
func (f *feed) follow(ctx context.Context, s *stream, after tickets.Cursor) {
	defer close(f.done)
	defer close(f.events)
	wait := retryFirst
	for {
		if s != nil {
			wait = retryFirst
			err := f.drain(ctx, s, &after)
			s.close()
			if ctx.Err() != nil {
				return
			}
			f.report(err)
			f.c.log.WarnContext(ctx, "client: lost the ticket feed; opening it again", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-f.clock.After(wait):
		}
		wait = min(2*wait, retryMost)
		var err error
		s, err = f.open(ctx, after)
		switch {
		case ctx.Err() != nil:
			if s != nil {
				s.close()
			}
			return
		case errors.Is(err, tickets.ErrInvalidCursor):
			f.c.log.WarnContext(ctx, "client: the server doesn't know the feed's cursor; replaying from the start", "cursor", after)
			after = ""
		}
		f.report(err)
	}
}

// drain hands on s's events until it ends, keeping after at the last one
// the consumer took.
func (f *feed) drain(ctx context.Context, s *stream, after *tickets.Cursor) error {
	for {
		m, err := s.next()
		if err != nil {
			return err
		}
		if m.GetEvent() == nil {
			continue
		}
		ev := api.DecodeEvent(m.GetEvent())
		select {
		case f.events <- *ev:
			*after = ev.Cursor
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// stream is one connection's feed.
type stream struct {
	in     *connect.ServerStreamForClient[pb.FollowEventsResponse]
	cancel context.CancelCauseFunc
	ctx    context.Context
	clock  clock.Clock
	// silence is how long the server may say nothing.
	silence time.Duration
}

// open returns once the server has accepted the cursor.
func (f *feed) open(ctx context.Context, after tickets.Cursor) (*stream, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	in, err := f.c.rpc.FollowEvents(ctx, connect.NewRequest(&pb.FollowEventsRequest{After: string(after)}))
	if err != nil {
		cancel(nil)
		return nil, failed(err, false)
	}
	s := &stream{in: in, cancel: cancel, ctx: ctx, clock: f.clock, silence: answerTimeout}
	first, err := s.next()
	if err != nil {
		s.close()
		return nil, err
	}
	if every := first.GetHeartbeat().GetEverySeconds(); every > 0 {
		s.silence = silences * time.Duration(every) * time.Second
	}
	return s, nil
}

// next waits for a message, but no longer than the server's heartbeats
// allow: a connection that died without a word would otherwise look like a
// quiet feed for ever.
func (s *stream) next() (*pb.FollowEventsResponse, error) {
	received := make(chan struct{})
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		silence := s.clock.NewTicker(s.silence)
		defer silence.Stop()
		select {
		case <-received:
		case <-silence.C():
			s.cancel(errSilent)
		}
	}()
	ok := s.in.Receive()
	close(received)
	<-watched
	if ok {
		return s.in.Msg(), nil
	}
	if cause := context.Cause(s.ctx); errors.Is(cause, errSilent) {
		return nil, fmt.Errorf("%w: %w", tickets.ErrUnreachable, errSilent)
	}
	err := s.in.Err()
	if err == nil {
		return nil, fmt.Errorf("%w: the server ended the feed", tickets.ErrUnreachable)
	}
	return nil, failed(err, false)
}

func (s *stream) close() {
	s.cancel(nil)
	_ = s.in.Close()
}
