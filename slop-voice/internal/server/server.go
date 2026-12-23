// Package server is Slop Voice's HTTP side. For now it only says how the
// service is.
package server

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/lowaa/go-server-kit/web/httpx"
	"github.com/lowaa/go-server-kit/web/middleware"

	"github.com/lowaa/slop-factory/slop-voice/internal/service"
)

// Health says whether voice can be offered.
type Health interface {
	Readiness(ctx context.Context) *service.Readiness
}

// New is the service's routes. They are open to whoever can connect, so
// they say nothing private.
func New(h Health, log slog.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ready := h.Readiness(r.Context())
		status := http.StatusOK
		if !ready.Ready {
			status = http.StatusServiceUnavailable
		}
		httpx.WriteJSON(w, status, ready)
	})
	return middleware.SecurityHeaders(middleware.Recover(mux, log, middleware.WithPanicSites()), false)
}
