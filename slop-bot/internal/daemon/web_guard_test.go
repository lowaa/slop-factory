package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// webDaemon is a daemon with its web listener on, a ticket and a live agent.
type webDaemon struct {
	*Daemon
	t          *testing.T
	ticket     string
	agentToken string
}

func newWebDaemon(t *testing.T, web string) *webDaemon {
	t.Helper()
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte("web: {enabled: true, listen: '127.0.0.1:0', "+web+"}\n"))
	run(t, d, p)
	tk, err := control.Call(t.Context(), userClient(p), api.CreateTicketRoute, &api.NewTicket{Title: "a ticket"})
	require.NoError(t, err)
	token, err := control.NewToken()
	require.NoError(t, err)
	_, err = d.state.Agents.Create(t.Context(), &state.NewAgent{
		ID: "a1", Ticket: ident.TicketID(tk.ID), Harness: "claude-code", Driver: "stream-json",
		Pool: state.PoolNormal, State: state.StateStarting, TokenHash: control.HashToken(token),
	})
	require.NoError(t, err)
	return &webDaemon{Daemon: d, t: t, ticket: tk.ID, agentToken: token}
}

func (d *webDaemon) ask(method, path, body string, authorization ...string) (*http.Response, string) {
	d.t.Helper()
	req, err := http.NewRequestWithContext(d.t.Context(), method, "http://"+d.WebAddr()+path, strings.NewReader(body))
	require.NoError(d.t, err)
	if len(authorization) > 0 {
		req.Header["Authorization"] = authorization
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultTransport.RoundTrip(req)
	require.NoError(d.t, err)
	got, err := io.ReadAll(res.Body)
	require.NoError(d.t, err)
	require.NoError(d.t, res.Body.Close())
	return res, string(got)
}

func (d *webDaemon) status(path string, authorization ...string) int {
	d.t.Helper()
	res, _ := d.ask(http.MethodGet, path, "", authorization...)
	return res.StatusCode
}

func basic(user, password string) string {
	r := &http.Request{Header: http.Header{}}
	r.SetBasicAuth(user, password)
	return r.Header.Get("Authorization")
}

const storedImage = "0123456789abcdef.png"

func (d *webDaemon) storeImage() {
	d.t.Helper()
	require.NoError(d.t, os.MkdirAll(d.attachmentsDir, 0o700))
	require.NoError(d.t, os.WriteFile(filepath.Join(d.attachmentsDir, storedImage), []byte("\x89PNG\r\n\x1a\n"), 0o600))
}

func TestTheWebTokenCoversTheWholeListener(t *testing.T) {
	t.Parallel()
	d := newWebDaemon(t, "token: pw")
	d.storeImage()
	pages := []string{"/", "/kanban", "/kanban/", "/v1/attachments/" + storedImage, "/media/x", "/terminal/a1", "/hooks/github",
		"/api/slopbot.web.v1.WebService/GetCapabilities"}
	calls := []string{"/kanban/v1/tickets", "/kanban/v1/activity", "/kanban/v1/health"}
	for _, path := range append(append([]string{}, pages...), calls...) {
		for name, header := range map[string][]string{
			"none": nil, "wrong": {"Bearer nope"}, "wrong password": {basic("me", "nope")}, "token as the name": {basic("pw", "")},
			"no scheme": {"pw"}, "empty": {""}, "bare scheme": {"Bearer "}, "two": {"Bearer pw", "Bearer pw"}, "two basic": {basic("", "pw"), "x"},
		} {
			assert.Equal(t, http.StatusUnauthorized, d.status(path, header...), "%s with %s", path, name)
		}
		for _, header := range []string{"Bearer pw", "bearer pw", basic("anyone", "pw"), basic("", "pw")} {
			assert.NotEqual(t, http.StatusUnauthorized, d.status(path, header), "%s with %q", path, header)
		}
	}
	for path, scheme := range map[string]string{"/": "Basic ", "/v1/attachments/" + storedImage: "Basic ", "/kanban/v1/tickets": "Bearer "} {
		res, _ := d.ask(http.MethodGet, path, "")
		assert.True(t, strings.HasPrefix(res.Header.Get("WWW-Authenticate"), scheme), "%s: %s", path, res.Header.Get("WWW-Authenticate"))
	}
	// An agent's token is good for the API it has a use for.
	assert.Equal(t, http.StatusOK, d.status("/kanban/v1/tickets", "Bearer "+d.agentToken))
	assert.Equal(t, http.StatusUnauthorized, d.status("/", "Bearer "+d.agentToken))
	assert.Equal(t, http.StatusOK, d.status("/kanban/v1/tickets", basic("me", "pw")))
}

// Without a web.token the listener has no login, but a request that shows a
// credential is never the user's unless it is good.
func TestWithoutATokenABadCredentialIsRefusedByTheAPI(t *testing.T) {
	t.Parallel()
	d := newWebDaemon(t, "")
	for _, path := range []string{"/manage/", "/kanban/", "/kanban/v1/tickets", "/kanban/v1/health"} {
		assert.Equal(t, http.StatusOK, d.status(path), path)
	}
	for _, header := range [][]string{{""}, {"Bearer"}, {"Bearer "}, {d.agentToken}, {"Bearer nope"}, {"Token " + d.agentToken}, {basic("me", "")},
		{"Bearer " + d.agentToken, "Bearer " + d.agentToken}} {
		assert.Equal(t, http.StatusUnauthorized, d.status("/kanban/v1/tickets", header...), "%q", header)
	}
	assert.Equal(t, http.StatusOK, d.status("/manage/", basic("gateway", "user")), "a gateway's credential, where no caller is told apart")

	comment := func(authorization ...string) string {
		_, body := d.ask(http.MethodPost, "/kanban/v1/tickets/"+d.ticket+"/comments", `{"body":"hi"}`, authorization...)
		return body
	}
	assert.Contains(t, comment(), `"kind":"user"`)
	assert.Contains(t, comment("Bearer "+d.agentToken), `"agent":"a1"`)
}

type brokenResolver struct{}

func (brokenResolver) AgentForTokenHash(context.Context, string) (ident.Principal, error) {
	return ident.Principal{}, errors.New("disk")
}

func TestAFailedTokenLookupIsntARefusal(t *testing.T) {
	t.Parallel()
	g := &webGuard{agents: brokenResolver{}, logger: slog.New(slog.DiscardHandler)}
	r := httptest.NewRequest(http.MethodGet, "/kanban/v1/tickets", nil)
	r.Header.Set("Authorization", "Bearer x")
	w := httptest.NewRecorder()
	g.serve(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("let in") }), w, r)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestTheWebhookIsServedOnlyWithASecret(t *testing.T) {
	t.Parallel()
	d := newWebDaemon(t, "github_webhook_path: /hooks/mine")
	res, _ := d.ask(http.MethodPost, "/hooks/mine", "{}")
	assert.NotEqual(t, http.StatusNoContent, res.StatusCode)
	assert.Nil(t, d.web.Webhook)

	d = newWebDaemon(t, "github_webhook_secret: s, github_webhook_path: /hooks/mine")
	res, _ = d.ask(http.MethodPost, "/hooks/mine", "{}")
	assert.Equal(t, http.StatusUnauthorized, res.StatusCode, "unsigned")
	res, _ = d.ask(http.MethodPost, "/hooks/github", "{}")
	assert.NotEqual(t, http.StatusUnauthorized, res.StatusCode, "the default path isn't the webhook's now")
}

func TestActivityOverTheWeb(t *testing.T) {
	t.Parallel()
	d := newWebDaemon(t, "")
	_, err := d.state.Events.Append(t.Context(), &state.NewEvent{Type: state.EventType(api.EventAsked), Agent: "a1", Payload: json.RawMessage(`{"question":"?"}`)})
	require.NoError(t, err)
	res, body := d.ask(http.MethodGet, "/kanban/v1/activity?limit=5", "")
	assert.Equal(t, http.StatusOK, res.StatusCode)
	assert.Contains(t, body, `"a1"`)
	assert.Equal(t, http.StatusBadRequest, d.status("/kanban/v1/activity?limit=0"))
	res, _ = d.ask(http.MethodPost, "/kanban/v1/activity", "")
	assert.Equal(t, http.StatusMethodNotAllowed, res.StatusCode)
}

func TestTheKanbanPageIsServed(t *testing.T) {
	t.Parallel()
	d := newWebDaemon(t, "")
	res, body := d.ask(http.MethodGet, "/kanban/", "")
	assert.Contains(t, body, "isn't built")
	assert.Contains(t, res.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'")
	res, _ = d.ask(http.MethodGet, "/kanban", "")
	assert.Equal(t, "/kanban/", res.Header.Get("Location"))

	dir := t.TempDir()
	outside := filepath.Join(filepath.Dir(dir), "outside.txt")
	require.NoError(t, os.WriteFile(outside, []byte("private"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.js"), []byte("js"), 0o600))
	ui := http.StripPrefix("/kanban", legacyUI{uiDir: dir})
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		ui.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}
	assert.Contains(t, get("/kanban/").Body.String(), "isn't built", "a ui_dir with no page in it yet")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.html"), []byte("the page"), 0o600))
	js := get("/kanban/app.js")
	assert.Equal(t, "js", js.Body.String())
	assert.Contains(t, js.Header().Get("Content-Type"), "javascript")
	assert.Contains(t, js.Header().Get("Content-Security-Policy"), "script-src 'self'")
	for _, path := range []string{"/kanban/", "/kanban/ticket/5", "/kanban/../outside.txt", "/kanban/..%2f..%2foutside.txt"} {
		assert.Equal(t, "the page", get(path).Body.String(), path)
	}
	w := httptest.NewRecorder()
	serveLegacyFile(w, httptest.NewRequest(http.MethodGet, "/", nil), filepath.Join(dir, "gone"))
	assert.Equal(t, http.StatusNotFound, w.Code)
}
