package server_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/server"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
)

type health func() *service.Readiness

func (h health) Readiness(context.Context) *service.Readiness { return h() }

func get(t *testing.T, h http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), method, path, nil))
	return w
}

func TestRoutes(t *testing.T) {
	t.Parallel()
	answer := &service.Readiness{Components: map[config.Kind]*service.Component{
		config.Synthesis: {State: service.Failed, Reason: provider.ReasonTimeout},
	}}
	h := server.New(health(func() *service.Readiness { return answer }), http.NotFoundHandler(), http.NotFoundHandler(), slog.DiscardHandler)
	assert.Equal(t, http.StatusOK, get(t, h, http.MethodGet, "/healthz").Code)
	w := get(t, h, http.MethodGet, "/readyz")
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.JSONEq(t, `{"ready":false,"components":{"synthesis":{"state":"failed","reason":"timeout"}}}`, w.Body.String())
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	answer.Ready = true
	assert.Equal(t, http.StatusOK, get(t, h, http.MethodGet, "/readyz").Code)
	assert.Equal(t, http.StatusMethodNotAllowed, get(t, h, http.MethodPost, "/readyz").Code)
	assert.Equal(t, http.StatusNotFound, get(t, h, http.MethodGet, "/").Code)
}

func TestAPanicsValueIsntLogged(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	h := server.New(health(func() *service.Readiness { panic("MARKER") }), http.NotFoundHandler(), http.NotFoundHandler(), slog.NewTextHandler(&logs, nil))
	assert.Equal(t, http.StatusInternalServerError, get(t, h, http.MethodGet, "/readyz").Code)
	assert.Contains(t, logs.String(), "panic recovered")
	assert.NotContains(t, logs.String(), "MARKER")
}
