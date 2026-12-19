package control

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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

func TestDecodeJSONRefusesTrailingData(t *testing.T) {
	t.Parallel()
	var v struct {
		A int `json:"a"`
	}
	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{"a":1}{"a":2}`))
	assert.Error(t, DecodeJSON(req, &v))
	req = httptest.NewRequest(http.MethodPost, "/x", strings.NewReader("{\"a\":1}\n"))
	assert.NoError(t, DecodeJSON(req, &v), "a trailing newline is no second value")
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
		req := httptest.NewRequest(http.MethodGet, "/v1/artifacts/id/content", nil)
		req.Header["Authorization"] = values
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
	}
}
