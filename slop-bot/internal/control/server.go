package control

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	kitrpc "github.com/lowaa/go-server-kit/web/rpc"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/logx"
)

// ServerOptions are a Server's inputs.
type ServerOptions struct {
	Logger *slog.Logger
	// Errors maps the handlers' errors to codes; nil is the control layer's
	// own only.
	Errors *Errors
	// Version is the daemon's build, told to every client.
	Version string
	// APIVersion is the API the daemon speaks; 0 is api.Version. A request
	// speaking another is refused before its route sees it.
	APIVersion int
}

// Server serves the daemon's API on the control socket.
type Server struct {
	mux     *http.ServeMux
	srv     *http.Server
	logger  *slog.Logger
	errors  *Errors
	version string
	api     int
	done    chan error
	// cancel ends every request's context when Stop begins. Shutdown alone
	// leaves request contexts live, so long-lived streams (events --follow)
	// would hold Stop until its deadline.
	cancel context.CancelFunc
	// stopping is closed when Stop begins, before request contexts end, so
	// a handler can tell the daemon stopping from its client going away.
	stopping chan struct{}

	rpcs     *kitrpc.Server
	bindings map[string]*binding
	mounted  sync.Once

	routesMu sync.Mutex
	routes   []RouteInfo

	stopOnce sync.Once
	stopErr  error
}

// RouteInfo is a registered route, as Routes lists it.
type RouteInfo struct {
	Procedure       string
	Method, Pattern string
	Who             api.Who
	Stream          bool
	Unversioned     bool
}

// NewServer makes a server whose routes are added with Handle and
// HandleStream before Start.
func NewServer(o *ServerOptions) *Server {
	errs := o.Errors
	if errs == nil {
		errs = NewErrors()
	}
	apiVersion := o.APIVersion
	if apiVersion == 0 {
		apiVersion = api.Version
	}
	s := &Server{mux: http.NewServeMux(), logger: o.Logger, errors: errs, version: o.Version, api: apiVersion,
		stopping: make(chan struct{}), bindings: map[string]*binding{}}
	s.rpcs = s.newRPCs(&versionCheck{s}, func(b *binding) *kitrpc.Limits { return &b.limits })
	// A route this daemon doesn't have is coded too, so a newer CLI can
	// tell an older daemon from a bad request.
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		req := s.request(r, "unrouted")
		ec, msg := s.refusal(req, fmt.Errorf("%w: %s %s", ErrNoRoute, r.Method, r.URL.Path))
		writeRefusal(w, r, ec, msg, req.ID)
	})
	return s
}

// Routes lists every route registered, so a test can hold each to its
// declared policy.
func (s *Server) Routes() []RouteInfo {
	s.routesMu.Lock()
	defer s.routesMu.Unlock()
	return append([]RouteInfo(nil), s.routes...)
}

// request is an HTTP request as a handler is given it.
func (s *Server) request(r *http.Request, route string) *Request {
	return &Request{Request: r, By: PrincipalFrom(r.Context()), ID: newRequestID(), route: route, daemonVersion: s.version}
}

// admit is the policy of a route that isn't an RPC, checked before its
// handler, as newRPCs has it for those that are.
func (s *Server) admit(req *Request, who api.Who, unversioned bool) error {
	if err := s.speaks(req, unversioned); err != nil {
		return err
	}
	return allowed(req, who)
}

// speaks refuses a caller of another API version: its request may mean
// something else, so none of it is acted on.
func (s *Server) speaks(req *Request, unversioned bool) error {
	if cli := headerAPIVersion(req.Header); !unversioned && cli != s.api {
		return APISkewError(&APISides{CLI: cli, Daemon: s.api, CLIBuild: clientVersion(req.Context()), DaemonBuild: s.version})
	}
	return nil
}

func allowed(req *Request, who api.Who) error {
	switch {
	case who == api.UserOnly && !req.By.IsUser():
		return fmt.Errorf("%w: %s", ErrUserOnlyRoute, req.route)
	case who == api.AgentOnly && (req.By.IsUser() || !req.By.Valid()):
		return fmt.Errorf("%w: %s", ErrAgentOnlyRoute, req.route)
	}
	return nil
}

// refusal is the code and message err is answered with. An error the
// registry doesn't know is logged here, with the request id the client is
// given in its place: its text may be a database's or a file system's, which
// isn't the client's to read.
//
// A refusal is logged too, at info: the client printed it, but the log is
// where "why was that refused" is answered afterwards, by its request id.
func (s *Server) refusal(req *Request, err error) (*ErrorCode, string) {
	ec := s.errors.For(err)
	attrs := []any{logx.Route, req.route, logx.RequestID, req.ID, logx.Status, ec.Status, logx.Code, ec.Code, logx.Err, err}
	if ec.Err == ErrInternal {
		s.logger.Error("control: request failed", attrs...)
		return ec, "internal error: the daemon's log has the detail under request " + req.ID
	}
	s.logger.Info("control: request refused", attrs...)
	return ec, err.Error()
}

// streamFailed logs a stream that failed once it had begun: too late to
// answer with the error, so the client sees the stream lost.
func (s *Server) streamFailed(r *Request, err error) {
	s.logger.Warn("control: a stream failed", logx.Route, r.route, logx.RequestID, r.ID, logx.Err, err)
}

// Handler returns the registered routes as an http.Handler, versioned and
// ready for another listener (the optional TCP web listener). auth wraps the
// routes to set the request principal; nil leaves every request as it comes.
// The routes must all be registered by then.
func (s *Server) Handler(auth func(http.Handler) http.Handler) http.Handler {
	s.mount()
	h := http.Handler(s.mux)
	if auth != nil {
		h = auth(h)
	}
	return s.versioned(h)
}

// Start serves on l, authenticating every request with resolver. The routes
// must all be registered by then.
func (s *Server) Start(l *Listener, resolver TokenResolver) {
	s.mount()
	base, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.srv = &http.Server{
		Handler:           unhurried(s.versioned(Authenticate(resolver, s.logger, s.mux))),
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          slog.NewLogLogger(s.logger.Handler(), slog.LevelWarn),
		BaseContext:       func(net.Listener) context.Context { return base },
		ConnContext:       withPeer,
	}
	s.done = make(chan error, 1)
	go func() {
		err := s.srv.Serve(l)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		s.done <- err
	}()
}

// unhurried clears the write deadline an RPC left on its connection, which
// net/http itself doesn't: a request for anything but an RPC sets none.
func unhurried(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		next.ServeHTTP(w, r)
	})
}

type clientVersionKey struct{}

// clientVersion is the calling CLI's build, or "".
func clientVersion(ctx context.Context) string {
	v, _ := ctx.Value(clientVersionKey{}).(string)
	return v
}

// versioned tells every client the daemon's build and API version, and
// notes the client's build, so a body the daemon can't read can be blamed
// on skew.
func (s *Server) versioned(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(VersionHeader, s.version)
		w.Header().Set(APIVersionHeader, strconv.Itoa(s.api))
		w.Header().Set(RPCHeader, rpcPackage)
		ctx := context.WithValue(r.Context(), clientVersionKey{}, r.Header.Get(VersionHeader))
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// Stopping is closed once Stop has begun.
func (s *Server) Stopping() <-chan struct{} { return s.stopping }

// Stop stops accepting, waits for in-flight requests until ctx ends, then
// closes what's left, and returns once serving ended. Calling it again
// returns the first call's result.
func (s *Server) Stop(ctx context.Context) error {
	if s.srv == nil {
		return nil
	}
	s.stopOnce.Do(func() {
		close(s.stopping)
		s.cancel()
		err := s.srv.Shutdown(ctx)
		if err != nil {
			err = errors.Join(err, s.srv.Close())
		}
		s.stopErr = errors.Join(err, <-s.done)
	})
	return s.stopErr
}
