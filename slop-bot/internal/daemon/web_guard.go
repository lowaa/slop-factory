package daemon

import (
	"crypto/subtle"
	"net/http"

	"github.com/lowaa/slop-factory/slop-bot/internal/control"
)

// webGuard is who may use the web listener. With web.token set, every page,
// file and call on it needs the token. A browser sends it as the password of
// its own login prompt (the name is ignored), which also covers what a script
// can't add a header to: a page load, an image, a WebSocket. A script may send
// it as a bearer token.
type webGuard struct{ token string }

func (g *webGuard) serve(next http.Handler, w http.ResponseWriter, r *http.Request) {
	// Without one there is no login. A gateway's own credential may still be
	// on the request, and isn't ours to judge.
	if g.token == "" || g.admits(r) {
		next.ServeHTTP(w, r)
		return
	}
	w.Header().Set("WWW-Authenticate", `Basic realm="slop-bot", charset="UTF-8"`)
	w.Header().Set("Cache-Control", "no-store")
	writeWebError(w, http.StatusUnauthorized, "unauthorized", "a valid token is required")
}

func (g *webGuard) admits(r *http.Request) bool {
	if len(r.Header.Values("Authorization")) != 1 {
		return false
	}
	if _, password, ok := r.BasicAuth(); ok {
		return g.isToken(password)
	}
	token, err := control.BearerToken(r)
	return err == nil && g.isToken(token)
}

// isToken takes the same time however much of s is right. Only the token's
// length can show, which is no help against a long random one.
func (g *webGuard) isToken(s string) bool {
	return subtle.ConstantTimeCompare([]byte(s), []byte(g.token)) == 1
}
