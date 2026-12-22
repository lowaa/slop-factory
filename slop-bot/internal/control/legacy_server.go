package control

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

// The HTTP/JSON routes the control API was before its RPCs. An agent outlives
// a daemon's upgrade and may call an older CLI at any moment, so the daemon
// answers one for a release after; docs/development.md says when this file
// goes.

const digestHeader = "X-Slop-Bot-SHA256"

// register adds a route behind its policy: a caller speaking another API
// version, or one Who refuses, never reaches h.
func (s *Server) register(info RouteInfo, h func(http.ResponseWriter, *Request)) {
	s.mux.HandleFunc(info.Method+" "+info.Pattern, func(w http.ResponseWriter, r *http.Request) {
		req := s.request(r, info.Method+" "+info.Pattern)
		w.Header().Set(RequestIDHeader, req.ID)
		if err := s.admit(req, r.Header, info.Who, info.Unversioned); err != nil {
			s.fail(w, req, err)
			return
		}
		h(w, req)
	})
}

// fail answers err with its code.
func (s *Server) fail(w http.ResponseWriter, req *Request, err error) {
	ec, msg := s.refusal(req, err)
	writeError(w, ec, msg, req.ID)
}

func handleLegacy[In, Out any](s *Server, info RouteInfo, route api.Route[In, Out], h Handler[In, Out]) {
	status := route.Status
	if status == 0 {
		status = http.StatusOK
	}
	s.register(info, func(w http.ResponseWriter, r *Request) {
		if _, ok := any(new(In)).(*api.Upload); ok {
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(route.Timeout))
		}
		in, err := decodeBody[In](r, route.MaxBody)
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

func handleLegacyStream[In, Out any](s *Server, info RouteInfo, maxBody int64, h StreamHandler[In, Out]) {
	s.register(info, func(w http.ResponseWriter, r *Request) {
		in, err := decodeBody[In](r, maxBody)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		out := &Stream[Out]{to: &lineSink{w: w, enc: json.NewEncoder(w)}}
		err = h(r, in, out)
		switch {
		case err != nil && !out.started:
			s.fail(w, r, err)
		case r.Context().Err() != nil:
			// The client went, or the daemon is stopping: no end marker, so
			// a client still there knows to resume.
		case err != nil:
			s.streamFailed(r, err)
		default:
			_ = out.start()
			w.Header().Set(StreamEndTrailer, "1")
		}
	})
}

// lineSink writes a stream as newline-delimited JSON.
type lineSink struct {
	w   http.ResponseWriter
	enc *json.Encoder
}

func (s *lineSink) open() error {
	h := s.w.Header()
	h.Set("Content-Type", "application/x-ndjson")
	h.Set("Trailer", StreamEndTrailer)
	s.w.WriteHeader(http.StatusOK)
	return nil
}

func (s *lineSink) send(v any) error { return s.enc.Encode(v) }

func (s *lineSink) flush() {
	if f, ok := s.w.(http.Flusher); ok {
		f.Flush()
	}
}

func handleLegacyDownload(s *Server, info RouteInfo, route api.Route[api.None, api.Download], h func(*Request) (*api.Download, error)) {
	s.register(info, func(w http.ResponseWriter, r *Request) {
		out, err := h(r)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		defer func() { _ = out.Body.Close() }()
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(route.Timeout))
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.FormatInt(out.Size, 10))
		w.Header().Set(digestHeader, out.SHA256)
		w.WriteHeader(http.StatusOK)
		// A short body must remain a failed transfer, even before the first byte.
		if _, err = io.CopyN(w, out.Body, out.Size); err != nil {
			panic(http.ErrAbortHandler)
		}
	})
}

// decodeBody reads the request's body as In; None reads nothing.
func decodeBody[In any](r *Request, maxBody int64) (*In, error) {
	in := new(In)
	if upload, ok := any(in).(*api.Upload); ok {
		upload.Body = r.Body
		return in, nil
	}
	if _, none := any(in).(*api.None); none {
		return in, nil
	}
	var err error
	if maxBody > 0 {
		err = DecodeJSONLimit(r.Request, in, maxBody)
	} else {
		err = DecodeJSON(r.Request, in)
	}
	if err != nil {
		return nil, r.unreadable(err)
	}
	return in, nil
}

// unreadable is a request the daemon can't read: version skew from a CLI of
// another build, else the caller's mistake.
func (r *Request) unreadable(err error) error {
	if cli := clientVersion(r.Context()); cli != "" && cli != r.daemonVersion {
		return skewError(cli, r.daemonVersion, err)
	}
	return fmt.Errorf("%w: %v", ErrBadRequest, err)
}
