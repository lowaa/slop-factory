package client

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/ticketing/api"
	pb "github.com/lowaa/slop-factory/ticketing/api/gen/sloptickets/v1"
	"github.com/lowaa/slop-factory/ticketing/internal/feedrun"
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
	c     *Client
	clock clock.Clock
	run   *feedrun.Runner
	// handled is the last event the consumer said it is done with. A feed
	// that reconnects resumes from the last it took, and says so apart.
	handled atomic.Pointer[tickets.Cursor]

	healthMu sync.Mutex
	health   tickets.FeedHealth
}

func newFeed(c *Client, clk clock.Clock) *feed {
	return &feed{c: c, clock: clk, run: feedrun.New()}
}

// Events implements tickets.TicketingSystem.
func (c *Client) Events() <-chan tickets.TicketEvent { return c.feed.run.Events }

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
	return f.run.Start(func(running context.Context) (func(), error) {
		f.handled.Store(&after)
		// ctx bounds the setup alone.
		opening, cancel := context.WithCancel(running)
		setup := context.AfterFunc(ctx, cancel)
		s, err := f.open(opening, after)
		if !setup() && err == nil {
			// ctx ended as the stream opened, and took it along.
			s.close()
			err = ctx.Err()
		}
		if err != nil {
			cancel()
			if ctx.Err() != nil || !errors.Is(err, tickets.ErrUnreachable) {
				return nil, err
			}
		}
		f.report(err)
		return func() {
			defer cancel()
			f.follow(running, s, after)
		}, nil
	})
}

// Stop implements tickets.TicketingSystem.
func (c *Client) Stop(ctx context.Context) error {
	if err := c.feed.run.Stop(ctx); err != nil {
		return fmt.Errorf("client: %w", err)
	}
	return nil
}

// follow hands on s's events, and those of the streams it opens after it. s
// is nil when the first didn't open.
func (f *feed) follow(ctx context.Context, s *stream, after tickets.Cursor) {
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
			f.handled.Store(new(tickets.Cursor))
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
		case f.run.Events <- *ev:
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
	in, err := f.c.rpc.FollowEvents(ctx, connect.NewRequest(&pb.FollowEventsRequest{After: string(after), Handled: string(*f.handled.Load())}))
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
