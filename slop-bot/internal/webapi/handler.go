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

	"connectrpc.com/connect"
	"github.com/lowaa/go-server-kit/web/middleware"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/chat"
	webv1 "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1/webv1connect"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/management"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/media"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/reads"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/terminal"
)

const maxRequestBytes = 64 << 10

type service struct {
	*reads.Service
	*terminal.Terminals
	chats          *chat.Service
	retention      *Retention
	actions        *Actions
	files          *media.Service
	feed           Feed
	exposed        bool
	externalOrigin string
	commands       *management.Service
	legacy         func() func(http.ResponseWriter, *http.Request) bool
	admit          func(http.Handler) http.Handler
	pages          func() []Page
}

func (s *service) GetCapabilities(context.Context, *connect.Request[webv1.GetCapabilitiesRequest]) (*connect.Response[webv1.GetCapabilitiesResponse], error) {
	return connect.NewResponse(&webv1.GetCapabilitiesResponse{Healthy: s.feed.Health().Healthy(), Exposed: s.exposed}), nil
}

func handler(s *service, logger *slog.Logger) http.Handler {
	limit := connect.WithReadMaxBytes(maxRequestBytes)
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
		serveApp(w, r, s.exposed)
	})
	register := func(path string, rpc http.Handler) {
		mux.Handle("/api"+path, http.StripPrefix("/api", protectRPC(rpc)))
	}
	register(webv1connect.NewWebServiceHandler(s, limit))
	register(webv1connect.NewManagementServiceHandler(s.commands, limit))
	register(webv1connect.NewTicketContextServiceHandler(s.commands, limit))
	register(webv1connect.NewSchedulingServiceHandler(s.commands, limit))
	register(webv1connect.NewCapacityServiceHandler(s.commands, limit))
	register(webv1connect.NewSettingsServiceHandler(s.commands, limit))
	register(webv1connect.NewSharingServiceHandler(s.commands, limit))
	register(webv1connect.NewMediaServiceHandler(s.files, limit))
	register(webv1connect.NewChatServiceHandler(s.chats, limit))
	register(webv1connect.NewRetentionServiceHandler(s.retention, limit))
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
		next.ServeHTTP(w, r)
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
	return len(r.Header.Values("Origin")) == 1 && sameOrigin(r.Header.Values("Sec-Fetch-Site"))
}

func protectRPC(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		if !browserOrigin(r) ||
			!slices.Equal(r.Header.Values("Connect-Protocol-Version"), []string{"1"}) {
			http.Error(w, "same-origin Connect request required", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		switch r.URL.Path {
		case webv1connect.WebServiceFollowActivityProcedure, webv1connect.WebServiceFollowTranscriptProcedure, webv1connect.ChatServiceFollowChatProcedure:
			w = streamWriter{w}
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
		next.ServeHTTP(w, r)
	})
}

func sameOrigin(site []string) bool {
	return len(site) == 0 || slices.Equal(site, []string{"same-origin"})
}

// A healthy stream can outlive the server's unary write deadline.
// Each write still has a finite budget, including a blocked flush.
type streamWriter struct{ http.ResponseWriter }

func (w streamWriter) Write(b []byte) (int, error) {
	if err := http.NewResponseController(w.ResponseWriter).SetWriteDeadline(time.Now().Add(15 * time.Second)); err != nil {
		return 0, err
	}
	return w.ResponseWriter.Write(b)
}

func (w streamWriter) Flush() { _ = http.NewResponseController(w.ResponseWriter).Flush() }
