// Package webapitest calls the web API as the app's page does.
package webapitest

import (
	"context"
	"errors"
	"io"
	"net/http"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
)

// Client calls the web server at base, from its own page and in JSON as it does.
func Client(c *http.Client, base string) *connect.Client {
	return connect.NewClient(connecthttp.NewTransport(c, base+"/api", connecthttp.WithProtoJSON()), func(next connect.ClientFunc) connect.ClientFunc {
		return func(ctx context.Context, spec connect.Spec) (connect.ClientStream, error) {
			if info, ok := connect.CallInfoForClientContext(ctx); ok {
				info.RequestHeader().Set("Origin", base)
			}
			return next(ctx, spec)
		}
	})
}

// Stream reads a followed stream in a loop's condition.
type Stream[M any] struct {
	from interface {
		Receive() (*M, error)
		Close() error
	}
	msg *M
	err error
}

// Read is from as a Stream.
func Read[M any](from interface {
	Receive() (*M, error)
	Close() error
}) *Stream[M] {
	return &Stream[M]{from: from}
}

// Receive reads the next message; false is the stream's end.
func (s *Stream[M]) Receive() bool {
	m, err := s.from.Receive()
	if err != nil {
		s.err = err
		return false
	}
	s.msg = m
	return true
}

// Msg is the last message read.
func (s *Stream[M]) Msg() *M { return s.msg }

// Err is why the stream ended, or nil when the server finished it.
func (s *Stream[M]) Err() error {
	if errors.Is(s.err, io.EOF) {
		return nil
	}
	return s.err
}

func (s *Stream[M]) Close() error { return s.from.Close() }
