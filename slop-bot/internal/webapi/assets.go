//go:build !cli_only

package webapi

import (
	"bytes"
	"crypto/rand"
	"embed"
	"io/fs"
	"net/http"
	"strings"
	"time"
)

const Bundled = true

//go:embed dist
var assets embed.FS

//go:embed kanban_dist
var kanbanAssets embed.FS

var consoleFiles = newStaticFiles(subtree(assets, "dist"), gzipped, consoleDocument, landingDocument)

// KanbanFiles is the kanban page's build.
func KanbanFiles() fs.FS {
	return subtree(kanbanAssets, "kanban_dist")
}

func subtree(files fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(files, dir)
	must(err)
	return sub
}

// The two documents are only served at their own routes: the management
// page's router expects consolePath as its base, and the landing page at /
// is chosen by serveRoot.
const (
	consoleDocument = "/index.html"
	landingDocument = "/landing.html"
)

func (s *service) serveApp(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case consolePath:
		s.serveAsset(w, r, consoleDocument)
	case strings.TrimSuffix(consolePath, "/"):
		http.Redirect(w, r, withQuery(consolePath, r), http.StatusMovedPermanently) // #nosec G710 -- a fixed path on this origin; only the query is the request's
	case consoleDocument, landingDocument:
		http.NotFound(w, r)
	default:
		s.serveAsset(w, r, r.URL.Path)
	}
}

func (s *service) serveLanding(w http.ResponseWriter, r *http.Request) {
	s.serveAsset(w, r, landingDocument)
}

func (s *service) serveAsset(w http.ResponseWriter, r *http.Request, path string) {
	document := path == consoleDocument || path == landingDocument
	file := consoleFiles[path]
	if (file == nil && !document) || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		http.NotFound(w, r)
		return
	}
	var data []byte
	if document {
		var err error
		data, err = assets.ReadFile("dist" + path)
		must(err)
	}
	// The warning must survive even a failed first capabilities call.
	if s.exposed && document {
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
	if voice := s.voiceAddress(r.Context()); voice != "" && document {
		// Its WebSocket has a scheme of its own: http and https become ws and wss.
		policy += "; connect-src 'self' " + voice + " ws" + strings.TrimPrefix(voice, "http")
	}
	h.Set("Content-Security-Policy", policy)
	// A no-referrer document sends Origin: null on POST.
	h.Set("Referrer-Policy", "same-origin")
	if strings.HasPrefix(path, "/assets/") && r.URL.RawQuery == "" {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	if !document {
		file.serve(w, r, path)
		return
	}
	http.ServeContent(w, r, path, time.Time{}, bytes.NewReader(data))
}

func (s *Server) AppAddr() string { return s.Addr() }
