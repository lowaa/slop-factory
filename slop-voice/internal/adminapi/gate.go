package adminapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"

	"github.com/lowaa/go-server-kit/web/rpc"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
)

// gate decides who may administer. docs/administration.md has the rules, and
// the order they go in: an answer never tells whether a key that was sent in
// the clear was the right one.
type gate struct {
	on   bool
	want [sha256.Size]byte
}

func newGate(secret content.Text) *gate {
	return &gate{on: !secret.Empty(), want: sha256.Sum256([]byte(secret.Reveal()))}
}

// Authenticate implements rpc.Authenticator.
func (g *gate) Authenticate(ctx context.Context, call *rpc.Call) (context.Context, error) {
	if !g.on {
		return nil, errOff
	}
	if private, _ := ctx.Value(privateKey{}).(bool); !private {
		return nil, errInsecure
	}
	given := call.Headers(SecretHeader)
	if len(given) != 1 {
		return nil, rpc.ErrUnauthenticated
	}
	sum := sha256.Sum256([]byte(given[0]))
	if subtle.ConstantTimeCompare(sum[:], g.want[:]) != 1 {
		return nil, rpc.ErrUnauthenticated
	}
	return ctx, nil
}

// Anonymous implements rpc.Authenticator. No method is public.
func (*gate) Anonymous(context.Context, *rpc.Call) error { return rpc.ErrForbidden }

// privateKey is the context's word on whether nobody on the way could have
// read or changed the request. Without it, somebody could.
type privateKey struct{}

func markPrivate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), privateKey{}, isPrivate(r))))
	})
}

// isPrivate reports whether r came over HTTPS or never left this machine.
// There is no HTTPS here: a proxy on this machine, such as Tailscale Serve,
// has it, and says in a header what it was itself called with.
func isPrivate(r *http.Request) bool {
	from, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !from.Addr().Unmap().IsLoopback() {
		return false
	}
	if len(r.Header.Values("Tailscale-Funnel-Request")) > 0 { // from the internet
		return false
	}
	if proxied(r.Header) {
		if scheme := r.Header.Values("X-Forwarded-Proto"); len(scheme) != 1 || scheme[0] != "https" {
			return false
		}
	}
	return privatePage(r.Header.Get("Origin"))
}

func proxied(h http.Header) bool {
	for name := range h {
		if name == "Forwarded" || strings.HasPrefix(name, "X-Forwarded-") {
			return true
		}
	}
	return false
}

// privatePage reports whether the page itself can't have been changed on its
// way to the browser.
func privatePage(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		ip := net.ParseIP(u.Hostname())
		return u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())
	}
	return false
}
