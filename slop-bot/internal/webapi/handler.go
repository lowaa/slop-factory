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
	webv1 "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1/webv1connect"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/media"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/reads"
)

const maxRequestBytes = 64 << 10

type service struct {
	*reads.Service
	files   *media.Service
	feed    Feed
	exposed bool
}

func (s *service) GetCapabilities(context.Context, *connect.Request[webv1.GetCapabilitiesRequest]) (*connect.Response[webv1.GetCapabilitiesResponse], error) {
	return connect.NewResponse(&webv1.GetCapabilitiesResponse{Healthy: s.feed.Health().Healthy(), Exposed: s.exposed}), nil
}

func handler(s *service, logger *slog.Logger) http.Handler {
	path, rpc := webv1connect.NewWebServiceHandler(s, connect.WithReadMaxBytes(maxRequestBytes))
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { serveApp(w, r, s.exposed) })
	mux.Handle("/api"+path, http.StripPrefix("/api", protectRPC(rpc)))
	path, rpc = webv1connect.NewMediaServiceHandler(s.files, connect.WithReadMaxBytes(maxRequestBytes))
	mux.Handle("/api"+path, http.StripPrefix("/api", protectRPC(rpc)))
	s.files.Register(mux)
	safe := middleware.Recover(checkHost(mux), logger.Handler(), middleware.WithPanicSites())
	return middleware.SecurityHeaders(safe, false)
}

// Even on wildcard binds, only accept the destination of this connection.
// Never trust a DNS name or proxy headers to establish the browser origin.
func checkHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		local, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
		if !ok || !allowedHost(r.Host, local) {
			http.Error(w, "invalid host", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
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

func protectRPC(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		if !slices.Equal(r.Header.Values("Origin"), []string{"http://" + r.Host}) ||
			!slices.Equal(r.Header.Values("Connect-Protocol-Version"), []string{"1"}) ||
			!sameOrigin(r.Header.Values("Sec-Fetch-Site")) {
			http.Error(w, "same-origin Connect request required", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		switch r.URL.Path {
		case webv1connect.WebServiceFollowActivityProcedure, webv1connect.WebServiceFollowTranscriptProcedure:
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
