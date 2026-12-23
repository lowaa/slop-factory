package client_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/api"
	pb "github.com/lowaa/slop-factory/ticketing/api/gen/sloptickets/v1"
	"github.com/lowaa/slop-factory/ticketing/client"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// conn is a feed the client opened, for the test to serve by hand.
type conn struct {
	after, handled string
	send           chan *pb.FollowEventsResponse
	end            chan error
	// gone is closed when the client hangs up.
	gone <-chan struct{}
}

func (c *conn) hello() {
	c.send <- &pb.FollowEventsResponse{Message: &pb.FollowEventsResponse_Heartbeat{Heartbeat: &pb.Heartbeat{EverySeconds: 10}}}
}

func (c *conn) event(cursor string) {
	c.send <- &pb.FollowEventsResponse{Message: &pb.FollowEventsResponse_Event{Event: &pb.Event{Cursor: cursor, Kind: "created"}}}
}

type byHand struct {
	pb.UnimplementedTicketingServiceHandler
	conns chan *conn
}

func (*byHand) AckEvents(context.Context, *pb.AckEventsRequest) (*pb.AckEventsResponse, error) {
	return &pb.AckEventsResponse{}, nil
}

func (b *byHand) FollowEvents(ctx context.Context, r *pb.FollowEventsRequest, out pb.TicketingServiceFollowEventsServerStream) error {
	c := &conn{after: r.After, handled: r.Handled, send: make(chan *pb.FollowEventsResponse), end: make(chan error), gone: ctx.Done()}
	b.conns <- c
	for {
		select {
		case m := <-c.send:
			if err := out.Send(m); err != nil {
				return err
			}
		case err := <-c.end:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func byHandServer(t *testing.T) (*byHand, string) {
	t.Helper()
	b := &byHand{conns: make(chan *conn)}
	mux := http.NewServeMux()
	server := connect.NewServer()
	pb.RegisterTicketingServiceHandler(server, b)
	connecthttp.Mount(mux, server)
	s := httptest.NewServer(mux)
	t.Cleanup(func() {
		s.CloseClientConnections()
		s.Close()
	})
	return b, s.URL
}

// started is a client whose feed is open, from the cursor after, and its
// server's end.
func started(t *testing.T, after tickets.Cursor) (*feedRig, *conn) {
	t.Helper()
	b, url := byHandServer(t)
	fake := &retryClock{Fake: clock.NewFake(time.Now()), waiting: make(chan struct{}, 9)}
	r := &feedRig{byHand: b, clock: fake, sys: newClient(t, url, fake)}
	done := make(chan error, 1)
	go func() { done <- r.sys.Start(context.Background(), after) }()
	c := <-b.conns
	assert.Equal(t, string(after), c.after)
	c.hello()
	require.NoError(t, <-done)
	require.NoError(t, r.sys.Health().Err)
	return r, c
}

type feedRig struct {
	*byHand
	clock *retryClock
	sys   tickets.TicketingSystem
}

// retryClock says when the client waits before trying again, which it does
// with After: the watch for silence is a ticker.
type retryClock struct {
	*clock.Fake
	waiting chan struct{}
}

func (c *retryClock) After(d time.Duration) <-chan time.Time {
	defer func() { c.waiting <- struct{}{} }()
	return c.Fake.After(d)
}

// reopened lets the wait before the next attempt pass, and is that attempt.
func (r *feedRig) reopened() *conn {
	<-r.clock.waiting
	r.clock.Advance(time.Minute)
	return <-r.conns
}

func TestAFeedResumesAfterTheLastEventTaken(t *testing.T) {
	t.Parallel()
	r, c := started(t, "3")
	go func() {
		c.hello() // a quiet feed's sign of life is not an event
		c.event("4")
	}()
	assert.Equal(t, tickets.Cursor("4"), (<-r.sys.Events()).Cursor)
	c.end <- nil // as a server that stops
	next := r.reopened()
	assert.Equal(t, "4", next.after)
	assert.Equal(t, "3", next.handled, "4 was taken, and is the consumer's to call handled")
	health := r.sys.Health()
	require.ErrorIs(t, health.Err, tickets.ErrUnreachable)
	go func() {
		next.hello()
		next.event("5")
	}()
	assert.Equal(t, tickets.Cursor("5"), (<-r.sys.Events()).Cursor)
	require.NoError(t, r.sys.Health().Err)
	require.NoError(t, r.sys.(*client.Client).Handled(t.Context(), "4"))
	next.end <- nil
	next = r.reopened()
	assert.Equal(t, "5", next.after)
	assert.Equal(t, "4", next.handled)
}

// A cursor from before a restore names nothing any more.
func TestAFeedWhoseCursorIsGoneReplays(t *testing.T) {
	t.Parallel()
	r, c := started(t, "3")
	c.end <- nil
	c = r.reopened()
	c.end <- api.Refuse(tickets.ErrInvalidCursor, "ref")
	c = r.reopened()
	assert.Empty(t, c.after)
	assert.Empty(t, c.handled)
	go func() {
		c.hello()
		c.event("1")
	}()
	<-r.sys.Events()
	c.end <- nil
	c = r.reopened()
	assert.Equal(t, "1", c.after)
	assert.Empty(t, c.handled, "nor does it follow what is taken since")
}

func TestStartRefusesACursorTheServerDoes(t *testing.T) {
	t.Parallel()
	b, url := byHandServer(t)
	sys := newClient(t, url, clock.Real{})
	go func() { (<-b.conns).end <- api.Refuse(tickets.ErrInvalidCursor, "ref") }()
	require.ErrorIs(t, sys.Start(t.Context(), "junk"), tickets.ErrInvalidCursor)
	go func() { (<-b.conns).hello() }()
	require.NoError(t, sys.Start(t.Context(), ""), "it may be started properly after that")
	require.ErrorIs(t, sys.Start(t.Context(), ""), tickets.ErrAlreadyStarted)
}

func TestStartWithTheServerAway(t *testing.T) {
	t.Parallel()
	b, url := byHandServer(t)
	fake := &retryClock{Fake: clock.NewFake(time.Now()), waiting: make(chan struct{}, 9)}
	r := &feedRig{byHand: b, clock: fake, sys: newClient(t, url, fake)}
	go func() { (<-b.conns).end <- nil }()
	require.NoError(t, r.sys.Start(t.Context(), "3"))
	health := r.sys.Health()
	require.ErrorIs(t, health.Err, tickets.ErrUnreachable)
	assert.Equal(t, fake.Now(), health.Since)
	r.reopened().end <- nil
	c := r.reopened()
	assert.Equal(t, "3", c.after)
	assert.Equal(t, health.Since, r.sys.Health().Since, "away since the first time")
	go func() {
		c.hello()
		c.event("4")
	}()
	assert.Equal(t, tickets.Cursor("4"), (<-r.sys.Events()).Cursor)
	require.NoError(t, r.sys.Health().Err)
}

func TestStartGivesUpWithItsContext(t *testing.T) {
	t.Parallel()
	b, url := byHandServer(t)
	sys := newClient(t, url, clock.Real{})
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		<-b.conns
		cancel()
	}()
	require.Error(t, sys.Start(ctx, ""))
	go func() { (<-b.conns).hello() }()
	require.NoError(t, sys.Start(t.Context(), ""))
}

// A connection that dies without a word is noticed by its silence.
func TestASilentFeedIsOpenedAgain(t *testing.T) {
	t.Parallel()
	r, c := started(t, "")
	r.clock.BlockUntil(1)
	r.clock.Advance(29 * time.Second)
	select {
	case <-c.gone:
		t.Fatal("hung up within three heartbeats")
	default:
	}
	r.clock.Advance(time.Second)
	<-c.gone
	next := r.reopened()
	require.ErrorContains(t, r.sys.Health().Err, "went silent")
	next.hello()
}

func TestStop(t *testing.T) {
	t.Parallel()
	t.Run("a feed that never started", func(t *testing.T) {
		t.Parallel()
		_, url := byHandServer(t)
		sys := newClient(t, url, clock.Real{})
		require.NoError(t, sys.Stop(t.Context()))
		require.NoError(t, sys.Stop(t.Context()))
		_, open := <-sys.Events()
		assert.False(t, open)
		require.ErrorIs(t, sys.Start(t.Context(), ""), tickets.ErrStopped)
	})
	t.Run("one holding an event nobody takes", func(t *testing.T) {
		t.Parallel()
		r, c := started(t, "")
		c.event("1")
		require.NoError(t, r.sys.Stop(t.Context()))
		<-c.gone
		_, open := <-r.sys.Events()
		assert.False(t, open)
	})
	t.Run("one waiting to try again", func(t *testing.T) {
		t.Parallel()
		r, c := started(t, "")
		c.end <- nil
		<-r.clock.waiting
		require.NoError(t, r.sys.Stop(t.Context()))
	})
	t.Run("one trying again", func(t *testing.T) {
		t.Parallel()
		r, c := started(t, "")
		c.end <- nil
		c = r.reopened()
		require.NoError(t, r.sys.Stop(t.Context()))
		<-c.gone
	})
}

// stuck is a log that takes a line only once it is let go.
type stuck struct {
	slog.Handler
	writing, release chan struct{}
}

func (*stuck) Enabled(context.Context, slog.Level) bool { return true }

func (s *stuck) Handle(context.Context, slog.Record) error {
	close(s.writing)
	<-s.release
	return nil
}

func TestStopWaitsNoLongerThanItsContext(t *testing.T) {
	t.Parallel()
	b, url := byHandServer(t)
	log := &stuck{Handler: slog.DiscardHandler, writing: make(chan struct{}), release: make(chan struct{})}
	c, err := client.New(&client.Options{URL: url, Token: func() (string, error) { return "secret", nil }, Logger: slog.New(log), Clock: clock.Real{}})
	require.NoError(t, err)
	go func() {
		feed := <-b.conns
		feed.hello()
		feed.end <- nil
	}()
	require.NoError(t, c.Start(t.Context(), ""))
	<-log.writing // that the feed is lost
	expired, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, c.Stop(expired), context.Canceled)
	close(log.release)
	require.NoError(t, c.Close())
}
