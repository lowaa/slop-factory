// Package originguard keeps other websites out of an API that browsers call.
package originguard

import (
	"net/http"
	"strings"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
)

// Guard lets through only requests from the listed pages. With no secret
// this is all that stops another website from using a visitor's browser to
// reach the service, so a request that doesn't say where it is from is
// refused as well, which Connect alone would allow.
type Guard struct {
	allowed map[string]bool
	headers string
	next    http.Handler
}

// New guards next. A page may send headers besides those that every call has.
func New(origins []config.Origin, next http.Handler, headers ...string) *Guard {
	g := &Guard{
		allowed: map[string]bool{}, next: next,
		headers: strings.Join(append([]string{"Content-Type", "Connect-Protocol-Version", "Connect-Timeout-Ms"}, headers...), ", "),
	}
	for _, o := range origins {
		g.allowed[string(o)] = true
	}
	return g
}

// ServeHTTP implements http.Handler.
func (g *Guard) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Add("Vary", "Origin")
	origins := r.Header.Values("Origin")
	if len(origins) != 1 || !g.allowed[origins[0]] {
		http.Error(w, "this page's address isn't in slop-voice's allowed_origins", http.StatusForbidden)
		return
	}
	// Console may be on another port, which to a browser is another site.
	h.Set("Access-Control-Allow-Origin", origins[0])
	if r.Method == http.MethodOptions {
		h.Set("Access-Control-Allow-Methods", http.MethodPost)
		h.Set("Access-Control-Allow-Headers", g.headers)
		h.Set("Access-Control-Max-Age", "600")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	g.next.ServeHTTP(w, r)
}
