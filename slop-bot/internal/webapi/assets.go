//go:build !cli_only

package webapi

import (
	"bytes"
	"embed"
	"net/http"
	"strings"
	"time"
)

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
	h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; object-src 'none'; form-action 'none'")
	// A no-referrer document sends Origin: null on POST.
	h.Set("Referrer-Policy", "same-origin")
	if strings.HasPrefix(path, "/assets/") && r.URL.RawQuery == "" {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	http.ServeContent(w, r, path, time.Time{}, bytes.NewReader(data))
}
