package cli

import (
	"bytes"
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
)

// behindOldWire is the environment for a daemon on a socket of its own, with
// h's socket answering as a daemon from before the RPCs would: its old routes
// are the daemon's, and an RPC is a path it doesn't have. stop takes the socket
// away, as the daemon exiting would.
func behindOldWire(t *testing.T, h *harness) (daemonEnv *paths.Env, stop func()) {
	t.Helper()
	rt, err := os.MkdirTemp("", "sbold")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(rt) })
	env := *h.deps.Env
	lookup := env.Lookup
	env.Lookup = func(k string) (string, bool) {
		if k == "XDG_RUNTIME_DIR" {
			return rt, true
		}
		return lookup(k)
	}

	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: "slop-bot"})
	proxy.Transport = &http.Transport{DialContext: control.Dialer(filepath.Join(rt, "slop-bot", "slop-bot.sock"))}
	proxy.FlushInterval = -1
	proxy.ErrorLog = log.New(io.Discard, "", 0)
	proxy.ErrorHandler = func(http.ResponseWriter, *http.Request, error) {
		// The daemon has gone, and so would its socket have: no answer.
		panic(http.ErrAbortHandler)
	}
	proxy.ModifyResponse = func(r *http.Response) error {
		r.Header.Del(control.RPCHeader)
		return nil
	}
	l, err := net.Listen("unix", socketOf(t, h))
	require.NoError(t, err)
	srv := &http.Server{ReadHeaderTimeout: time.Minute, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/") {
			proxy.ServeHTTP(w, r)
			return
		}
		w.Header().Set(control.APIVersionHeader, strconv.Itoa(api.Version))
		control.WriteJSON(w, http.StatusNotFound, control.ErrorBody{Error: "no such route", Code: "no_route"})
	})}
	go func() { _ = srv.Serve(l) }()
	stop = func() { _ = srv.Close() }
	t.Cleanup(stop)
	return &env, stop
}

// Between upgrade-build replacing the binary and the daemon restarting on
// it, an agent's calls come from the new CLI and the old daemon answers: its
// verbs, its harness's hook and a stream all work.
func TestTheNewCLIWorksWithADaemonFromBeforeTheRPCs(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.beforeRPCs = true
	e := newE2EFrom(t, h, "", nil)
	s, tk := e.started()

	e.agent(s, "status", "set", "reading the code")
	assert.Contains(t, h.ok(t, "status"), "reading the code")
	assert.Empty(t, e.preTool(s, "go test ./..."))
	assert.Contains(t, e.preTool(s, "gh pr merge 12 --squash"), "ticket "+tk.ID+" has no AutoMerge")
	r := e.agentRun(s, "autonomy", "on")
	assert.Equal(t, exitNoPerm, r.Code, "it is still refused what it may not do")

	code, out := e.runUntilSeen(string(api.EventMergeRefused), "events", "--follow", "--after", "0")
	assert.Zero(t, code)
	assert.Contains(t, out, "agent.spawned")

	file := filepath.Join(t.TempDir(), "file")
	data := bytes.Repeat([]byte("evidence\n"), 100_000)
	require.NoError(t, os.WriteFile(file, data, 0o600))
	id := strings.Fields(e.agent(s, "artifact", "add", "--file", file, "--title", "report").Stdout)[0]
	h.ok(t, "artifact", "get", id, "--output", file+".out")
	got, err := os.ReadFile(file + ".out")
	require.NoError(t, err)
	assert.True(t, bytes.Equal(data, got))

	e.agent(s, "done", "--summary", "Done.")
	e.do(s, fake.CmdTurnEnd)
	e.await(api.EventType("agent.finished"), nil)
}

// After a rollback, or from an agent still holding the old binary, an old
// CLI calls the new daemon. These are its requests as it wrote them, and
// what it read from the answers.
func TestTheNewDaemonAnswersACLIFromBeforeTheRPCs(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	startDaemon(t, h)
	hc := &http.Client{Transport: &http.Transport{DialContext: control.Dialer(socketOf(t, h))}}
	t.Cleanup(hc.CloseIdleConnections)
	send := func(method, path, body string) (*http.Response, string) {
		req, err := http.NewRequestWithContext(context.Background(), method, "http://slop-bot"+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("X-Slop-Bot-API", "2")
		req.Header.Set("X-Slop-Bot-Version", "v0.0.1-old")
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := hc.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		b, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp, strings.TrimSpace(string(b))
	}

	resp, body := send(http.MethodPost, "/v1/tickets", `{"title":"from an old CLI"}`)
	assert.Equal(t, 2, resp.StatusCode/100, body)
	assert.Equal(t, "2", resp.Header.Get("X-Slop-Bot-API"))
	assert.Contains(t, body, `"title":"from an old CLI"`)

	resp, body = send(http.MethodPost, "/v1/guard/pre-tool", `{"kind":"shell","tool":"Bash","command":"go test ./...","cwd":"/"}`)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.JSONEq(t, `{"allow":true}`, body)

	resp, _ = send(http.MethodPost, "/v1/config/reload", "")
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	resp, body = send(http.MethodGet, "/v1/events?after=0", "")
	assert.Equal(t, "application/x-ndjson", resp.Header.Get("Content-Type"))
	assert.Contains(t, body, `"type":"config.reloaded"`)
	assert.Equal(t, "1", resp.Trailer.Get("X-Slop-Bot-Stream-End"), "the end marker is how it knows a finished stream")

	resp, body = send(http.MethodPost, "/v1/done", `{"summary":"s"}`)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	assert.Contains(t, body, `"code":"agent_only_route"`)
}
