package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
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

// An attachment is sent base64 in JSON and can be megabytes, so its route
// raises the body bound beyond the default one; the limit must reach both
// the legacy JSON path and the RPC path.
func TestAUploadRouteDecodesBodiesLargerThanTheDefaultLimit(t *testing.T) {
	t.Parallel()
	s := NewServer(&ServerOptions{Logger: quiet})
	Handle(s, api.UploadAttachmentRoute, func(_ *Request, in *api.NewImage) (*api.Image, error) {
		return &api.Image{ID: "abc", URL: "/v1/attachments/abc.png", Name: in.Filename, ContentType: in.ContentType, Size: len(in.Data)}, nil
	})
	ts := httptest.NewServer(s.Handler(nil))
	defer ts.Close()

	body, err := json.Marshal(api.NewImage{Filename: "big.png", ContentType: "image/png", Data: strings.Repeat("A", 2<<20)})
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/v1/attachments", bytes.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(APIVersionHeader, strconv.Itoa(api.Version))
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var got api.Image
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&got))
	assert.Equal(t, 2<<20, got.Size)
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
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		req.Header["Authorization"] = values
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
	}
}

type deadlines struct {
	*httptest.ResponseRecorder
	read, write time.Time
}

func (d *deadlines) SetReadDeadline(t time.Time) error  { d.read = t; return nil }
func (d *deadlines) SetWriteDeadline(t time.Time) error { d.write = t; return nil }

// The web listener gives a small request seconds; a phone sending an image
// needs minutes. A route that sets no time of its own keeps the listener's.
func TestARoutesTimeoutReplacesTheListeners(t *testing.T) {
	t.Parallel()
	s := NewServer(&ServerOptions{Logger: quiet})
	Handle(s, api.UploadAttachmentRoute, func(*Request, *api.NewImage) (*api.Image, error) { return &api.Image{}, nil })
	Handle(s, api.TellRoute, func(*Request, *api.Tell) (*api.Told, error) { return &api.Told{}, nil })
	call := func(path string) *deadlines {
		w := &deadlines{ResponseRecorder: httptest.NewRecorder()}
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}"))
		req.Header.Set(APIVersionHeader, strconv.Itoa(api.Version))
		s.Handler(nil).ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		return w
	}
	before := time.Now()
	up := call("/v1/attachments")
	assert.False(t, up.read.Before(before.Add(api.TransferTimeout)), "read by %s", up.read)
	assert.False(t, up.write.Before(before.Add(api.TransferTimeout)), "written by %s", up.write)
	small := call("/v1/tell")
	assert.Zero(t, small.read)
	assert.Zero(t, small.write)
}
