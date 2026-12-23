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

// The two documents are only served at their own routes: the management
// page's router expects consolePath as its base, and the landing page at /
// is chosen by serveRoot.
const (
	consoleDocument = "/index.html"
	landingDocument = "/landing.html"
)

func serveApp(w http.ResponseWriter, r *http.Request, exposed bool) {
	switch r.URL.Path {
	case consolePath:
		serveAsset(w, r, consoleDocument, exposed)
	case strings.TrimSuffix(consolePath, "/"):
		http.Redirect(w, r, withQuery(consolePath, r), http.StatusMovedPermanently) // #nosec G710 -- a fixed path on this origin; only the query is the request's
	case consoleDocument, landingDocument:
		http.NotFound(w, r)
	default:
		serveAsset(w, r, r.URL.Path, exposed)
	}
}

func serveLanding(w http.ResponseWriter, r *http.Request, exposed bool) {
	serveAsset(w, r, landingDocument, exposed)
}

func serveAsset(w http.ResponseWriter, r *http.Request, path string, exposed bool) {
	data, err := assets.ReadFile("dist" + path)
	if err != nil || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		http.NotFound(w, r)
		return
	}
	document := path == consoleDocument || path == landingDocument
	// The warning must survive even a failed first capabilities call.
	if exposed && document {
		data = bytes.Replace(data, []byte(`<html `), []byte(`<html data-exposed="true" `), 1)
	}
	h := w.Header()
	if path == "/manifest.webmanifest" {
		h.Set("Content-Type", "application/manifest+json")
	}
	policy := "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; object-src 'none'; form-action 'none'"
	if path == consoleDocument {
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
