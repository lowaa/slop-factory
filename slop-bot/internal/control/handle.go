package control

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// Request is what a handler is given: the HTTP request, who is calling, and
// the id the request is logged under. The call's parameters are its path
// values, and the rest that isn't its body is its query.
type Request struct {
	*http.Request
	By ident.Principal
	ID string

	route         string
	daemonVersion string
}

// Handler answers one route: in is its decoded body.
type Handler[In, Out any] func(r *Request, in *In) (*Out, error)

// StreamHandler answers one streaming route, writing to out until it is
// done. An error before the first item is answered as any handler's is;
// after it, it is logged, and the client sees the stream lost.
type StreamHandler[In, Out any] func(r *Request, in *In, out *Stream[Out]) error

// Handle serves route with h: the route's policy is enforced, the request
// decoded, h's error mapped to its code, and its answer encoded.
func Handle[In, Out any](s *Server, route api.Route[In, Out], h Handler[In, Out]) {
	if route.Stream {
		panic("control: " + route.RPC.Procedure() + " is a stream: HandleStream serves it")
	}
	b := s.bind(route.RPC, shapeOf(route), route.MaxBody)
	info := infoOf(route, b)
	if hasLegacy(route) {
		handleLegacy(s, info, route, h)
	}
	if _, upload := any(new(In)).(*api.Upload); upload {
		handleUpload(s, info, b, route, h)
		return
	}
	handleRPC(s, info, b, h)
}

// HandleStream serves a streaming route with h, as Handle does.
func HandleStream[In, Out any](s *Server, route api.Route[In, Out], h StreamHandler[In, Out]) {
	if !route.Stream {
		panic("control: " + route.RPC.Procedure() + " isn't a stream: Handle serves it")
	}
	b := s.bind(route.RPC, shapeOf(route), route.MaxBody)
	info := infoOf(route, b)
	if hasLegacy(route) {
		handleLegacyStream(s, info, route.MaxBody, h)
	}
	handleRPCStream(s, info, b, h)
}

func hasLegacy[In, Out any](route api.Route[In, Out]) bool {
	return route.Method != "" && route.Pattern != ""
}

func infoOf[In, Out any](route api.Route[In, Out], b *binding) RouteInfo {
	return RouteInfo{Procedure: route.RPC.Procedure(), Method: route.Method, Pattern: route.Pattern,
		Who: b.who, Stream: route.Stream, Unversioned: route.Unversioned}
}

func skewError(cli, daemon string, cause error) error {
	return fmt.Errorf("%w: this CLI is %s and the daemon %s (%v); "+RestartHint, ErrVersionSkew, cli, daemon, cause)
}

// RestartHint is how to end a version skew: the daemon restarts from the
// installed binary, which is the CLI's.
const RestartHint = "restart it: `slop-bot service restart` (or, if the daemon runs in the foreground, rerun `slop-bot daemon`)"

// Stream is a streaming route's answer, one item at a time.
type streamSink interface {
	open() error
	send(any) error
}

type Stream[T any] struct {
	to      streamSink
	started bool
}

func (s *Stream[T]) start() error {
	if s.started {
		return nil
	}
	s.started = true
	return s.to.open()
}

// Send sends one item.
func (s *Stream[T]) Send(v *T) error {
	if err := s.start(); err != nil {
		return err
	}
	return s.to.send(v)
}

// Flush opens the stream, if nothing sent has yet: a follower that sees it
// open knows its starting point is fixed.
func (s *Stream[T]) Flush() { _ = s.start() }

func newRequestID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
