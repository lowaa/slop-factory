package voiceapi

import (
	"net/http"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
)

// guard lets through only requests from the listed pages. With no secret
// this is all that stops another website from using a visitor's browser to
// reach the service, so a request that doesn't say where it is from is
// refused as well, which Connect alone would allow.
type guard struct {
	allowed map[string]bool
	next    http.Handler
}

func newGuard(origins []config.Origin, next http.Handler) *guard {
	g := &guard{allowed: map[string]bool{}, next: next}
	for _, o := range origins {
		g.allowed[string(o)] = true
	}
	return g
}

func (g *guard) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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
		h.Set("Access-Control-Allow-Headers", "Content-Type, Connect-Protocol-Version, Connect-Timeout-Ms")
		h.Set("Access-Control-Max-Age", "600")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	g.next.ServeHTTP(w, r)
}
