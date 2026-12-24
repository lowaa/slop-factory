package daemon

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi"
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
		"/api/slopbot.web.v1.WebService/GetCapabilities", "/api/slopbot.v1.TicketService/ListTickets", "/api/none"}
	for _, path := range pages {
		for name, header := range map[string][]string{
			"none": nil, "wrong": {"Bearer nope"}, "wrong password": {basic("me", "nope")}, "token as the name": {basic("pw", "")},
			"no scheme": {"pw"}, "empty": {""}, "bare scheme": {"Bearer "}, "two": {"Bearer pw", "Bearer pw"}, "two basic": {basic("", "pw"), "x"},
			"an agent's": {"Bearer " + d.agentToken},
		} {
			res, _ := d.ask(http.MethodGet, path, "", header...)
			assert.Equal(t, http.StatusUnauthorized, res.StatusCode, "%s with %s", path, name)
			assert.True(t, strings.HasPrefix(res.Header.Get("WWW-Authenticate"), "Basic "), "%s: the browser asks for it", path)
		}
		for _, header := range []string{"Bearer pw", "bearer pw", basic("anyone", "pw"), basic("", "pw")} {
			assert.NotEqual(t, http.StatusUnauthorized, d.status(path, header), "%s with %q", path, header)
		}
	}
}

// Without a web.token the listener has no login, and a credential on a request
// is a gateway's in front of it.
func TestWithoutATokenACredentialIsntJudged(t *testing.T) {
	t.Parallel()
	d := newWebDaemon(t, "")
	for _, path := range []string{"/manage/", "/kanban/"} {
		assert.Equal(t, http.StatusOK, d.status(path), path)
		assert.Equal(t, http.StatusOK, d.status(path, basic("gateway", "user")), path)
	}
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

func TestTheKanbanPageIsServed(t *testing.T) {
	t.Parallel()
	d := newWebDaemon(t, "")
	res, body := d.ask(http.MethodGet, "/kanban/", "")
	if webapi.Bundled {
		assert.Contains(t, body, `src="./assets/`, "the build in the binary, with nothing set")
	} else {
		assert.Contains(t, body, "no built kanban page")
	}
	assert.Contains(t, res.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'")
	res, _ = d.ask(http.MethodGet, "/kanban", "")
	assert.Equal(t, "/kanban/", res.Header.Get("Location"))

	dir := t.TempDir()
	outside := filepath.Join(filepath.Dir(dir), "outside.txt")
	require.NoError(t, os.WriteFile(outside, []byte("private"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.js"), []byte("js"), 0o600))
	ui := http.StripPrefix("/kanban", newKanbanUI(&config.Web{UIDir: dir}))
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		ui.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}
	assert.Contains(t, get("/kanban/").Body.String(), "no built kanban page", "a ui_dir with no page in it yet")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.html"), []byte("the page"), 0o600))
	js := get("/kanban/app.js")
	assert.Equal(t, "js", js.Body.String())
	assert.Contains(t, js.Header().Get("Content-Type"), "javascript")
	assert.Contains(t, js.Header().Get("Content-Security-Policy"), "script-src 'self'")
	for _, path := range []string{"/kanban/", "/kanban/ticket/5", "/kanban/../outside.txt", "/kanban/..%2f..%2foutside.txt"} {
		assert.Equal(t, "the page", get(path).Body.String(), path)
	}
	assert.Empty(t, js.Header().Get("Cache-Control"), "a name that says nothing of its content")
	require.NoError(t, os.Mkdir(filepath.Join(dir, "assets"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "assets", "index-abc.js"), []byte("hashed"), 0o600))
	assert.Contains(t, get("/kanban/assets/index-abc.js").Header().Get("Cache-Control"), "immutable")
	gone := get("/kanban/assets/index-old.js")
	assert.Equal(t, "the page", gone.Body.String())
	assert.Empty(t, gone.Header().Get("Cache-Control"), "the page isn't kept under an asset's name")
}
