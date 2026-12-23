package daemon

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/logx"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// webGuard is who may use the web listener. With web.token set, every page,
// file and call on it needs the token. A browser sends it as the password of
// its own login prompt (the name is ignored), which also covers what a script
// can't add a header to: a page load, an image, a WebSocket. The kanban API
// takes it as a bearer token too, and takes a live agent's token as that
// agent.
type webGuard struct {
	token  string
	agents control.TokenResolver
	logger *slog.Logger
}

func (g *webGuard) serve(next http.Handler, w http.ResponseWriter, r *http.Request) {
	kanban := r.URL.Path == "/kanban/v1" || strings.HasPrefix(r.URL.Path, "/kanban/v1/")
	if g.token == "" && !kanban {
		// No login, and nothing here tells callers apart. A gateway's own
		// credential may still be on the request, and isn't ours to judge.
		next.ServeHTTP(w, r)
		return
	}
	p, err := g.principal(r, kanban)
	switch {
	case errors.Is(err, control.ErrUnknownToken):
		// Only a page's challenge opens the browser's prompt. The kanban UI
		// asks for the token itself.
		challenge := `Basic realm="slop-bot", charset="UTF-8"`
		if kanban {
			challenge = `Bearer realm="slop-bot"`
		}
		w.Header().Set("WWW-Authenticate", challenge)
		w.Header().Set("Cache-Control", "no-store")
		writeWebError(w, http.StatusUnauthorized, "unauthorized", "a valid token is required")
	case err != nil:
		g.logger.Warn("web: looking up a bearer token", logx.Err, err)
		writeWebError(w, http.StatusInternalServerError, "internal", "could not check the token")
	default:
		next.ServeHTTP(w, r.WithContext(control.WithPrincipal(r.Context(), p)))
	}
}

// principal is who r is from. Only a request without an Authorization header
// is the user's unproven, and only while no token is configured: a malformed
// one may be an agent's.
func (g *webGuard) principal(r *http.Request, kanban bool) (ident.Principal, error) {
	headers := r.Header.Values("Authorization")
	if len(headers) == 0 && g.token == "" {
		return ident.UserPrincipal(), nil
	}
	if _, password, ok := r.BasicAuth(); ok && len(headers) == 1 && g.isToken(password) {
		return ident.UserPrincipal(), nil
	}
	token, err := control.BearerToken(r)
	switch {
	case err != nil:
		return ident.Principal{}, err
	case g.isToken(token):
		return ident.UserPrincipal(), nil
	case !kanban:
		return ident.Principal{}, control.ErrUnknownToken
	}
	return g.agents.AgentForTokenHash(r.Context(), control.HashToken(token))
}

// isToken compares digests, so the time taken says nothing of the token, its
// length included.
func (g *webGuard) isToken(s string) bool {
	got, want := sha256.Sum256([]byte(s)), sha256.Sum256([]byte(g.token))
	return g.token != "" && subtle.ConstantTimeCompare(got[:], want[:]) == 1
}
