// Package server serves a tickets database to several machines: package
// api's service over the local store, with every call held to its token and
// to what the schema says the method does.
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"connectrpc.com/connect"
	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/ticketing/api"
	"github.com/lowaa/slop-factory/ticketing/api/gen/sloptickets/v1/slopticketsv1connect"
	"github.com/lowaa/slop-factory/ticketing/local"
)

const (
	// maxRequest bounds a request: far more than any ticket's text.
	maxRequest = 4 << 20
	// heartbeat is how often a quiet feed says it is still there, and has
	// its token looked at again.
	heartbeat = 15 * time.Second
	// readTimeout bounds a request's arrival, and writeTimeout an answer's,
	// or one message's of a feed, so a peer that went away holds nothing.
	readTimeout  = 30 * time.Second
	writeTimeout = 60 * time.Second
	stopTimeout  = 10 * time.Second
	// keep is how long handled events and request ids are kept.
	keep       = 30 * 24 * time.Hour
	pruneEvery = 6 * time.Hour
)

// Options configures New.
type Options struct {
	Store  *local.System
	Logger *slog.Logger
	Clock  clock.Clock
}

// Server is the ticket server. Serve runs it.
type Server struct {
	store *local.System
	log   *slog.Logger
	clock clock.Clock
	// stopping ends when the server is to stop, which its open feeds, never
	// done by themselves, have to be told.
	stopping context.Context
	stop     context.CancelFunc
	handler  http.Handler
}

// New is a server of o.Store, which stays the caller's to close.
func New(o *Options) (*Server, error) {
	if err := checkSchema(); err != nil {
		return nil, err
	}
	s := &Server{store: o.Store, log: o.Logger, clock: o.Clock}
	s.stopping, s.stop = context.WithCancel(context.Background())
	path, rpc := slopticketsv1connect.NewTicketingServiceHandler(&service{s},
		connect.WithInterceptors(&policy{s}), connect.WithReadMaxBytes(maxRequest), connect.WithCompression("gzip", nil, nil))
	mux := http.NewServeMux()
	mux.Handle(path, bounded(rpc))
	mux.HandleFunc("GET /healthz", s.health)
	s.handler = mux
	return s, nil
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

// Listen opens the one address the server is on, "<ip>:<port>": this host's
// own, or a Tailscale one (api.CheckPlainHTTP).
func Listen(ctx context.Context, address string) (net.Listener, error) {
	if err := api.CheckPlainHTTP(address); err != nil {
		return nil, fmt.Errorf("server: refusing to listen: %w", err)
	}
	return (&net.ListenConfig{}).Listen(ctx, "tcp", address)
}

// Serve serves on l until ctx ends, then lets the calls in progress finish.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	hs := &http.Server{Handler: s, ReadHeaderTimeout: readTimeout, IdleTimeout: 2 * time.Minute,
		ErrorLog: slog.NewLogLogger(s.log.Handler(), slog.LevelWarn)}
	pruned := make(chan struct{})
	go func() {
		defer close(pruned)
		s.pruneLoop()
	}()
	served := make(chan error, 1)
	go func() { served <- hs.Serve(l) }()
	var err error
	select {
	case err = <-served:
	case <-ctx.Done():
	}
	s.stop()
	<-pruned
	// Its own context: ctx has ended.
	stopCtx, cancel := context.WithTimeout(context.Background(), stopTimeout)
	defer cancel()
	if stopErr := hs.Shutdown(stopCtx); stopErr != nil {
		return errors.Join(err, stopErr, hs.Close())
	}
	return err
}

func (s *Server) pruneLoop() {
	for {
		if err := s.store.PruneMachines(s.stopping, s.clock.Now().Add(-keep)); err != nil && s.stopping.Err() == nil {
			s.log.Error("pruning failed", "err", err)
		}
		select {
		case <-s.stopping.Done():
			return
		case <-s.clock.After(pruneEvery):
		}
	}
}

// health answers this host alone: everything else needs a token, and other
// machines have WhoAmI.
func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	if !fromHere(r) {
		http.NotFound(w, r)
		return
	}
	if err := s.store.Ping(r.Context()); err != nil {
		s.log.Error("health check failed", "err", err)
		http.Error(w, "the database can't be read", http.StatusServiceUnavailable)
		return
	}
	_, _ = w.Write([]byte("ok\n"))
}

// fromHere reports whether r comes from this host: over loopback, or from
// the very address it was sent to.
func fromHere(r *http.Request) bool {
	remote, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(remote)
	at, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	return ip != nil && (ip.IsLoopback() || (ok && ip.Equal(at.IP)))
}

type responseKey struct{}

// bounded gives each call its deadlines, which a feed extends as it goes,
// and refuses JSON, which has no way to show a field this build would
// ignore (api.UnknownField).
func bounded(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Content-Type") {
		case "application/proto", "application/connect+proto":
		default:
			http.Error(w, "this server speaks Connect with binary Protobuf only", http.StatusUnsupportedMediaType)
			return
		}
		rc := http.NewResponseController(w)
		_ = rc.SetReadDeadline(time.Now().Add(readTimeout))
		_ = rc.SetWriteDeadline(time.Now().Add(writeTimeout))
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), responseKey{}, rc)))
	})
}

// extend gives a feed's next message its own time to be written, and stops
// the clock on reading: its request is in.
func extend(ctx context.Context) {
	if rc, ok := ctx.Value(responseKey{}).(*http.ResponseController); ok {
		_ = rc.SetReadDeadline(time.Time{})
		_ = rc.SetWriteDeadline(time.Now().Add(writeTimeout))
	}
}
