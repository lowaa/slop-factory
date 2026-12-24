package control

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	kitrpc "github.com/lowaa/go-server-kit/web/rpc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// everyone admits every call.
type everyone struct{}

func (everyone) Authenticate(ctx context.Context, _ *kitrpc.Call) (context.Context, error) {
	return ctx, nil
}
func (everyone) Anonymous(context.Context, *kitrpc.Call) error { return kitrpc.ErrForbidden }

const streamWrite = 7 * time.Second

func webOf(s *Server, procedures ...string) http.Handler {
	return s.Web(&WebOptions{Procedures: procedures, Authenticator: everyone{}, StreamWrite: streamWrite})
}

// deadlines is an answer that keeps the deadlines it was given.
type deadlines struct {
	*httptest.ResponseRecorder
	read, write []time.Time
}

func (d *deadlines) SetReadDeadline(t time.Time) error  { d.read = append(d.read, t); return nil }
func (d *deadlines) SetWriteDeadline(t time.Time) error { d.write = append(d.write, t); return nil }

func post(h http.Handler, procedure, contentType, body string, by ident.Principal) *deadlines {
	w := &deadlines{ResponseRecorder: httptest.NewRecorder()}
	req := httptest.NewRequest(http.MethodPost, procedure, strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	h.ServeHTTP(w, req.WithContext(WithPrincipal(req.Context(), by)))
	return w
}

const unaryJSON = "application/json"

func TestAWebServesOnlyTheCallsItNames(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
	web := webOf(ts.s, echoRoute.RPC.Procedure())
	got := post(web, echoRoute.RPC.Procedure(), unaryJSON, `{"text":"hi"}`, ident.UserPrincipal())
	assert.Equal(t, http.StatusOK, got.Code, "with no API version: the page comes with the daemon")
	assert.JSONEq(t, `{"text":"hi"}`, got.Body.String())
	assert.NotEmpty(t, got.Header().Get(RequestIDHeader))
	assert.Equal(t, http.StatusNotFound, post(web, mineRoute.RPC.Procedure(), unaryJSON, `{}`, ident.UserPrincipal()).Code)
	assert.Panics(t, func() { webOf(ts.s, newRoute.RPC.Procedure()) }, "a call the daemon doesn't have")
}

func TestAWebHoldsCallsToTheirPolicy(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
	web := webOf(ts.s, mineRoute.RPC.Procedure(), theirsRoute.RPC.Procedure())
	agent := ident.AgentPrincipal("a1", "7")
	for _, tc := range []struct {
		procedure string
		by        ident.Principal
	}{{mineRoute.RPC.Procedure(), agent}, {theirsRoute.RPC.Procedure(), ident.UserPrincipal()}} {
		assert.Equal(t, http.StatusForbidden, post(web, tc.procedure, unaryJSON, `{}`, tc.by).Code, tc.procedure)
	}
}

// The web listener gives a small request seconds; a phone sending an image
// needs minutes.
func TestAWebsCallsHaveTheirRoutesTime(t *testing.T) {
	t.Parallel()
	s := NewServer(&ServerOptions{Logger: quiet})
	Handle(s, api.UploadAttachmentRoute, func(*Request, *api.NewImage) (*api.Image, error) { return &api.Image{}, nil })
	Handle(s, api.TellRoute, func(*Request, *api.Tell) (*api.Told, error) { return &api.Told{}, nil })
	upload, tell := api.UploadAttachmentRoute.RPC.Procedure(), api.TellRoute.RPC.Procedure()
	web := webOf(s, upload, tell)

	before := time.Now()
	slow := post(web, upload, unaryJSON, `{}`, ident.UserPrincipal())
	require.Equal(t, http.StatusOK, slow.Code, slow.Body.String())
	require.NotEmpty(t, slow.read)
	assert.False(t, slow.read[0].Before(before.Add(api.TransferTimeout)), "read by %s", slow.read[0])
	require.NotEmpty(t, slow.write)
	assert.False(t, slow.write[0].Before(before.Add(api.TransferTimeout)), "written by %s", slow.write[0])

	quick := post(web, tell, unaryJSON, `{}`, ident.UserPrincipal())
	require.Equal(t, http.StatusOK, quick.Code, quick.Body.String())
	for _, by := range append(quick.read, quick.write...) {
		assert.True(t, by.Before(time.Now().Add(api.TransferTimeout)), "only an upload is given minutes")
	}
}

// A page that has stopped reading doesn't hold a stream open, as a person
// reading the CLI's in a pager does.
func TestAWebsStreamsReaderHasLittleTime(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
	before := time.Now()
	got := post(webOf(ts.s, countRoute.RPC.Procedure()), countRoute.RPC.Procedure(), "application/connect+json", "\x00\x00\x00\x00\x02{}", ident.UserPrincipal())
	require.Equal(t, http.StatusOK, got.Code)
	assert.True(t, got.Flushed)
	last := time.Time{}
	for _, by := range got.write {
		if by.After(last) {
			last = by
		}
	}
	assert.False(t, last.Before(before.Add(streamWrite)), "by %s", last)
	assert.True(t, last.Before(time.Now().Add(pausedReader)), "by %s", last)
}
