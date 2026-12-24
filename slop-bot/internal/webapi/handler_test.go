package webapi

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/go-server-kit/sectest"
	"github.com/lowaa/go-server-kit/web/rpc"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1/webv1connect"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/reads"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/ticketing/tickets"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const procedure = "/api" + webv1connect.WebServiceGetCapabilitiesProcedure

type feed struct {
	status tickets.FeedHealth
	calls  int
}

func (f *feed) Health() tickets.FeedHealth { f.calls++; return f.status }

func browserRequest(t *testing.T, body string) *http.Request {
	t.Helper()
	local := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 7842}
	ctx := context.WithValue(t.Context(), http.LocalAddrContextKey, local)
	origin := "http://" + local.String()
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, origin+procedure, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", origin)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("Connect-Protocol-Version", "1")
	return r
}

func TestBrowserGuards(t *testing.T) {
	t.Parallel()
	f := &feed{}
	h := handler(&service{feed: f}, slog.New(slog.DiscardHandler))
	local := browserRequest(t, "{}")
	sectest.AssertSecurityHeaders(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = local.Host
		h.ServeHTTP(w, r.WithContext(local.Context()))
	}), &sectest.HeaderOptions{Paths: []string{procedure}})
	for name, change := range map[string]func(*http.Request){
		"rebinding":  func(r *http.Request) { r.Host = "attacker.invalid"; r.Header.Set("Origin", "http://"+r.Host) },
		"wrong port": func(r *http.Request) { r.Host = "127.0.0.1:1234"; r.Header.Set("Origin", "http://"+r.Host) },
		"foreign IP": func(r *http.Request) { r.Host = "192.0.2.1:7842"; r.Header.Set("Origin", "http://"+r.Host) },
		"foreign origin": func(r *http.Request) {
			r.Header.Set("Origin", "http://attacker.invalid")
			r.Header.Set("X-Forwarded-Host", "attacker.invalid")
		},
		"scheme":         func(r *http.Request) { r.Header.Set("Origin", "https://"+r.Host) },
		"missing origin": func(r *http.Request) { r.Header.Del("Origin") },
		"null":           func(r *http.Request) { r.Header.Set("Origin", "null") },
		"multiple":       func(r *http.Request) { r.Header.Add("Origin", "http://attacker.invalid") },
		"cross site":     func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		"same site":      func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") },
		"missing header": func(r *http.Request) { r.Header.Del("Connect-Protocol-Version") },
		"form": func(r *http.Request) {
			r.Header.Set("Content-Type", "text/plain")
			r.Header.Del("Connect-Protocol-Version")
		},
	} {
		t.Run(name, func(t *testing.T) {
			req := browserRequest(t, "{}")
			change(req)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			want := http.StatusForbidden
			if name == "form" {
				want = http.StatusUnsupportedMediaType
			}
			assert.Equal(t, want, w.Code)
			assert.Empty(t, w.Header().Get("Access-Control-Allow-Origin"))
		})
	}
	for _, method := range []string{http.MethodGet, http.MethodOptions} {
		req := browserRequest(t, "{}")
		req.Method = method
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
		assert.Empty(t, w.Header().Get("Access-Control-Allow-Origin"))
	}
	assert.Zero(t, f.calls)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, browserRequest(t, "{}"))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 1, f.calls)
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	assert.JSONEq(t, `{"healthy":true}`, w.Body.String())
}

func TestRequestLimits(t *testing.T) {
	t.Parallel()
	payload := strings.Repeat(" ", maxRequestBytes) + "{}"
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	_, err := z.Write([]byte(payload))
	require.NoError(t, err)
	require.NoError(t, z.Close())
	f := &feed{}
	h := handler(&service{feed: f}, slog.New(slog.DiscardHandler))
	for _, req := range []*http.Request{browserRequest(t, payload), browserRequest(t, buf.String())} {
		if req.ContentLength < maxRequestBytes {
			req.Header.Set("Content-Encoding", "gzip")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		assert.GreaterOrEqual(t, w.Code, 400)
		assert.Less(t, w.Code, 500)
	}
	assert.Zero(t, f.calls)
}

// timedRecorder takes deadlines, as a connection does.
type timedRecorder struct{ *httptest.ResponseRecorder }

func (timedRecorder) SetReadDeadline(time.Time) error  { return nil }
func (timedRecorder) SetWriteDeadline(time.Time) error { return nil }

type brokenFeed struct{}

func (brokenFeed) Health() tickets.FeedHealth { panic("private path") }

// The page polls, so only what is the daemon's own fault is worth a line.
func TestOnlyFaultsAreLogged(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	call := func(f Feed, origin string) *httptest.ResponseRecorder {
		req := browserRequest(t, "{}")
		req.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		handler(&service{feed: f}, logger).ServeHTTP(timedRecorder{w}, req)
		return w
	}
	const own = "http://127.0.0.1:7842"
	assert.Equal(t, http.StatusOK, call(&feed{}, own).Code)
	assert.Equal(t, http.StatusForbidden, call(&feed{}, "http://attacker.invalid").Code)
	assert.Empty(t, logs.String())
	w := call(brokenFeed{}, own)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Contains(t, logs.String(), "call panicked")
	assert.NotContains(t, w.Body.String()+logs.String(), "private path")
}

func TestTheLogIsStillFilteredWithAttributes(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	log := slog.New(problems{slog.NewTextHandler(&logs, nil)}).With("service", "x").WithGroup("call")
	log.Info("refused")
	assert.Empty(t, logs.String())
	log.Warn("slow", "id", "r1")
	assert.Contains(t, logs.String(), "service=x call.id=r1")
}

func TestNoMethodIsPublic(t *testing.T) {
	t.Parallel()
	assert.ErrorIs(t, OwnPage{}.Anonymous(t.Context(), nil), rpc.ErrForbidden)
}

func TestExposureAndPrivateFeedErrors(t *testing.T) {
	t.Parallel()
	for listen, exposed := range map[string]bool{"127.0.0.1:0": false, "[::1]:0": false, "0.0.0.0:0": true, "[::]:0": true} {
		t.Run(listen, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, nil))
			const secret = "synthetic-secret"
			f := &feed{status: tickets.FeedHealth{Err: errors.New(secret)}}
			// Reserve the ephemeral address but never serve on a wildcard.
			server, err := Listen(t.Context(), &config.Web{Enabled: true, Listen: listen}, f, logger)
			require.NoError(t, err)
			require.NoError(t, server.Close())
			assert.Equal(t, exposed, strings.Contains(logs.String(), "NO LOGIN"))
			req := browserRequest(t, "{}")
			req.Header.Set("Authorization", "Bearer "+secret)
			req.Header.Set("Cookie", "id="+secret)
			w := httptest.NewRecorder()
			server.http.Handler.ServeHTTP(w, req)
			assert.Equal(t, http.StatusOK, w.Code)
			want := "{}"
			if exposed {
				want = `{"exposed":true}`
			}
			assert.JSONEq(t, want, w.Body.String())
			assert.Empty(t, w.Header().Values("Set-Cookie"))
			assert.NotContains(t, logs.String(), secret)
		})
	}
}

func TestHostMatchesDestination(t *testing.T) {
	t.Parallel()
	local := &net.TCPAddr{IP: net.IPv6loopback, Port: 80}
	assert.True(t, allowedHost("[::1]", local))
	assert.True(t, allowedHost("localhost", local))
	local.Port = 7842
	assert.True(t, allowedHost("[::1]:7842", local))
	assert.True(t, allowedHost("localhost:7842", local))
	local.IP = net.IPv4(192, 0, 2, 1)
	assert.True(t, allowedHost("192.0.2.1:7842", local))
	assert.False(t, allowedHost("localhost:7842", local))
	assert.False(t, allowedHost("127.0.0.1:7842", local))
}

func TestProxyOrigin(t *testing.T) {
	t.Parallel()
	const host = "desk.example.test:8443"
	const origin = "https://" + host
	const local = "127.0.0.1:7842"
	logger := slog.New(slog.DiscardHandler)
	h := handler(&service{feed: &feed{}, externalOrigin: origin}, logger)
	for _, tc := range []struct {
		host, origin string
		status       int
	}{
		{host, origin, 200},
		{local, "http://" + local, 200},
		{"localhost:7842", "http://localhost:7842", 200},
		{host, "http://" + host, 403},
		{host, "http://" + local, 403},
		{local, origin, 403},
		{host, origin + "/", 403},
		{host, "https://desk.example.test", 403},
		{"desk.example.test", origin, 403},
		{"desk.example.test.bad.test:8443", origin, 403},
		{"foreign.test", "https://foreign.test", 403},
	} {
		r := browserRequest(t, "{}")
		r.Host = tc.host
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Forwarded", "host="+host+";proto=https")
		r.Header.Set("X-Forwarded-Host", host)
		r.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		assert.Equal(t, tc.status, w.Code, "%s %s", tc.host, tc.origin)
		r.Method, r.URL.Path = http.MethodGet, "/terminal/worker"
		w = httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if tc.status == http.StatusOK {
			assert.Equal(t, http.StatusNotFound, w.Code, "valid origin reaches the terminal route without a protocol")
		} else {
			assert.Equal(t, http.StatusForbidden, w.Code)
		}
	}
	for _, path := range []string{procedure, "/media/attachments"} {
		r := browserRequest(t, "{}")
		r.Host, r.URL.Path = host, path
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		handler(&service{feed: &feed{}}, logger).ServeHTTP(w, r)
		assert.Equal(t, http.StatusForbidden, w.Code)
		r.Header.Add("Origin", origin)
		w = httptest.NewRecorder()
		h.ServeHTTP(w, r)
		assert.Equal(t, http.StatusForbidden, w.Code)
		r.Header.Del("Origin")
		w = httptest.NewRecorder()
		h.ServeHTTP(w, r)
		assert.Equal(t, http.StatusForbidden, w.Code)
	}
}

// Each address is told of its own Slop Voice, and its page may connect there
// and nowhere else.
func TestEachAddressHasItsOwnVoice(t *testing.T) {
	t.Parallel()
	const proxied, local = "desk.example.test", "127.0.0.1:7842"
	voices := map[string]string{"https://" + proxied: "https://desk.example.test:7440", "http://" + local: "http://127.0.0.1:7440"}
	h := handler(&service{feed: &feed{}, externalOrigin: "https://" + proxied, voice: func(origin string) string { return voices[origin] }},
		slog.New(slog.DiscardHandler))
	for _, tc := range []struct{ host, origin, address, connect string }{
		{proxied, "https://" + proxied, "https://desk.example.test:7440", "; connect-src 'self' https://desk.example.test:7440 wss://desk.example.test:7440"},
		{local, "http://" + local, "http://127.0.0.1:7440", "; connect-src 'self' http://127.0.0.1:7440 ws://127.0.0.1:7440"},
		{"localhost:7842", "http://localhost:7842", "", ""},
	} {
		r := browserRequest(t, "{}")
		r.Host = tc.host
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var got struct{ VoiceAddress string }
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got), w.Body.String())
		assert.Equal(t, tc.address, got.VoiceAddress, tc.host)

		r.Method, r.URL.Path = http.MethodGet, consolePath
		w = httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if !Bundled {
			continue
		}
		_, connect, found := strings.Cut(w.Header().Get("Content-Security-Policy"), "; connect-src")
		assert.Equal(t, tc.connect != "", found, tc.host)
		assert.Equal(t, strings.TrimPrefix(tc.connect, "; connect-src"), connect, tc.host)
	}
}

// The HTTPS origin beside a listener on the network: each Host takes only its
// own Origin, on every kind of path.
func TestTwoAddressesDontMix(t *testing.T) {
	t.Parallel()
	const proxied, direct = "desk.example.test", "192.0.2.1:7842"
	local := &net.TCPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 7842}
	reached := false
	h := handler(&service{feed: &feed{}, externalOrigin: "https://" + proxied, admit: func(http.Handler) http.Handler {
		return http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true })
	}}, slog.New(slog.DiscardHandler))
	for _, tc := range []struct {
		name, host, origin, site, mode, dest string
		ok                                   bool
	}{
		{"proxied", proxied, "https://" + proxied, "same-origin", "cors", "", true},
		{"direct", direct, "http://" + direct, "", "", "", true},
		{"proxied, no origin", proxied, "", "same-origin", "no-cors", "", true},
		{"direct, no metadata", direct, "", "", "", "", true},
		{"typed", proxied, "", "none", "navigate", "document", true},
		{"a link", proxied, "", "cross-site", "navigate", "document", true},
		{"a frame on another site", proxied, "", "cross-site", "navigate", "iframe", false},
		{"direct page to proxied", proxied, "http://" + direct, "cross-site", "cors", "", false},
		{"proxied page to direct", direct, "https://" + proxied, "", "", "", false},
		{"an image from the direct page", proxied, "", "cross-site", "no-cors", "", false},
		{"a sibling's image", proxied, "", "same-site", "no-cors", "", false},
		{"own origin, foreign metadata", proxied, "https://" + proxied, "cross-site", "cors", "", false},
		{"proxied over http", proxied, "http://" + proxied, "", "", "", false},
		{"direct over https", direct, "https://" + direct, "", "", "", false},
		{"loopback on the network", "127.0.0.1:7842", "http://127.0.0.1:7842", "", "", "", false},
		{"another machine", "192.0.2.2:7842", "http://192.0.2.2:7842", "", "", "", false},
		{"another name", "other.example.test", "https://other.example.test", "same-origin", "cors", "", false},
	} {
		for _, path := range []string{"/", procedure, "/kanban/", "/api/slopbot.v1.TicketService/ListTickets", "/v1/attachments/a.png", "/media/x", "/terminal/a", "/hooks/github"} {
			ctx := context.WithValue(t.Context(), http.LocalAddrContextKey, local)
			r := httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil)
			r.Host = tc.host
			for name, value := range map[string]string{"Origin": tc.origin, "Sec-Fetch-Site": tc.site, "Sec-Fetch-Mode": tc.mode, "Sec-Fetch-Dest": tc.dest} {
				if value != "" {
					r.Header.Set(name, value)
				}
			}
			reached = false
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			assert.Equal(t, tc.ok, reached, "%s: %s", tc.name, path)
			assert.Equal(t, !tc.ok, w.Code == http.StatusForbidden, "%s: %s", tc.name, path)
			if tc.name != "a link" {
				continue
			}
			r.Method, reached = http.MethodPost, false
			h.ServeHTTP(httptest.NewRecorder(), r)
			assert.False(t, reached, "a form on another site: %s", path)
		}
	}
}

func TestTerminalBrowserGuards(t *testing.T) {
	t.Parallel()
	h := handler(&service{}, slog.New(slog.DiscardHandler))
	for name, change := range map[string]func(*http.Request){
		"host":          func(r *http.Request) { r.Host = "example.invalid"; r.Header.Set("Origin", "http://"+r.Host) },
		"origin":        func(r *http.Request) { r.Header.Del("Origin") },
		"second origin": func(r *http.Request) { r.Header.Add("Origin", "http://example.invalid") },
		"cross-site":    func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
	} {
		r := browserRequest(t, "")
		r.Method = http.MethodGet
		r.URL.Path = "/terminal/worker"
		change(r)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		assert.Equal(t, http.StatusForbidden, rec.Code, name)
	}
}

func TestActionFailuresArePrivate(t *testing.T) {
	t.Parallel()
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(actionError(tickets.ErrInvalid)))
	err := actionError(errors.New("private path"))
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))
	assert.NotContains(t, err.Error(), "private path")
	s := &service{}
	_, err = s.ResolveDiscussion(t.Context(), &pb.ResolveDiscussionRequest{
		RequestId: "request", Resolution: "\xff", Ticket: "ticket", Version: "1",
	})
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

func TestFailedDecisionRecordingDoesNotRepeatCommand(t *testing.T) {
	t.Parallel()
	db := sqlitextest.Open(t, state.Migrations())
	st := state.New(db, clock.Real{})
	defer func() { _ = st.Close() }()
	s := &service{Service: &reads.Service{Messages: st.Messages}}
	require.NoError(t, sqlitextest.Exec(t, db, `CREATE TRIGGER refuse BEFORE UPDATE ON decision_receipts
		BEGIN SELECT RAISE(ABORT, 'private error'); END`))
	calls := 0
	run := func(context.Context, *state.Decision) error {
		calls++
		return state.ErrConflict
	}
	req := &pb.ResolveDiscussionRequest{RequestId: "attempt", Ticket: "7", Version: "1", Resolution: "continue"}
	for range 2 {
		err := s.decide(t.Context(), req, run)
		require.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))
		assert.NotContains(t, err.Error(), "private error")
	}
	assert.Equal(t, 1, calls)
}

func TestManagementRequiresOrigin(t *testing.T) {
	t.Parallel()
	h := handler(&service{}, slog.New(slog.DiscardHandler))
	for _, path := range []string{
		webv1connect.ManagementServiceCreateTicketProcedure,
		webv1connect.ManagementServiceEditTicketProcedure,
		webv1connect.TicketContextServiceCommentTicketProcedure,
		webv1connect.TicketContextServiceChangeBlockerProcedure,
		webv1connect.SchedulingServiceAssignTicketProcedure,
		webv1connect.SchedulingServiceMoveTicketProcedure,
		webv1connect.CapacityServiceChangeConcurrencyProcedure,
		webv1connect.SettingsServiceChangeDeletionSafetyProcedure,
		webv1connect.SharingServicePreviewShareProcedure,
		webv1connect.SharingServiceShareTicketProcedure,
		webv1connect.SharingServiceUnshareTicketProcedure,
	} {
		r := browserRequest(t, "{}")
		r.URL.Path = "/api" + path
		r.Header.Del("Origin")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		assert.Equal(t, http.StatusForbidden, w.Code, path)
	}
}
