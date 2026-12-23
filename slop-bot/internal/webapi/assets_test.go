//go:build !cli_only

package webapi

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPackagedShell(t *testing.T) {
	t.Parallel()
	h := handler(&service{feed: &feed{}}, slog.New(slog.DiscardHandler))
	get := func(path string) *httptest.ResponseRecorder {
		r := browserRequest(t, "")
		r.Method = http.MethodGet
		r.URL.Path = path
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	assert.NotContains(t, get("/manage/").Body.String(), "data-exposed")
	assert.Equal(t, "application/manifest+json", get("/manifest.webmanifest").Header().Get("Content-Type"))
	h = handler(&service{feed: &feed{}, exposed: true}, slog.New(slog.DiscardHandler))
	index := get("/manage/")
	assert.Contains(t, index.Body.String(), `data-exposed="true"`)
	require.Equal(t, http.StatusOK, index.Code)
	assert.Contains(t, index.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'")
	nonce := regexp.MustCompile(`<meta name="terminal-style" nonce="([A-Z2-7]+)">`).FindStringSubmatch(index.Body.String())
	require.Len(t, nonce, 2)
	assert.Contains(t, index.Header().Get("Content-Security-Policy"), "style-src 'self' 'nonce-"+nonce[1]+"'")
	assert.NotContains(t, get("/manage/").Body.String(), nonce[1])
	assets := regexp.MustCompile(`/assets/[^"]+`).FindAllString(index.Body.String(), -1)
	require.GreaterOrEqual(t, len(assets), 2)
	for _, path := range assets {
		w := get(path)
		assert.Equal(t, http.StatusOK, w.Code)
		assert.Contains(t, w.Header().Get("Cache-Control"), "immutable")
		assert.Contains(t, get("/worker.js").Body.String(), path[1:])
	}
	for _, path := range []string{"/", "/manage/", "/manifest.webmanifest", "/worker.js", "/icon.svg", "/icon_192.png"} {
		w := get(path)
		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	}
	for _, path := range []string{"/api/test", "/media/private", "/terminal/ws", "/.gitattributes", "/assets/", "/assets/stale.js"} {
		assert.Equal(t, http.StatusNotFound, get(path).Code)
	}
}
