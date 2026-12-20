//go:build !cli_only

package webapi

import (
	"bytes"
	"crypto/rand"
	"embed"
	"net/http"
	"strings"
	"time"
)

const Bundled = true

//go:embed dist
var assets embed.FS

func serveApp(w http.ResponseWriter, r *http.Request, exposed bool) {
	path := r.URL.Path
	if path == "/" {
		path = "/index.html"
	}
	data, err := assets.ReadFile("dist" + path)
	if err != nil || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		http.NotFound(w, r)
		return
	}
	// The warning must survive even a failed first capabilities call.
	if exposed && path == "/index.html" {
		data = bytes.Replace(data, []byte(`<html `), []byte(`<html data-exposed="true" `), 1)
	}
	h := w.Header()
	if path == "/manifest.webmanifest" {
		h.Set("Content-Type", "application/manifest+json")
	}
	policy := "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; object-src 'none'; form-action 'none'"
	if path == "/index.html" {
		// xterm generates its cell geometry and palette at runtime.
		nonce := rand.Text()
		policy += "; style-src 'self' 'nonce-" + nonce + "'"
		data = bytes.Replace(data, []byte("<head>"), []byte(`<head><meta name="terminal-style" nonce="`+nonce+`">`), 1)
	}
	h.Set("Content-Security-Policy", policy)
	// A no-referrer document sends Origin: null on POST.
	h.Set("Referrer-Policy", "same-origin")
	if strings.HasPrefix(path, "/assets/") && r.URL.RawQuery == "" {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	http.ServeContent(w, r, path, time.Time{}, bytes.NewReader(data))
}

func (s *Server) AppAddr() string { return s.Addr() }
