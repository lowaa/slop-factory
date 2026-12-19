package control

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// Request is what a handler is given: the HTTP request, who is calling, and
// the id the request is logged under.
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
// done. An error before the first line is answered as any handler's is;
// after it, it is logged, and the client sees the stream lost.
type StreamHandler[In, Out any] func(r *Request, in *In, out *Stream[Out]) error

// Handle serves route with h: the route's policy is enforced, the body
// decoded, h's error mapped to its code, and its answer encoded.
func Handle[In, Out any](s *Server, route api.Route[In, Out], h Handler[In, Out]) {
	if route.Stream {
		panic("control: " + route.String() + " is a stream: HandleStream serves it")
	}
	status := route.Status
	if status == 0 {
		status = http.StatusOK
	}
	s.register(RouteInfo{Method: route.Method, Pattern: route.Pattern, Who: route.Who, Unversioned: route.Unversioned}, func(w http.ResponseWriter, r *Request) {
		if _, ok := any(new(In)).(*api.Upload); ok {
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(route.Timeout))
		}
		in, err := decodeBody[In](r)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		out, err := h(r, in)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		WriteJSON(w, status, out)
	})
}

// HandleStream serves a streaming route with h, as Handle does.
func HandleStream[In, Out any](s *Server, route api.Route[In, Out], h StreamHandler[In, Out]) {
	if !route.Stream {
		panic("control: " + route.String() + " isn't a stream: Handle serves it")
	}
	s.register(RouteInfo{Method: route.Method, Pattern: route.Pattern, Who: route.Who, Stream: true, Unversioned: route.Unversioned}, func(w http.ResponseWriter, r *Request) {
		in, err := decodeBody[In](r)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		out := &Stream[Out]{w: w}
		out.flusher, _ = w.(http.Flusher)
		err = h(r, in, out)
		switch {
		case err != nil && !out.started:
			s.fail(w, r, err)
		case r.Context().Err() != nil:
			// The client went, or the daemon is stopping: no end marker, so
			// a client still there knows to resume.
		case err != nil:
			s.logger.Warn("control: a stream failed", "route", r.route, "request_id", r.ID, "err", err)
		default:
			out.start()
			w.Header().Set(StreamEndTrailer, "1")
		}
	})
}

// decodeBody reads the request's body as In; None reads nothing.
func decodeBody[In any](r *Request) (*In, error) {
	in := new(In)
	if upload, ok := any(in).(*api.Upload); ok {
		upload.Body = r.Body
		return in, nil
	}
	if _, none := any(in).(*api.None); none {
		return in, nil
	}
	if err := DecodeJSON(r.Request, in); err != nil {
		if cli, _ := r.Context().Value(clientVersionKey{}).(string); cli != "" && cli != r.daemonVersion {
			return nil, skewError(cli, r.daemonVersion, err)
		}
		return nil, fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	return in, nil
}

func skewError(cli, daemon string, cause error) error {
	return fmt.Errorf("%w: this CLI is %s and the daemon %s (%v); "+RestartHint, ErrVersionSkew, cli, daemon, cause)
}

// RestartHint is how to end a version skew: the daemon restarts from the
// installed binary, which is the CLI's.
const RestartHint = "restart it: `slop-bot service restart` (or, if the daemon runs in the foreground, rerun `slop-bot daemon`)"

// Stream writes a streaming route's answer as newline-delimited JSON.
type Stream[T any] struct {
	w       http.ResponseWriter
	enc     *json.Encoder
	flusher http.Flusher
	started bool
}

func (s *Stream[T]) start() {
	if s.started {
		return
	}
	s.started = true
	h := s.w.Header()
	h.Set("Content-Type", "application/x-ndjson")
	h.Set("Trailer", StreamEndTrailer)
	s.w.WriteHeader(http.StatusOK)
	s.enc = json.NewEncoder(s.w)
}

// Send writes one line; Flush sends it on.
func (s *Stream[T]) Send(v *T) error {
	s.start()
	return s.enc.Encode(v)
}

// Flush sends what was written, committing the stream if nothing was: a
// follower that has the headers knows its starting point is fixed.
func (s *Stream[T]) Flush() {
	s.start()
	if s.flusher != nil {
		s.flusher.Flush()
	}
}

func newRequestID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
