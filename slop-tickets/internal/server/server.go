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

	"connectrpc.com/connect/v2"
	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/go-server-kit/web/rpc"

	"github.com/lowaa/slop-factory/ticketing/api"
	pb "github.com/lowaa/slop-factory/ticketing/api/gen/sloptickets/v1"
	"github.com/lowaa/slop-factory/ticketing/local"
)

const (
	// headerTimeout bounds a request's headers. The kit bounds the rest.
	headerTimeout = 10 * time.Second
	stopTimeout   = 10 * time.Second
	// Keep is how long handled events and request ids are kept; the store's
	// request retention must not be shorter.
	Keep       = 30 * 24 * time.Hour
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
	calls *rpc.Server
	mux   *http.ServeMux
}

// New is a server of o.Store, which stays the caller's to close.
func New(o *Options) (*Server, error) {
	p := newPolicy(o.Store)
	calls, err := rpc.NewServer(&rpc.Config{
		Access: access, Authenticator: p, Interceptors: []connect.ServerInterceptor{p.intercept},
		// A bot is upgraded apart from its server, and a field the server
		// ignored could change what a call does.
		RefuseUnknownFields: true,
		Logger:              o.Logger.Handler(), Clock: o.Clock,
	})
	if err != nil {
		return nil, fmt.Errorf("server: %w", err)
	}
	s := &Server{store: o.Store, log: o.Logger, clock: o.Clock, calls: calls, mux: http.NewServeMux()}
	pb.RegisterTicketingServiceHandler(calls.Connect(), &service{})
	if err := calls.Mount(s.mux); err != nil {
		return nil, fmt.Errorf("server: %w", err)
	}
	s.mux.HandleFunc("GET /healthz", s.health)
	return s, nil
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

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
	hs := &http.Server{Handler: s, ReadHeaderTimeout: headerTimeout, IdleTimeout: 2 * time.Minute,
		ErrorLog: slog.NewLogLogger(s.log.Handler(), slog.LevelWarn)}
	pruning, stopPruning := context.WithCancel(ctx)
	defer stopPruning()
	pruned := make(chan struct{})
	go func() {
		defer close(pruned)
		s.pruneLoop(pruning)
	}()
	served := make(chan error, 1)
	go func() { served <- hs.Serve(l) }()
	var err error
	select {
	case err = <-served:
	case <-ctx.Done():
	}
	s.calls.EndStreams()
	stopPruning()
	<-pruned
	// Its own context: ctx has ended.
	stopCtx, cancel := context.WithTimeout(context.Background(), stopTimeout)
	defer cancel()
	if stopErr := hs.Shutdown(stopCtx); stopErr != nil {
		return errors.Join(err, stopErr, hs.Close())
	}
	return err
}

func (s *Server) pruneLoop(ctx context.Context) {
	for {
		if err := s.store.PruneMachines(ctx, s.clock.Now().Add(-Keep)); err != nil && ctx.Err() == nil {
			s.log.Error("pruning failed", "err", err)
		}
		select {
		case <-ctx.Done():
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
