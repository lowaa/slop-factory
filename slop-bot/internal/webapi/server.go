package webapi

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/chat"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/management"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/media"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/reads"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/terminal"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type Feed interface{ Health() tickets.FeedHealth }

// ControlAPI is some of the control API's calls, each held to its own rules.
type ControlAPI interface {
	http.Handler
	// EndStreams ends the streams that are open, for a shutdown.
	EndStreams()
}

type Server struct {
	Actions    Actions
	Chat       chat.Service
	Retention  Retention
	Management management.Service
	Reads      reads.Service
	Media      media.Service
	Terminals  terminal.Terminals
	// ControlAPI serves the control API's calls that the kanban page makes,
	// under /api beside the app's own.
	ControlAPI ControlAPI
	// Legacy claims extra paths (the kanban page and its images) before the
	// web app.
	Legacy func(http.ResponseWriter, *http.Request) bool
	// Guard decides who may reach next: everything on the listener but the
	// webhook. Nil lets everyone.
	Guard func(next http.Handler, w http.ResponseWriter, r *http.Request)
	// Webhook, when set, answers WebhookPath itself: a delivery proves who
	// sent it by its signature, so it passes no Guard.
	Webhook     http.Handler
	WebhookPath string
	// Pages are what the landing page at / offers, in order. Set them, like
	// Legacy, before Start.
	Pages []Page

	listener net.Listener
	http     *http.Server
	done     chan struct{}
}

// Listen reserves the port before the daemon resumes agents. Start serves
// only once the services behind the API are running.
func Listen(ctx context.Context, cfg *config.Web, feed Feed, logger *slog.Logger) (*Server, error) {
	if !cfg.Enabled {
		return &Server{}, nil
	}
	addr, err := cfg.Address()
	if err != nil {
		return nil, err
	}
	network := "tcp4"
	if addr.Addr().Is6() {
		network = "tcp6"
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, network, addr.String())
	if err != nil {
		return nil, err
	}
	if warning := cfg.ExposureWarning(); warning != "" {
		logger.Error(warning, "target", ln.Addr().String())
	}
	if info := cfg.ExposureInfo(); info != "" {
		logger.Info(info, "target", ln.Addr().String())
	}
	return newServer(ctx, ln, feed, !addr.Addr().IsLoopback(), cfg, logger), nil
}

func newServer(ctx context.Context, ln net.Listener, feed Feed, exposed bool, cfg *config.Web, logger *slog.Logger) *Server {
	s := &Server{
		Pages:    []Page{consolePage()},
		listener: ln,
		done:     make(chan struct{}),
		http: &http.Server{
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       10 * time.Second,
			WriteTimeout:      15 * time.Second,
			IdleTimeout:       time.Minute,
			MaxHeaderBytes:    16 << 10,
			ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelError),
			BaseContext:       func(net.Listener) context.Context { return ctx },
		},
	}
	svc := &service{
		Service: &s.Reads, Terminals: &s.Terminals, chats: &s.Chat, retention: &s.Retention, commands: &s.Management,
		actions: &s.Actions, files: &s.Media, feed: feed,
		exposed: exposed, externalOrigin: cfg.ExternalOrigin, voice: cfg.VoiceAddress,
		control: func() http.Handler { return s.ControlAPI },
		legacy:  func() func(http.ResponseWriter, *http.Request) bool { return s.Legacy },
		admit:   s.admit,
		pages:   func() []Page { return s.Pages },
	}
	s.http.Handler = handler(svc, logger)
	s.http.RegisterOnShutdown(func() {
		svc.rpcs.EndStreams()
		if s.ControlAPI != nil {
			s.ControlAPI.EndStreams()
		}
	})
	return s
}

// admit is read per request: the daemon sets its fields once the services
// they need are built, after the port is taken.
func (s *Server) admit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case s.Webhook != nil && r.URL.Path == s.WebhookPath:
			s.Webhook.ServeHTTP(w, r)
		case s.Guard != nil:
			s.Guard(next, w, r)
		default:
			next.ServeHTTP(w, r)
		}
	})
}

func (s *Server) Addr() string {
	if s.listener == nil {
		return ""
	}
	return s.listener.Addr().String()
}

func (s *Server) Name() string { return "web API" }

func (s *Server) Start(context.Context) error {
	if s.listener == nil {
		return nil
	}
	go func() {
		defer close(s.done)
		if err := s.http.Serve(s.listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.http.ErrorLog.Printf("web API stopped: %v", err)
		}
	}()
	return nil
}

func (s *Server) Stop(ctx context.Context) error {
	if s.listener == nil {
		return nil
	}
	s.Terminals.Stop()
	err := s.http.Shutdown(ctx)
	if err != nil {
		err = errors.Join(err, s.http.Close())
	}
	<-s.done
	return err
}

// Close also releases the port if another component failed before Start.
func (s *Server) Close() error {
	if s.listener == nil {
		return nil
	}
	if err := s.listener.Close(); !errors.Is(err, net.ErrClosed) {
		return err
	}
	return nil
}
