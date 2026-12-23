package control

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/logx"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// ErrUnknownToken is a token no live agent holds: a stale token from an
// ended agent, or a made-up one. It is refused, never treated as the user.
var ErrUnknownToken = errors.New("control: unknown agent token")

var errLookupFailed = errors.New("control: the daemon couldn't check the agent token; try again")

// TokenResolver finds the agent a token belongs to, by the token's hash. A
// token no live agent holds is ErrUnknownToken; any other error is the
// lookup failing.
type TokenResolver interface {
	AgentForTokenHash(ctx context.Context, hash string) (ident.Principal, error)
}

// NewToken makes an agent token: 32 random bytes, URL-safe.
func NewToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// HashToken is what state.db stores instead of the token itself.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// AgentTokens issues agents' tokens: agents.Credentials, as the daemon
// injects it.
type AgentTokens struct{}

// Issue is a new agent token and the hash state.db keeps of it.
func (AgentTokens) Issue() (token, hash string, err error) {
	if token, err = NewToken(); err != nil {
		return "", "", err
	}
	return token, HashToken(token), nil
}

type principalKey struct{}

// WithPrincipal stores who is calling in ctx.
func WithPrincipal(ctx context.Context, p ident.Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// PrincipalFrom returns who is calling. Handlers only run behind Authenticate,
// so a missing principal is a wiring bug and is reported as the zero
// (invalid) principal, which every permission check refuses.
func PrincipalFrom(ctx context.Context) ident.Principal {
	p, _ := ctx.Value(principalKey{}).(ident.Principal)
	return p
}

// Authenticate resolves each request's principal: no token is the user, and
// a token must belong to a live agent.
//
// This tells a confused agent apart from the user; it is not a security
// boundary. An agent runs as the user's uid and can drop its token. The
// user accepted that risk (design doc, "Control socket").
func Authenticate(resolver TokenResolver, logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.Header.Values("Authorization")) == 0 {
			next.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), ident.UserPrincipal())))
			return
		}
		p, err := resolveBearer(r, resolver)
		switch {
		case errors.Is(err, ErrUnknownToken) || (err == nil && (!p.Valid() || p.IsUser())):
			id := newRequestID()
			w.Header().Set(RequestIDHeader, id)
			logger.Info("control: request refused", logx.Route, r.Method+" "+r.URL.Path, logx.RequestID, id,
				logx.Status, unknownTokenCode.Status, logx.Code, unknownTokenCode.Code)
			writeRefusal(w, r, &unknownTokenCode, ErrUnknownToken.Error(), id)
			return
		case err != nil:
			// Not the token's fault: a 401 would have the merge guard's hooks
			// take their offline path over a passing database error.
			id := newRequestID()
			w.Header().Set(RequestIDHeader, id)
			logger.Warn("control: looking up an agent token", logx.RequestID, id, logx.Err, err)
			writeRefusal(w, r, &lookupFailedCode, errLookupFailed.Error(), id)
			return
		}
		next.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), p)))
	})
}

func resolveBearer(r *http.Request, resolver TokenResolver) (ident.Principal, error) {
	token, err := BearerToken(r)
	if err != nil {
		return ident.Principal{}, err
	}
	return resolver.AgentForTokenHash(r.Context(), HashToken(token))
}

// BearerToken is the token of r's one Authorization header. Only an absent
// header identifies the user: a malformed or duplicated worker credential
// must never grant access to what only the user may do, so it is
// ErrUnknownToken.
func BearerToken(r *http.Request) (string, error) {
	headers := r.Header.Values("Authorization")
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if len(headers) != 1 || !ok || !strings.EqualFold(scheme, "Bearer") || token == "" {
		return "", ErrUnknownToken
	}
	return token, nil
}
