package control

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

type failingResolver struct{ err error }

func (f failingResolver) AgentForTokenHash(context.Context, string) (ident.Principal, error) {
	return ident.Principal{}, f.err
}

// A token that can't be looked up is the daemon failing, not the token
// being bad: a 401 would send the merge guard's hooks down their offline
// path for a passing database error.
func TestATokenLookupFailureIsUnavailableNotUnauthorised(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err  error
		want int
	}{
		{ErrUnknownToken, http.StatusUnauthorized},
		{errors.New("database is locked"), http.StatusServiceUnavailable},
	} {
		h := Authenticate(failingResolver{tc.err}, quiet, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			t.Error("the handler ran")
		}))
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		req.Header.Set("Authorization", "Bearer tok")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		assert.Equal(t, tc.want, rec.Code, "%v", tc.err)
		// Refused before any route, it is still one request the log can
		// find by its id.
		var eb ErrorBody
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &eb))
		assert.NotEmpty(t, eb.RequestID, "%v", tc.err)
		assert.Equal(t, eb.RequestID, rec.Header().Get(RequestIDHeader))
	}
}

// The socket never exists at its path with the process's umask applied:
// it is bound out of reach and only moved into place once it is 0600.
func TestTheSocketIsNeverReachableBeforeItIsOwnerOnly(t *testing.T) {
	t.Parallel()
	sock := filepath.Join(shortDir(t), "run", "s.sock")
	var seen bool
	l, err := listen(sock, quiet, func() {
		seen = true
		fi, err := os.Lstat(sock)
		if err == nil {
			assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm(), "the socket is at its path before it is secured")
		}
	})
	require.NoError(t, err)
	defer func() { _ = l.Close() }()
	assert.True(t, seen)
	fi, err := os.Lstat(sock)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
}

func TestMalformedCredentialsNeverGrantUserAccess(t *testing.T) {
	t.Parallel()
	h := Authenticate(failingResolver{ErrUnknownToken}, quiet, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("request with credentials reached a user route")
	}))
	for _, values := range [][]string{{""}, {"Bearer "}, {"bearer invalid"}, {"invalid", "Bearer token"}} {
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		req.Header["Authorization"] = values
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
	}
}

// acceptingResolver resolves every token to p, so a refusal can only come
// from Authenticate itself.
type acceptingResolver struct{ p ident.Principal }

func (a acceptingResolver) AgentForTokenHash(context.Context, string) (ident.Principal, error) {
	return a.p, nil
}

// A store that answers a token with the user, or with a principal that is
// nobody, must not hand the caller the user's rights.
func TestATokenThatResolvesToTheUserOrNobodyIsRefused(t *testing.T) {
	t.Parallel()
	for name, p := range map[string]ident.Principal{
		"user":                   ident.UserPrincipal(),
		"nobody":                 {},
		"agent without a ticket": {Kind: ident.Agent, Agent: "a1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := Authenticate(acceptingResolver{p}, quiet, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				t.Error("a token resolving to the user or nobody reached a route")
			}))
			req := httptest.NewRequest(http.MethodGet, "/x", nil)
			req.Header.Set("Authorization", "Bearer tok")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			assert.Equal(t, http.StatusUnauthorized, rec.Code)
		})
	}
}

// The header's shape is checked before the token is looked up: even a store
// that would accept any token never sees a malformed or duplicated one.
func TestAMalformedCredentialIsRefusedBeforeItIsLookedUp(t *testing.T) {
	t.Parallel()
	agent := ident.AgentPrincipal("a1", "t1")
	refused := Authenticate(acceptingResolver{agent}, quiet, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("a malformed credential reached a route")
	}))
	for _, values := range [][]string{{"Bearer a", "Bearer b"}, {"Basic tok"}, {"Bearer "}, {"tok"}} {
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		req.Header["Authorization"] = values
		rec := httptest.NewRecorder()
		refused.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusUnauthorized, rec.Code, "%q", values)
	}

	for _, value := range []string{"Bearer tok", "bearer tok"} {
		var got ident.Principal
		h := Authenticate(acceptingResolver{agent}, quiet, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = PrincipalFrom(r.Context())
			w.WriteHeader(http.StatusNoContent)
		}))
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		req.Header.Set("Authorization", value)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusNoContent, rec.Code, value)
		assert.Equal(t, agent, got, value)
	}
}
