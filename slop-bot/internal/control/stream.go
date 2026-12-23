package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-bot/internal/api/rpc"
	"github.com/lowaa/slop-factory/slop-bot/internal/api/wire"
)

// maxStreamItem bounds one item of a stream: a transcript entry read with
// --full carries a tool's whole output.
const maxStreamItem = 64 << 20

// ErrStreamLost is a stream that ended without the daemon ending it: the
// daemon restarted or died, and the stream is worth resuming.
var ErrStreamLost = errors.New("control: lost the daemon's stream")

// StreamReader reads a streaming route's answer, one value at a time.
type StreamReader[T any] struct {
	stream connect.ClientStream
	method *rpc.Method
	w      *wire.Route
	line   []byte
}

// Next is the stream's next value. It is io.EOF once the daemon has ended
// the stream, and ErrStreamLost when the stream ended any other way.
func (s *StreamReader[T]) Next() (*T, error) {
	s.line = nil
	v := new(T)
	for {
		m := s.method.NewResponse()
		if err := s.stream.Receive(m); errors.Is(err, io.EOF) {
			return nil, io.EOF
		} else if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrStreamLost, err)
		}
		// A message that holds no item is one a newer daemon added.
		if s.w.DecodeAnswer(m, v) {
			break
		}
	}
	line, err := json.Marshal(v)
	s.line = line
	return v, err
}

// Line is the value Next last returned, as one line of JSON.
func (s *StreamReader[T]) Line() []byte { return s.line }

// Close ends the stream.
func (s *StreamReader[T]) Close() error { return s.stream.Close() }

// FollowOptions are a Follow's inputs.
type FollowOptions[T any] struct {
	// Open opens the stream from where the reader has got to: Follow calls
	// it again after a loss, and it resumes from the last value Each saw.
	Open func(ctx context.Context) (*StreamReader[T], error)
	// Each is given every value, and the line it was read from; an error
	// from it ends the follow.
	Each func(v *T, line []byte) error
	// Lost is told each time the stream is lost, before Follow waits to
	// reconnect; nil says nothing.
	Lost func(err error)
	// Opened runs each time the stream opens, before its first value, with
	// resumed set after a loss: for what the reader may have missed before
	// it, or meanwhile. An ErrStreamLost from it (AsLost) is the stream
	// lost, the first open's too, and is resumed like it.
	Opened func(ctx context.Context, resumed bool) error
	// RetryEvery and RetryMax bound the wait between attempts, which
	// doubles from one to the other.
	RetryEvery, RetryMax time.Duration
	Clock                clock.Clock
}

// Follow reads a stream through daemon restarts: when it is lost it is
// opened again until the daemon answers. It returns nil when the daemon
// ends the stream or ctx ends; an error when Each fails, the first open
// fails, or the daemon refuses a reopen (a 4xx: the thing followed is gone).
func Follow[T any](ctx context.Context, o *FollowOptions[T]) error {
	s, err := o.Open(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	if err = opened(ctx, o, false); err == nil {
		err = drain(s, o.Each)
	}
	for {
		_ = s.Close()
		switch {
		case ctx.Err() != nil || err == nil:
			return nil
		case !errors.Is(err, ErrStreamLost):
			return err
		}
		if o.Lost != nil {
			o.Lost(err)
		}
		if s, err = reopen(ctx, o); s == nil {
			return err
		}
		err = drain(s, o.Each)
	}
}

// opened runs Opened, if there is one.
func opened[T any](ctx context.Context, o *FollowOptions[T], resumed bool) error {
	if o.Opened == nil {
		return nil
	}
	return o.Opened(ctx, resumed)
}

// reopen opens a lost stream again, waiting longer between each try, until
// it opens (and Opened has run), the daemon refuses, or ctx ends: a
// nil stream and a nil error.
func reopen[T any](ctx context.Context, o *FollowOptions[T]) (*StreamReader[T], error) {
	clk := clock.Or(o.Clock)
	for wait := o.RetryEvery; ; wait = min(2*wait, o.RetryMax) {
		if !sleep(ctx, clk, wait) {
			return nil, nil
		}
		s, err := o.Open(ctx)
		switch {
		case ctx.Err() != nil:
			if s != nil {
				_ = s.Close()
			}
			return nil, nil
		case err != nil && Refused(err):
			return nil, err
		case err != nil:
			continue
		}
		if err := opened(ctx, o, true); err != nil {
			_ = s.Close()
			if errors.Is(err, ErrStreamLost) {
				continue
			}
			return nil, err
		}
		return s, nil
	}
}

func drain[T any](s *StreamReader[T], each func(*T, []byte) error) error {
	for {
		v, err := s.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := each(v, s.Line()); err != nil {
			return err
		}
	}
}

func sleep(ctx context.Context, clk clock.Clock, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-clk.After(d):
		return true
	}
}

// Unreachable reports whether err is the daemon not answering: not
// running, the connection cut, or a 5xx. A follow takes it, from its own
// calls too, for the stream lost.
func Unreachable(err error) bool {
	var notRunning *NotRunningError
	var transport *url.Error
	var cut *CutOffError
	var apiErr *APIError
	switch {
	case errors.As(err, &apiErr):
		return apiErr.Status >= http.StatusInternalServerError
	case errors.As(err, &notRunning), errors.As(err, &transport), errors.As(err, &cut):
		return true
	}
	return false
}

// AsLost is err, as ErrStreamLost when the daemon was unreachable: a
// follow's own call failing that way is resumed like its stream.
func AsLost(err error) error {
	if err != nil && Unreachable(err) {
		return fmt.Errorf("%w: %w", ErrStreamLost, err)
	}
	return err
}

// Refused reports whether err is the daemon refusing a request, as against
// failing it or not answering: a 5xx (a busy database, say) is worth
// retrying, and taking it for a refusal would give up on something that
// was only passing.
func Refused(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status < http.StatusInternalServerError
}
