package control

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/controltest/v1"
	pbconnect "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/controltest/v1/controltestv1connect"
	"github.com/lowaa/slop-factory/slop-bot/internal/api/rpc"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

var quiet = slog.New(slog.DiscardHandler)

// shortDir keeps socket paths under the sun_path limit: t.TempDir() can be
// long enough to exceed it.
func shortDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "sbc")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return d
}

type tokens map[string]ident.Principal

func (m tokens) AgentForTokenHash(_ context.Context, hash string) (ident.Principal, error) {
	for tok, p := range m {
		if HashToken(tok) == hash {
			return p, nil
		}
	}
	return ident.Principal{}, ErrUnknownToken
}

type whoami struct {
	Kind   int    `json:"kind"`
	Agent  string `json:"agent"`
	Ticket string `json:"ticket"`
	PID    int    `json:"pid"`
}

type echo struct {
	Text string `json:"text"`
}

var (
	errLocked   = errors.New("ticket is locked")
	testErrors  = NewErrors(ErrorCode{Err: errLocked, Code: "locked", Status: http.StatusConflict})
	whoamiRoute = api.Route[api.None, whoami]{Method: http.MethodGet, Pattern: "/v1/whoami",
		RPC: rpc.Of[pb.WhoAmIRequest, pb.WhoAmIResponse](pbconnect.ControlTestServiceWhoAmIProcedure)}
	mineRoute = api.Route[api.None, api.OK]{Method: http.MethodGet, Pattern: "/v1/mine",
		RPC: rpc.Of[pb.MineRequest, pb.MineResponse](pbconnect.ControlTestServiceMineProcedure)}
	theirsRoute = api.Route[api.None, api.OK]{Method: http.MethodGet, Pattern: "/v1/theirs",
		RPC: rpc.Of[pb.TheirsRequest, pb.TheirsResponse](pbconnect.ControlTestServiceTheirsProcedure)}
	failRoute = api.Route[api.None, api.OK]{Method: http.MethodGet, Pattern: "/v1/fail/{what}",
		RPC: rpc.Of[pb.FailRequest, pb.FailResponse](pbconnect.ControlTestServiceFailProcedure)}
	echoRoute = api.Route[echo, echo]{Method: http.MethodPost, Pattern: "/v1/echo", Status: http.StatusCreated,
		RPC: rpc.Of[pb.EchoRequest, pb.EchoResponse](pbconnect.ControlTestServiceEchoProcedure)}
	hangRoute = api.Route[api.None, api.OK]{Method: http.MethodGet, Pattern: "/v1/hang",
		RPC: rpc.Of[pb.HangRequest, pb.HangResponse](pbconnect.ControlTestServiceHangProcedure)}
	countRoute = api.Route[api.None, echo]{Method: http.MethodGet, Pattern: "/v1/count", Stream: true,
		RPC: rpc.Of[pb.CountRequest, pb.CountResponse](pbconnect.ControlTestServiceCountProcedure)}
	myCountRoute = api.Route[api.None, echo]{Method: http.MethodGet, Pattern: "/v1/my-count", Stream: true,
		RPC: rpc.Of[pb.MyCountRequest, pb.MyCountResponse](pbconnect.ControlTestServiceMyCountProcedure)}
	foreverRt = api.Route[api.None, echo]{Method: http.MethodGet, Pattern: "/v1/forever", Stream: true,
		RPC: rpc.Of[pb.ForeverRequest, pb.ForeverResponse](pbconnect.ControlTestServiceForeverProcedure)}
	cutRoute = api.Route[api.None, echo]{Method: http.MethodGet, Pattern: "/v1/cut", Stream: true,
		RPC: rpc.Of[pb.CutRequest, pb.CutResponse](pbconnect.ControlTestServiceCutProcedure)}
	brokenRoute = api.Route[api.None, echo]{Method: http.MethodGet, Pattern: "/v1/broken", Stream: true,
		RPC: rpc.Of[pb.BrokenRequest, pb.BrokenResponse](pbconnect.ControlTestServiceBrokenProcedure)}
	helloRoute = api.Route[api.None, echo]{Method: http.MethodGet, Pattern: "/v1/hello", Unversioned: true,
		RPC: rpc.Of[pb.HelloRequest, pb.HelloResponse](pbconnect.ControlTestServiceHelloProcedure)}
	// newerEchoRoute and newRoute are the API as a newer build has it: a
	// field, and a method, this one lacks.
	newerEchoRoute = api.Route[newerEcho, echo]{Method: http.MethodPost, Pattern: "/v1/echo",
		RPC: rpc.Of[pb.EchoRequestNewer, pb.EchoResponse](pbconnect.ControlTestServiceEchoProcedure)}
	newRoute = api.Route[api.None, api.OK]{Method: http.MethodGet, Pattern: "/v1/new",
		RPC: rpc.Of[pb.MineRequest, pb.MineResponse]("/slopbot.controltest.v1.ControlTestService/New")}
)

type newerEcho struct {
	Text  string `json:"text"`
	Extra string `json:"extra"`
}

// wireName is which wire a test's client ends up on: "rpc", or "v1" as the
// client meets a daemon from before the RPCs.
type wireName string

// onEachWire runs a test of what a caller sees, which is the same on both.
func onEachWire(t *testing.T, test func(t *testing.T, w wireName)) {
	t.Helper()
	for _, w := range []wireName{"rpc", "v1"} {
		t.Run(string(w), func(t *testing.T) {
			t.Parallel()
			test(t, w)
		})
	}
}

// beforeRPCs is a daemon from before the RPCs as a client sees it: every
// method is a path it doesn't have, and nothing says it serves them.
type beforeRPCs struct {
	to http.RoundTripper
	// refused counts the RPCs.
	refused atomic.Int32
}

func (b *beforeRPCs) RoundTrip(r *http.Request) (*http.Response, error) {
	if isRPC(r) {
		b.refused.Add(1)
		if r.Body != nil {
			_ = r.Body.Close()
		}
		h := http.Header{}
		h.Set(APIVersionHeader, strconv.Itoa(api.Version))
		return &http.Response{StatusCode: http.StatusNotFound, Header: h, Request: r,
			Body: io.NopCloser(strings.NewReader(`{"error":"no such route","code":"no_route"}`))}, nil
	}
	resp, err := b.to.RoundTrip(r)
	if err == nil {
		resp.Header.Del(RPCHeader)
	}
	return resp, err
}

// testServer is a server with a route of each kind, and the hooks the tests
// steer them by.
type testServer struct {
	wire wireName
	sock string
	s    *Server
	logs *syncBuffer
	// hang is closed to release /hang.
	hang chan struct{}
	// echoed counts the calls /echo's handler answered.
	echoed atomic.Int32
}

type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func serve(t *testing.T, w wireName, resolver TokenResolver) *testServer {
	t.Helper()
	return serveWith(t, w, resolver, &ServerOptions{Version: "v1"})
}

// serveWith serves as o says; its logger and errors are the test's own.
func serveWith(t *testing.T, w wireName, resolver TokenResolver, o *ServerOptions) *testServer {
	t.Helper()
	ts := &testServer{wire: w, sock: filepath.Join(shortDir(t), "run", "s.sock"), logs: &syncBuffer{},
		hang: make(chan struct{})}
	l, err := Listen(ts.sock, quiet)
	require.NoError(t, err)
	o.Logger, o.Errors = slog.New(slog.NewTextHandler(ts.logs, nil)), testErrors
	ts.s = NewServer(o)
	Handle(ts.s, whoamiRoute, func(r *Request, _ *api.None) (*whoami, error) {
		return &whoami{Kind: int(r.By.Kind), Agent: string(r.By.Agent), Ticket: string(r.By.Ticket), PID: PeerPID(r.Context())}, nil
	})
	ok := func(*Request, *api.None) (*api.OK, error) { return &api.OK{OK: true}, nil }
	Handle(ts.s, mineRoute, ok)
	Handle(ts.s, theirsRoute, ok)
	Handle(ts.s, failRoute, func(r *Request, _ *api.None) (*api.OK, error) {
		if r.PathValue("what") == "locked" {
			return nil, fmt.Errorf("ticket 7: %w", errLocked)
		}
		return nil, errors.New("disk I/O error at /secret/path")
	})
	Handle(ts.s, echoRoute, func(_ *Request, in *echo) (*echo, error) {
		ts.echoed.Add(1)
		return in, nil
	})
	Handle(ts.s, helloRoute, func(*Request, *api.None) (*echo, error) { return &echo{Text: "hello"}, nil })
	Handle(ts.s, hangRoute, func(r *Request, _ *api.None) (*api.OK, error) {
		select {
		case <-ts.hang:
		case <-r.Context().Done():
		}
		return &api.OK{}, nil
	})
	count := func(_ *Request, _ *api.None, out *Stream[echo]) error {
		for _, s := range []string{"one", "two"} {
			if err := out.Send(&echo{Text: s}); err != nil {
				return err
			}
		}
		return nil
	}
	HandleStream(ts.s, countRoute, count)
	HandleStream(ts.s, myCountRoute, count)
	HandleStream(ts.s, foreverRt, func(r *Request, _ *api.None, out *Stream[echo]) error {
		_ = out.Send(&echo{Text: "first"})
		out.Flush()
		<-r.Context().Done()
		return r.Context().Err()
	})
	HandleStream(ts.s, cutRoute, func(_ *Request, _ *api.None, out *Stream[echo]) error {
		_ = out.Send(&echo{Text: "first"})
		out.Flush()
		// The connection cut mid-stream, as a daemon dying would.
		panic(http.ErrAbortHandler)
	})
	HandleStream(ts.s, brokenRoute, func(_ *Request, _ *api.None, out *Stream[echo]) error {
		_ = out.Send(&echo{Text: "first"})
		return errors.New("database is locked")
	})
	ts.s.Start(l, resolver)
	t.Cleanup(func() { close(ts.hang); _ = ts.s.Stop(context.Background()) })
	return ts
}

func (ts *testServer) client(token string, opts ...ClientOption) *Client {
	c := NewClient(ts.sock, token, append([]ClientOption{WithErrors(testErrors), WithVersion("v1")}, opts...)...)
	if ts.wire == "v1" {
		c.http.Transport = &beforeRPCs{to: c.http.Transport}
	}
	return c
}

// routeName is what the daemon logs a call to route under.
func routeName[In, Out any](w wireName, route api.Route[In, Out]) string {
	if w == "v1" {
		return route.String()
	}
	return route.RPC.Procedure()
}

func TestNoTokenIsTheUser(t *testing.T) {
	t.Parallel()
	onEachWire(t, func(t *testing.T, w wireName) {
		ts := serve(t, w, tokens{})
		got, err := Call(context.Background(), ts.client(""), whoamiRoute, nil)
		require.NoError(t, err)
		assert.Equal(t, int(ident.User), got.Kind)
		assert.Equal(t, os.Getpid(), got.PID, "the kernel's view of who connected")
	})
}

func TestAnAgentTokenIsThatAgent(t *testing.T) {
	t.Parallel()
	onEachWire(t, func(t *testing.T, w wireName) {
		tok, err := NewToken()
		require.NoError(t, err)
		ts := serve(t, w, tokens{tok: ident.AgentPrincipal("a1", "7")})
		got, err := Call(context.Background(), ts.client(tok), whoamiRoute, nil)
		require.NoError(t, err)
		assert.Equal(t, whoami{Kind: int(ident.Agent), Agent: "a1", Ticket: "7", PID: os.Getpid()}, *got)
	})
}

func TestAnUnknownTokenIsRefusedNotTreatedAsTheUser(t *testing.T) {
	t.Parallel()
	onEachWire(t, func(t *testing.T, w wireName) {
		ts := serve(t, w, tokens{})
		_, err := Call(context.Background(), ts.client("made-up"), whoamiRoute, nil)
		var apiErr *APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusUnauthorized, apiErr.Status)
		assert.ErrorIs(t, err, ErrUnknownToken)
	})
}

// A route's policy holds before its handler runs.
func TestARoutesPolicyIsEnforced(t *testing.T) {
	t.Parallel()
	onEachWire(t, func(t *testing.T, w wireName) {
		tok, err := NewToken()
		require.NoError(t, err)
		ts := serve(t, w, tokens{tok: ident.AgentPrincipal("a1", "7")})
		ctx := context.Background()

		_, err = Call(ctx, ts.client(tok), mineRoute, nil)
		assert.ErrorIs(t, err, ErrUserOnlyRoute)
		_, err = Call(ctx, ts.client(""), mineRoute, nil)
		assert.NoError(t, err)

		_, err = Call(ctx, ts.client(""), theirsRoute, nil)
		assert.ErrorIs(t, err, ErrAgentOnlyRoute)
		_, err = Call(ctx, ts.client(tok), theirsRoute, nil)
		assert.NoError(t, err)

		_, err = OpenStream(ctx, ts.client(tok), myCountRoute, nil)
		assert.ErrorIs(t, err, ErrUserOnlyRoute, "a stream is held to its policy too")
		stream, err := OpenStream(ctx, ts.client(""), myCountRoute, nil)
		require.NoError(t, err)
		assert.NoError(t, stream.Close())

		who := map[string]api.Who{}
		for _, r := range ts.s.Routes() {
			who[r.Pattern] = r.Who
		}
		assert.Equal(t, api.UserOnly, who["/v1/mine"])
		assert.Equal(t, api.AgentOnly, who["/v1/theirs"])
	})
}

// A refusal crosses the socket as its code, and comes back as its sentinel
// with the daemon's message.
func TestARefusalComesBackAsItsSentinel(t *testing.T) {
	t.Parallel()
	onEachWire(t, func(t *testing.T, w wireName) {
		ts := serve(t, w, tokens{})
		_, err := Call(context.Background(), ts.client(""), failRoute, nil, Params("locked"))
		assert.ErrorIs(t, err, errLocked)
		var apiErr *APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusConflict, apiErr.Status)
		assert.Equal(t, "locked", apiErr.Code)
		assert.Equal(t, "ticket 7: ticket is locked", apiErr.Message)
		assert.NotEmpty(t, apiErr.RequestID)
	})
}

// An error the registry doesn't know is the daemon's to read, not the
// client's: the client gets a request id the daemon's log has it under.
func TestAnUnknownErrorIsAGeneric500(t *testing.T) {
	t.Parallel()
	onEachWire(t, func(t *testing.T, w wireName) {
		ts := serve(t, w, tokens{})
		_, err := Call(context.Background(), ts.client(""), failRoute, nil, Params("other"))
		var apiErr *APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusInternalServerError, apiErr.Status)
		assert.ErrorIs(t, err, ErrInternal)
		assert.NotContains(t, apiErr.Message, "/secret/path")
		assert.Contains(t, apiErr.Message, apiErr.RequestID)
		assert.Contains(t, ts.logs.String(), "/secret/path")
		assert.Contains(t, ts.logs.String(), "request_id="+apiErr.RequestID)
	})
}

// Every refusal is in the daemon's log too, under the request id the
// client was given, so "why did that fail" can be answered from the log.
func TestARefusalIsLoggedUnderItsRequestID(t *testing.T) {
	t.Parallel()
	onEachWire(t, func(t *testing.T, w wireName) {
		ts := serve(t, w, tokens{})
		_, err := Call(context.Background(), ts.client(""), failRoute, nil, Params("locked"))
		var apiErr *APIError
		require.ErrorAs(t, err, &apiErr)
		logs := ts.logs.String()
		assert.Contains(t, logs, "level=INFO msg=\"control: request refused\"")
		assert.Contains(t, logs, "request_id="+apiErr.RequestID)
		assert.Contains(t, logs, "status=409 code=locked")
		assert.Contains(t, logs, routeName(w, failRoute))
	})
}

func TestABodyRoundTripsWithTheRoutesStatus(t *testing.T) {
	t.Parallel()
	onEachWire(t, func(t *testing.T, w wireName) {
		ts := serve(t, w, tokens{})
		got, err := Call(context.Background(), ts.client(""), echoRoute, &echo{Text: "hi"})
		require.NoError(t, err)
		assert.Equal(t, "hi", got.Text)
	})
}

func TestABodyTheDaemonCantReadIsABadRequest(t *testing.T) {
	t.Parallel()
	onEachWire(t, func(t *testing.T, w wireName) {
		ts := serve(t, w, tokens{})
		_, err := Call(context.Background(), ts.client(""), newerEchoRoute, &newerEcho{Text: "hi", Extra: "x"})
		assert.ErrorIs(t, err, ErrBadRequest)
		assert.NotErrorIs(t, err, ErrVersionSkew, "the same version: a bug, not skew")
	})
}

// After an upgrade the CLI is new and the daemon old until it restarts: a
// field or a route the daemon doesn't know is the skew, and says how to
// end it.
func TestVersionSkewIsNamed(t *testing.T) {
	t.Parallel()
	onEachWire(t, func(t *testing.T, w wireName) {
		ts := serveWith(t, w, tokens{}, &ServerOptions{Version: "v1"})
		newCLI := ts.client("", WithVersion("v2"))
		_, err := Call(context.Background(), newCLI, newerEchoRoute, &newerEcho{Extra: "x"})
		assert.ErrorIs(t, err, ErrVersionSkew)
		assert.ErrorContains(t, err, "slop-bot service restart")

		_, err = Call(context.Background(), newCLI, newRoute, nil)
		assert.ErrorIs(t, err, ErrVersionSkew, "a route the old daemon lacks")

		_, err = Call(context.Background(), ts.client(""), newRoute, nil)
		assert.ErrorIs(t, err, ErrNoRoute)
		assert.NotErrorIs(t, err, ErrVersionSkew)
	})
}

// The API version is checked before anything else, in both directions: a
// CLI newer than the daemon, and one older. Neither request reaches its
// handler, and both say which versions disagree and how to end it.
func TestAnAPIVersionMismatchIsRefusedBeforeTheHandler(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		cli, daemon int
		wantDaemon  string
		wantCLI     string
	}{
		{name: "newer CLI", cli: 3, daemon: 2, wantDaemon: "API v2", wantCLI: "API v3"},
		{name: "older CLI", cli: 2, daemon: 3, wantDaemon: "API v3", wantCLI: "API v2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			onEachWire(t, func(t *testing.T, w wireName) {
				ts := serveWith(t, w, tokens{}, &ServerOptions{Version: "d1", APIVersion: tc.daemon})
				c := ts.client("", WithVersion("c1"))
				c.api = tc.cli
				_, err := Call(context.Background(), c, echoRoute, &echo{Text: "hi"})
				require.ErrorIs(t, err, ErrVersionSkew)
				assert.EqualError(t, err, "the slop-bot CLI and daemon are different versions: the daemon runs "+tc.wantDaemon+
					" and this CLI "+tc.wantCLI+" (daemon build d1, CLI build c1); "+RestartHint)
				assert.Equal(t, int32(0), ts.echoed.Load(), "the handler ran for a request from another version")

				_, err = OpenStream(context.Background(), c, countRoute, nil)
				assert.ErrorIs(t, err, ErrVersionSkew, "a stream is checked too")

				hello, err := Call(context.Background(), c, helloRoute, nil)
				require.NoError(t, err, "an unversioned route answers every version")
				assert.Equal(t, "hello", hello.Text)
			})
		})
	}
}

func TestTheSameAPIVersionIsServed(t *testing.T) {
	t.Parallel()
	onEachWire(t, func(t *testing.T, w wireName) {
		ts := serveWith(t, w, tokens{}, &ServerOptions{Version: "d1", APIVersion: 4})
		c := ts.client("")
		c.api = 4
		_, err := Call(context.Background(), c, echoRoute, &echo{Text: "hi"})
		require.NoError(t, err)
		assert.Equal(t, int32(1), ts.echoed.Load())
	})
}

// The daemon refuses a request with no API version: a CLI from before them.
// Its refusal is worded for that CLI, which can't word it itself.
func TestTheDaemonRefusesARequestWithoutAnAPIVersion(t *testing.T) {
	t.Parallel()
	ts := serve(t, "rpc", tokens{})
	for _, path := range []string{"/v1/echo", echoRoute.RPC.Procedure()} {
		resp := ts.post(t, path, http.Header{}, `{"text":"hi"}`)
		assert.Equal(t, http.StatusBadRequest, resp.status, path)
		assert.Equal(t, strconv.Itoa(api.Version), resp.header.Get(APIVersionHeader), path)
		assert.Contains(t, resp.body, "this CLI no API version (it predates them)", path)
		assert.Equal(t, int32(0), ts.echoed.Load(), path)
	}
	assert.Contains(t, ts.post(t, "/v1/echo", http.Header{}, `{}`).body, `"code":"version_skew"`)
}

type rawAnswer struct {
	status int
	header http.Header
	body   string
}

// post sends JSON to path as it is, with none of the client's headers.
func (ts *testServer) post(t *testing.T, path string, h http.Header, body string) *rawAnswer {
	t.Helper()
	hc := &http.Client{Transport: &http.Transport{DialContext: Dialer(ts.sock), DisableKeepAlives: true}}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "http://slop-bot"+path, strings.NewReader(body))
	require.NoError(t, err)
	req.Header = h
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return &rawAnswer{status: resp.StatusCode, header: resp.Header, body: string(b)}
}

// The client refuses an answer without an API version: a daemon from
// before them, which acted on the request without checking it.
func TestTheClientRefusesAnAnswerWithoutAnAPIVersion(t *testing.T) {
	t.Parallel()
	sock := filepath.Join(shortDir(t), "s.sock")
	l, err := net.Listen("unix", sock)
	require.NoError(t, err)
	srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(VersionHeader, "old")
		WriteJSON(w, http.StatusOK, echo{Text: "hello"})
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })

	c := NewClient(sock, "", WithVersion("new"))
	_, err = Call(context.Background(), c, echoRoute, &echo{})
	require.ErrorIs(t, err, ErrVersionSkew)
	assert.ErrorContains(t, err, "the daemon runs no API version (it predates them) and this CLI API v")
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.True(t, Refused(err), "a skew is a refusal, not worth a follow's retry")

	hello, err := Call(context.Background(), c, helloRoute, nil)
	require.NoError(t, err, "an unversioned route reads any daemon's answer")
	assert.Equal(t, "hello", hello.Text)
}

func TestACallIsBoundedByTheClientsTimeout(t *testing.T) {
	t.Parallel()
	onEachWire(t, func(t *testing.T, w wireName) {
		ts := serve(t, w, tokens{})
		c := ts.client("")
		c.timeout = time.Millisecond
		_, err := Call(context.Background(), c, hangRoute, nil)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
	})
}

func TestARouteTimeoutReplacesTheClients(t *testing.T) {
	t.Parallel()
	onEachWire(t, func(t *testing.T, w wireName) {
		ts := serve(t, w, tokens{})
		long := hangRoute
		long.Timeout = time.Hour
		done := make(chan error, 1)
		go func() {
			c := ts.client("")
			c.timeout = time.Millisecond
			_, err := Call(context.Background(), c, long, nil)
			done <- err
		}()
		ts.hang <- struct{}{}
		assert.NoError(t, <-done)
	})
}

func TestTheDaemonEndingAStreamIsEOF(t *testing.T) {
	t.Parallel()
	onEachWire(t, func(t *testing.T, w wireName) {
		ts := serve(t, w, tokens{})
		s, err := OpenStream(context.Background(), ts.client(""), countRoute, nil)
		require.NoError(t, err)
		defer func() { _ = s.Close() }()
		var got []string
		for {
			v, err := s.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			require.NoError(t, err)
			got = append(got, v.Text)
		}
		assert.Equal(t, []string{"one", "two"}, got)
	})
}

// A stopping daemon ends its streams cleanly as far as HTTP goes; without
// the end marker, the reader knows the stream was lost, not finished.
func TestAStreamCutByAStopIsLost(t *testing.T) {
	t.Parallel()
	onEachWire(t, func(t *testing.T, w wireName) {
		ts := serve(t, w, tokens{})
		s, err := OpenStream(context.Background(), ts.client(""), foreverRt, nil)
		require.NoError(t, err)
		defer func() { _ = s.Close() }()
		v, err := s.Next()
		require.NoError(t, err)
		assert.Equal(t, "first", v.Text)

		// Without cancelling request contexts, Shutdown would wait on the
		// stream until this context's deadline; with no deadline, forever.
		require.NoError(t, ts.s.Stop(context.Background()))
		_, err = s.Next()
		assert.ErrorIs(t, err, ErrStreamLost)
	})
}

// A stream lost midway is opened again, and what came meanwhile is the
// reader's to catch up on before the stream goes on.
// A stream that fails once it has begun can't be answered with an error
// status any more: the failure is logged, and the client sees the stream
// lost, which it may resume.
func TestAStreamThatFailsMidwayIsLoggedAndLost(t *testing.T) {
	t.Parallel()
	onEachWire(t, func(t *testing.T, w wireName) {
		ts := serve(t, w, tokens{})
		s, err := OpenStream(context.Background(), ts.client(""), brokenRoute, nil)
		require.NoError(t, err)
		defer func() { _ = s.Close() }()
		_, err = s.Next()
		require.NoError(t, err)
		_, err = s.Next()
		assert.ErrorIs(t, err, ErrStreamLost)
		assert.Contains(t, ts.logs.String(), "database is locked")
		assert.Contains(t, ts.logs.String(), routeName(w, brokenRoute))
	})
}

func TestFollowResumesALostStream(t *testing.T) {
	t.Parallel()
	onEachWire(t, func(t *testing.T, w wireName) {
		ts := serve(t, w, tokens{})
		c := ts.client("")
		opens, lost, reconnected := 0, 0, 0
		var got []string
		err := Follow(context.Background(), &FollowOptions[echo]{
			Open: func(ctx context.Context) (*StreamReader[echo], error) {
				opens++
				switch opens {
				case 1:
					return OpenStream(ctx, c, cutRoute, nil)
				case 2:
					return OpenStream(ctx, c, countRoute, nil)
				}
				// A refusal ends the follow, so a stream wrongly taken for lost
				// fails the test rather than hanging it.
				return nil, &APIError{Status: http.StatusConflict, Message: "opened again"}
			},
			Each: func(v *echo, _ []byte) error { got = append(got, v.Text); return nil },
			Lost: func(err error) { lost++; assert.ErrorIs(t, err, ErrStreamLost) },
			Opened: func(_ context.Context, resumed bool) error {
				if resumed {
					reconnected++
				}
				return nil
			},
			RetryEvery: time.Millisecond, RetryMax: time.Millisecond,
		})
		require.NoError(t, err, "the second stream the daemon ended")
		assert.Equal(t, []string{"first", "one", "two"}, got)
		assert.Equal(t, 1, lost)
		assert.Equal(t, 1, reconnected)
	})
}

// The daemon going away during what a follow does once its stream is
// open (its first catch-up read, say) is the stream lost, not the follow's
// end, the first time as much as later.
func TestADaemonLostAsAFollowOpensIsResumed(t *testing.T) {
	t.Parallel()
	onEachWire(t, func(t *testing.T, w wireName) {
		ts := serve(t, w, tokens{})
		c := ts.client("")
		var opens []bool
		var got []string
		err := Follow(context.Background(), &FollowOptions[echo]{
			Open: func(ctx context.Context) (*StreamReader[echo], error) { return OpenStream(ctx, c, countRoute, nil) },
			Each: func(v *echo, _ []byte) error { got = append(got, v.Text); return nil },
			Opened: func(_ context.Context, resumed bool) error {
				opens = append(opens, resumed)
				if !resumed {
					return AsLost(&NotRunningError{Socket: "s", Err: errors.New("connection refused")})
				}
				return nil
			},
			RetryEvery: time.Millisecond, RetryMax: time.Millisecond,
		})
		require.NoError(t, err)
		assert.Equal(t, []bool{false, true}, opens)
		assert.Equal(t, []string{"one", "two"}, got, "the first stream, given up on, wasn't read")
	})
}

func TestFollowGivesUpOnARefusal(t *testing.T) {
	t.Parallel()
	onEachWire(t, func(t *testing.T, w wireName) {
		ts := serve(t, w, tokens{})
		c := ts.client("")
		opens := 0
		err := Follow(context.Background(), &FollowOptions[echo]{
			Open: func(ctx context.Context) (*StreamReader[echo], error) {
				opens++
				if opens == 1 {
					return OpenStream(ctx, c, cutRoute, nil)
				}
				return OpenStream(ctx, ts.client("made-up"), countRoute, nil)
			},
			Each:       func(*echo, []byte) error { return nil },
			RetryEvery: time.Millisecond, RetryMax: time.Millisecond,
		})
		assert.ErrorIs(t, err, ErrUnknownToken)
	})
}

func TestNoDaemonNamesTheSocket(t *testing.T) {
	t.Parallel()
	sock := filepath.Join(shortDir(t), "absent.sock")
	_, err := Call(context.Background(), NewClient(sock, ""), whoamiRoute, nil)
	var nr *NotRunningError
	require.ErrorAs(t, err, &nr)
	assert.Contains(t, err.Error(), sock)
}

func TestSocketAndDirectoryAreOwnerOnly(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(shortDir(t), "run")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	sock := filepath.Join(dir, "s.sock")
	l, err := Listen(sock, quiet)
	require.NoError(t, err)
	defer func() { _ = l.Close() }()

	di, err := os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), di.Mode().Perm(), "a pre-existing loose directory is tightened")
	si, err := os.Stat(sock)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), si.Mode().Perm())
}

func TestAStaleSocketIsReplacedButALiveOneIsRefused(t *testing.T) {
	t.Parallel()
	sock := filepath.Join(shortDir(t), "s.sock")
	require.NoError(t, os.WriteFile(sock, nil, 0o600)) // left by a dead daemon
	l, err := Listen(sock, quiet)
	require.NoError(t, err)
	defer func() { _ = l.Close() }()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()

	_, err = Listen(sock, quiet)
	assert.ErrorContains(t, err, "already listening")
}

func TestOtherUIDsAreDropped(t *testing.T) {
	t.Parallel()
	sock := filepath.Join(shortDir(t), "s.sock")
	l, err := Listen(sock, quiet)
	require.NoError(t, err)
	defer func() { _ = l.Close() }()
	var calls atomic.Int32
	l.peer = func(*net.UnixConn) (peerCred, error) {
		if calls.Add(1) == 1 {
			return peerCred{uid: l.uid + 1}, nil // the first caller is someone else
		}
		return peerCred{uid: l.uid}, nil
	}
	// Every connection Accept returns is greeted, so a greeting proves the
	// connection got through.
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("hi"))
			_ = c.Close()
		}
	}()

	stranger, err := net.Dial("unix", sock)
	require.NoError(t, err)
	defer func() { _ = stranger.Close() }()
	_, err = bufio.NewReader(stranger).ReadByte()
	assert.Error(t, err, "the stranger is closed without a greeting")

	user, err := net.Dial("unix", sock)
	require.NoError(t, err)
	defer func() { _ = user.Close() }()
	b, err := bufio.NewReader(user).ReadByte()
	require.NoError(t, err)
	assert.Equal(t, byte('h'), b, "the user's own connection is accepted")
}

func TestPeerIsTheRealUIDAndPID(t *testing.T) {
	t.Parallel()
	sock := filepath.Join(shortDir(t), "s.sock")
	l, err := Listen(sock, quiet)
	require.NoError(t, err)
	defer func() { _ = l.Close() }()
	got := make(chan peerCred, 1)
	go func() {
		c, err := l.Listener.Accept()
		if err != nil {
			got <- peerCred{uid: -2}
			return
		}
		cred, _ := peerOf(c.(*net.UnixConn))
		_ = c.Close()
		got <- cred
	}()
	c, err := net.Dial("unix", sock)
	require.NoError(t, err)
	defer func() { _ = c.Close() }()
	assert.Equal(t, peerCred{uid: os.Getuid(), pid: os.Getpid()}, <-got)
}

func TestCloseRemovesTheSocket(t *testing.T) {
	t.Parallel()
	sock := filepath.Join(shortDir(t), "s.sock")
	l, err := Listen(sock, quiet)
	require.NoError(t, err)
	require.NoError(t, l.Close())
	_, err = os.Stat(sock)
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestAnErrorsCodeIsItsFirstMatch(t *testing.T) {
	t.Parallel()
	errSpecific := fmt.Errorf("%w: specifically", errLocked)
	errs := NewErrors(ErrorCode{errSpecific, "specific", http.StatusForbidden}, ErrorCode{errLocked, "locked", http.StatusConflict})
	assert.Equal(t, "specific", errs.For(fmt.Errorf("wrap: %w", errSpecific)).Code)
	assert.Equal(t, "locked", errs.For(errLocked).Code)
	assert.Equal(t, "bad_request", errs.For(fmt.Errorf("%w: x", ErrBadRequest)).Code)
	assert.Equal(t, "internal", errs.For(errors.New("other")).Code)
	assert.Nil(t, errs.Sentinel("from_a_newer_daemon"))
	assert.Panics(t, func() { NewErrors(ErrorCode{errLocked, "bad_request", http.StatusConflict}) }, "a code taken twice")
}

// Only the daemon saying no ends a reconnect (an attached TUI, a follow): a
// daemon failing a request, or not answering, is retried, and a follow's
// own call meeting that is its stream lost.
func TestARefusalIsToldApartFromTheDaemonGoing(t *testing.T) {
	t.Parallel()
	refused := fmt.Errorf("reattaching: %w", &APIError{Status: http.StatusConflict, Message: "handed back"})
	busy := &APIError{Status: http.StatusInternalServerError, Message: "database is locked"}
	cut := &url.Error{Op: "Post", URL: "http://slop-bot/v1/inbox/ack", Err: io.EOF}
	down := &NotRunningError{Socket: "s", Err: errors.New("connection refused")}
	stdout := errors.New("write /dev/stdout: broken pipe")

	assert.True(t, Refused(refused))
	for _, err := range []error{busy, cut, down, stdout} {
		assert.False(t, Refused(err), "%v", err)
	}
	for _, err := range []error{busy, cut, down} {
		assert.True(t, Unreachable(err), "%v", err)
		assert.ErrorIs(t, AsLost(err), ErrStreamLost, "%v", err)
	}
	for _, err := range []error{refused, stdout} {
		assert.False(t, Unreachable(err), "%v", err)
		assert.Equal(t, err, AsLost(err), "%v", err)
	}
	assert.NoError(t, AsLost(nil))
}

func TestHashTokenIsStableAndNotTheToken(t *testing.T) {
	t.Parallel()
	assert.Equal(t, HashToken("x"), HashToken("x"))
	assert.NotEqual(t, "x", HashToken("x"))
	a, err := NewToken()
	require.NoError(t, err)
	b, err := NewToken()
	require.NoError(t, err)
	assert.NotEqual(t, a, b)
}
