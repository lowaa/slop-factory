package webapi

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect/v2/connecthttp"
	"github.com/lowaa/go-server-kit/web/middleware"
	"github.com/lowaa/go-server-kit/web/rpc"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/chat"
	webv1 "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1/webv1connect"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/management"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/media"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/reads"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/terminal"
)

const (
	maxRequestBytes = 64 << 10
	// maxAnswerTime is longer than the page waits for a command, 15 seconds,
	// so that a slow one isn't cut off first.
	maxAnswerTime = 30 * time.Second
)

type service struct {
	*reads.Service
	*terminal.Terminals
	chats          *chat.Service
	retention      *Retention
	actions        *Actions
	files          *media.Service
	feed           Feed
	rpcs           *rpc.Server
	exposed        bool
	externalOrigin string
	// voice is where a page opened at an origin finds Slop Voice, or "".
	voice    func(origin string) string
	commands *management.Service
	control  func() http.Handler
	legacy   func() func(http.ResponseWriter, *http.Request) bool
	admit    func(http.Handler) http.Handler
	pages    func() []Page
}

func (s *service) GetCapabilities(ctx context.Context, _ *webv1.GetCapabilitiesRequest) (*webv1.GetCapabilitiesResponse, error) {
	return &webv1.GetCapabilitiesResponse{Healthy: s.feed.Health().Healthy(), Exposed: s.exposed, VoiceAddress: s.voiceAddress(ctx)}, nil
}

// openedAt is the context key of the origin a request was made to, as
// checkHost settled it.
type openedAt struct{}

func (s *service) voiceAddress(ctx context.Context) string {
	origin, _ := ctx.Value(openedAt{}).(string)
	if s.voice == nil {
		return ""
	}
	return s.voice(origin)
}

// newRPCs serves s's methods. Who may use the web app at all is settled before
// a request gets here (Server.Guard), so what each asks for is to come from
// the app's own page.
func newRPCs(s *service, logger *slog.Logger) *rpc.Server {
	srv, err := rpc.NewServer(&rpc.Config{
		Access:        func(protoreflect.MethodDescriptor) (*rpc.Rule, error) { return rpc.Authenticated(), nil },
		Authenticator: OwnPage{},
		Logger:        problems{logger.Handler()},
		Limits:        rpc.Limits{MaxMessage: maxRequestBytes, Handle: maxAnswerTime, Write: 15 * time.Second},
		// The page calls in JSON.
		AllowJSON: true,
	})
	must(err)
	c := srv.Connect()
	webv1connect.RegisterWebServiceHandler(c, s)
	webv1connect.RegisterManagementServiceHandler(c, s.commands)
	webv1connect.RegisterTicketContextServiceHandler(c, s.commands)
	webv1connect.RegisterSchedulingServiceHandler(c, s.commands)
	webv1connect.RegisterCapacityServiceHandler(c, s.commands)
	webv1connect.RegisterSettingsServiceHandler(c, s.commands)
	webv1connect.RegisterSharingServiceHandler(c, s.commands)
	webv1connect.RegisterMediaServiceHandler(c, s.files)
	webv1connect.RegisterChatServiceHandler(c, s.chats)
	webv1connect.RegisterRetentionServiceHandler(c, s.retention)
	return srv
}

// serveControl answers what under /api isn't the app's own.
func (s *service) serveControl(w http.ResponseWriter, r *http.Request) {
	if s.control != nil {
		if h := s.control(); h != nil {
			h.ServeHTTP(w, r)
			return
		}
	}
	http.NotFound(w, r)
}

// must is for the API's own set-up, which is the same for every daemon: every
// test that serves it would meet the error too.
func must(err error) {
	if err != nil {
		panic("webapi: " + err.Error())
	}
}

// apiMux serves the methods under /api. No answer is to be kept.
type apiMux struct{ mux *http.ServeMux }

// Handle implements connecthttp.ServeMux.
func (m apiMux) Handle(pattern string, next http.Handler) {
	m.mux.Handle("/api"+pattern, underAPI(next))
}

func underAPI(next http.Handler) http.Handler {
	return http.StripPrefix("/api", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	}))
}

var _ connecthttp.ServeMux = apiMux{}

// OwnPage admits the calls that the app's own page makes. There is no session
// to tell a user by, so another site's page must not be able to call at all.
type OwnPage struct{}

// Authenticate implements rpc.Authenticator.
func (OwnPage) Authenticate(ctx context.Context, call *rpc.Call) (context.Context, error) {
	if !ownOrigin(call.Headers("Origin"), call.Headers("Sec-Fetch-Site")) ||
		!slices.Equal(call.Headers("Connect-Protocol-Version"), []string{"1"}) {
		return nil, rpc.ErrCrossOrigin
	}
	return ctx, nil
}

// Anonymous implements rpc.Authenticator: no method is public.
func (OwnPage) Anonymous(context.Context, *rpc.Call) error { return rpc.ErrForbidden }

// problems leaves a log the calls that failed: the page polls, and what it is
// refused it shows.
type problems struct{ slog.Handler }

func (p problems) Enabled(ctx context.Context, l slog.Level) bool {
	return l >= slog.LevelWarn && p.Handler.Enabled(ctx, l)
}
func (p problems) WithAttrs(attrs []slog.Attr) slog.Handler {
	return problems{p.Handler.WithAttrs(attrs)}
}
func (p problems) WithGroup(name string) slog.Handler { return problems{p.Handler.WithGroup(name)} }

func handler(s *service, logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if s.legacy != nil {
			if legacy := s.legacy(); legacy != nil && legacy(w, r) {
				return
			}
		}
		if r.URL.Path == "/" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			s.serveRoot(w, r)
			return
		}
		s.serveApp(w, r)
	})
	s.rpcs = newRPCs(s, logger)
	must(s.rpcs.Mount(apiMux{mux}))
	mux.Handle("/api/", underAPI(http.HandlerFunc(s.serveControl)))
	s.files.Register(mux)
	mux.Handle("GET /terminal/{agent}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !browserOrigin(r) {
			http.Error(w, "same-origin required", http.StatusForbidden)
			return
		}
		s.Terminals.ServeHTTP(w, r)
	}))
	var admitted http.Handler = mux
	if s.admit != nil {
		admitted = s.admit(mux)
	}
	safe := middleware.Recover(checkHost(admitted, s.externalOrigin), logger.Handler(), middleware.WithPanicSites())
	return middleware.SecurityHeaders(safe, false)
}

// Pair each authority with exactly one scheme. Forwarded headers never
// participate. Route handlers decide when Origin may be absent.
func checkHost(next http.Handler, external string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		local, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
		expected := "http://" + r.Host
		if "https://"+r.Host == external {
			expected = external
		} else if !ok || !allowedHost(r.Host, local) {
			http.Error(w, "invalid host", http.StatusForbidden)
			return
		}
		if origins := r.Header.Values("Origin"); len(origins) > 0 && !slices.Equal(origins, []string{expected}) {
			http.Error(w, "invalid origin", http.StatusForbidden)
			return
		}
		if !ownFetch(r) {
			http.Error(w, "cross-site request", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), openedAt{}, expected)))
	})
}

// ownFetch refuses what a browser says another site's page asked for, our
// other address's included. A link to a page here is no such request. Browsers
// leave the metadata out over plain HTTP to a network address.
func ownFetch(r *http.Request) bool {
	site := r.Header.Values("Sec-Fetch-Site")
	if sameOrigin(site) || slices.Equal(site, []string{"none"}) {
		return true
	}
	return r.Method == http.MethodGet && slices.Equal(r.Header.Values("Sec-Fetch-Mode"), []string{"navigate"}) &&
		slices.Equal(r.Header.Values("Sec-Fetch-Dest"), []string{"document"})
}

func allowedHost(host string, local *net.TCPAddr) bool {
	ip := local.String()
	name := "localhost:" + strconv.Itoa(local.Port)
	if local.Port == 80 {
		ip = strings.TrimSuffix(ip, ":80")
		name = "localhost"
	}
	return host == ip || (local.IP.IsLoopback() && host == name)
}

func browserOrigin(r *http.Request) bool {
	return ownOrigin(r.Header.Values("Origin"), r.Header.Values("Sec-Fetch-Site"))
}

// ownOrigin is a request with one Origin, which checkHost has compared with
// its Host, that no browser says came from elsewhere.
func ownOrigin(origins, site []string) bool {
	return len(origins) == 1 && sameOrigin(site)
}

func sameOrigin(site []string) bool {
	return len(site) == 0 || slices.Equal(site, []string{"same-origin"})
}
