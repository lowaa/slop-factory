package control

import (
	"bufio"
	"context"
	"encoding/json"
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

	"github.com/lowaa/slop-factory/harness/testwait"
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
	errLocked       = errors.New("ticket is locked")
	errAgentWaiting = errors.New("the agent is finishing")
	testErrors      = NewErrors(ErrorCode{Err: errLocked, Code: "locked", Status: http.StatusConflict}).Quiet(errAgentWaiting)
	whoamiRoute     = api.Route[api.None, whoami]{
		RPC: rpc.Of[pb.WhoAmIRequest, pb.WhoAmIResponse](pbconnect.ControlTestServiceWhoAmIProcedure)}
	mineRoute = api.Route[api.None, api.OK]{
		RPC: rpc.Of[pb.MineRequest, pb.MineResponse](pbconnect.ControlTestServiceMineProcedure)}
	theirsRoute = api.Route[api.None, api.OK]{
		RPC: rpc.Of[pb.TheirsRequest, pb.TheirsResponse](pbconnect.ControlTestServiceTheirsProcedure)}
	failRoute = api.Route[api.None, api.OK]{
		RPC: rpc.Of[pb.FailRequest, pb.FailResponse](pbconnect.ControlTestServiceFailProcedure)}
	echoRoute = api.Route[echo, echo]{
		RPC: rpc.Of[pb.EchoRequest, pb.EchoResponse](pbconnect.ControlTestServiceEchoProcedure)}
	hangRoute = api.Route[api.None, api.OK]{
		RPC: rpc.Of[pb.HangRequest, pb.HangResponse](pbconnect.ControlTestServiceHangProcedure)}
	countRoute = api.Route[api.None, echo]{Stream: true,
		RPC: rpc.Of[pb.CountRequest, pb.CountResponse](pbconnect.ControlTestServiceCountProcedure)}
	myCountRoute = api.Route[api.None, echo]{Stream: true,
		RPC: rpc.Of[pb.MyCountRequest, pb.MyCountResponse](pbconnect.ControlTestServiceMyCountProcedure)}
	foreverRt = api.Route[api.None, echo]{Stream: true,
		RPC: rpc.Of[pb.ForeverRequest, pb.ForeverResponse](pbconnect.ControlTestServiceForeverProcedure)}
	cutRoute = api.Route[api.None, echo]{Stream: true,
		RPC: rpc.Of[pb.CutRequest, pb.CutResponse](pbconnect.ControlTestServiceCutProcedure)}
	brokenRoute = api.Route[api.None, echo]{Stream: true,
		RPC: rpc.Of[pb.BrokenRequest, pb.BrokenResponse](pbconnect.ControlTestServiceBrokenProcedure)}
	helloRoute = api.Route[api.None, echo]{Unversioned: true,
		RPC: rpc.Of[pb.HelloRequest, pb.HelloResponse](pbconnect.ControlTestServiceHelloProcedure)}
	// newerEchoRoute and newRoute are the API as a newer build has it: a
	// field, and a method, this one lacks.
	newerEchoRoute = api.Route[newerEcho, echo]{
		RPC: rpc.Of[pb.EchoRequestNewer, pb.EchoResponse](pbconnect.ControlTestServiceEchoProcedure)}
	newRoute = api.Route[api.None, api.OK]{
		RPC: rpc.Of[pb.MineRequest, pb.MineResponse]("/slopbot.controltest.v1.ControlTestService/New")}
)

type newerEcho struct {
	Text  string `json:"text"`
	Extra string `json:"extra"`
}

// testServer is a server with a route of each kind, and the hooks the tests
// steer them by.
type testServer struct {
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

func serve(t *testing.T, resolver TokenResolver) *testServer {
	t.Helper()
	return serveWith(t, resolver, &ServerOptions{Version: "v1"})
}

// serveWith serves as o says; its logger and errors are the test's own.
func serveWith(t *testing.T, resolver TokenResolver, o *ServerOptions) *testServer {
	t.Helper()
	ts := &testServer{sock: filepath.Join(shortDir(t), "run", "s.sock"), logs: &syncBuffer{},
		hang: make(chan struct{})}
	l, err := Listen(ts.sock, quiet)
	require.NoError(t, err)
	o.Logger, o.Errors = slog.New(slog.NewTextHandler(ts.logs, &slog.HandlerOptions{Level: slog.LevelDebug})), testErrors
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
		if r.PathValue("what") == "finishing" {
			return nil, fmt.Errorf("ticket 7: %w: %w", errLocked, errAgentWaiting)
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
	return NewClient(ts.sock, token, append([]ClientOption{WithErrors(testErrors), WithVersion("v1")}, opts...)...)
}

func TestNoTokenIsTheUser(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
	got, err := Call(context.Background(), ts.client(""), whoamiRoute, nil)
	require.NoError(t, err)
	assert.Equal(t, int(ident.User), got.Kind)
	assert.Equal(t, os.Getpid(), got.PID, "the kernel's view of who connected")
}

func TestAnAgentTokenIsThatAgent(t *testing.T) {
	t.Parallel()
	tok, err := NewToken()
	require.NoError(t, err)
	ts := serve(t, tokens{tok: ident.AgentPrincipal("a1", "7")})
	got, err := Call(context.Background(), ts.client(tok), whoamiRoute, nil)
	require.NoError(t, err)
	assert.Equal(t, whoami{Kind: int(ident.Agent), Agent: "a1", Ticket: "7", PID: os.Getpid()}, *got)
}

func TestAnUnknownTokenIsRefusedNotTreatedAsTheUser(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
	_, err := Call(context.Background(), ts.client("made-up"), whoamiRoute, nil)
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusUnauthorized, apiErr.Status)
	assert.ErrorIs(t, err, ErrUnknownToken)
}

// A route's policy holds before its handler runs.
func TestARoutesPolicyIsEnforced(t *testing.T) {
	t.Parallel()
	tok, err := NewToken()
	require.NoError(t, err)
	ts := serve(t, tokens{tok: ident.AgentPrincipal("a1", "7")})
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
		who[r.Procedure] = r.Who
	}
	assert.Equal(t, api.UserOnly, who[mineRoute.RPC.Procedure()])
	assert.Equal(t, api.AgentOnly, who[theirsRoute.RPC.Procedure()])
}

// A refusal crosses the socket as its code, and comes back as its sentinel
// with the daemon's message.
func TestARefusalComesBackAsItsSentinel(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
	_, err := Call(context.Background(), ts.client(""), failRoute, nil, Params("locked"))
	assert.ErrorIs(t, err, errLocked)
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusConflict, apiErr.Status)
	assert.Equal(t, "locked", apiErr.Code)
	assert.Equal(t, "ticket 7: ticket is locked", apiErr.Message)
	assert.NotEmpty(t, apiErr.RequestID)
}

// An error the registry doesn't know is the daemon's to read, not the
// client's: the client gets a request id the daemon's log has it under.
func TestAnUnknownErrorIsAGeneric500(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
	_, err := Call(context.Background(), ts.client(""), failRoute, nil, Params("other"))
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusInternalServerError, apiErr.Status)
	assert.ErrorIs(t, err, ErrInternal)
	assert.NotContains(t, apiErr.Message, "/secret/path")
	assert.Contains(t, apiErr.Message, apiErr.RequestID)
	assert.Contains(t, ts.logs.String(), "/secret/path")
	assert.Contains(t, ts.logs.String(), "request_id="+apiErr.RequestID)
}

// Every refusal is in the daemon's log too, under the request id the
// client was given, so "why did that fail" can be answered from the log.
func TestARefusalIsLoggedUnderItsRequestID(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
	_, err := Call(context.Background(), ts.client(""), failRoute, nil, Params("locked"))
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	logs := ts.logs.String()
	assert.Contains(t, logs, "level=INFO msg=\"control: request refused\"")
	assert.Contains(t, logs, "request_id="+apiErr.RequestID)
	assert.Contains(t, logs, "status=409 code=locked")
	assert.Contains(t, logs, failRoute.RPC.Procedure())
}

func TestAQuietRefusalIsLoggedAtDebugNotInfo(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
	for range 3 {
		_, err := Call(context.Background(), ts.client(""), failRoute, nil, Params("finishing"))
		assert.ErrorIs(t, err, errLocked)
	}
	logs := ts.logs.String()
	assert.NotContains(t, logs, `level=INFO msg="control: request refused"`)
	assert.Equal(t, 3, strings.Count(logs, `level=DEBUG msg="control: request refused"`))
}

func TestABodyRoundTrips(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
	got, err := Call(context.Background(), ts.client(""), echoRoute, &echo{Text: "hi"})
	require.NoError(t, err)
	assert.Equal(t, "hi", got.Text)
}

func TestABodyTheDaemonCantReadIsABadRequest(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
	_, err := Call(context.Background(), ts.client(""), newerEchoRoute, &newerEcho{Text: "hi", Extra: "x"})
	assert.ErrorIs(t, err, ErrBadRequest)
	assert.NotErrorIs(t, err, ErrVersionSkew, "the same version: a bug, not skew")
}

// After an upgrade the CLI is new and the daemon old until it restarts: a
// field or a route the daemon doesn't know is the skew, and says how to
// end it.
func TestVersionSkewIsNamed(t *testing.T) {
	t.Parallel()
	ts := serveWith(t, tokens{}, &ServerOptions{Version: "v1"})
	newCLI := ts.client("", WithVersion("v2"))
	_, err := Call(context.Background(), newCLI, newerEchoRoute, &newerEcho{Extra: "x"})
	assert.ErrorIs(t, err, ErrVersionSkew)
	assert.ErrorContains(t, err, "slop-bot service restart")

	_, err = Call(context.Background(), newCLI, newRoute, nil)
	assert.ErrorIs(t, err, ErrVersionSkew, "a route the old daemon lacks")

	_, err = Call(context.Background(), ts.client(""), newRoute, nil)
	assert.ErrorIs(t, err, ErrNoRoute)
	assert.NotErrorIs(t, err, ErrVersionSkew)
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
			ts := serveWith(t, tokens{}, &ServerOptions{Version: "d1", APIVersion: tc.daemon})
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
	}
}

func TestTheSameAPIVersionIsServed(t *testing.T) {
	t.Parallel()
	ts := serveWith(t, tokens{}, &ServerOptions{Version: "d1", APIVersion: 4})
	c := ts.client("")
	c.api = 4
	_, err := Call(context.Background(), c, echoRoute, &echo{Text: "hi"})
	require.NoError(t, err)
	assert.Equal(t, int32(1), ts.echoed.Load())
}

// The daemon refuses a request with no API version: a CLI from before them.
// Its refusal is worded for that CLI, which can't word it itself.
func TestTheDaemonRefusesARequestWithoutAnAPIVersion(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
	resp := ts.post(t, echoRoute.RPC.Procedure(), http.Header{}, `{"text":"hi"}`)
	assert.Equal(t, http.StatusBadRequest, resp.status)
	assert.Equal(t, strconv.Itoa(api.Version), resp.header.Get(APIVersionHeader))
	assert.Contains(t, resp.body, "this CLI no API version (it predates them)")
	assert.Equal(t, int32(0), ts.echoed.Load())
}

// A CLI from before the RPCs calls paths the daemon no longer has. It reads
// the refusal as JSON, and tells the skew by its code and the daemon's build.
func TestACLIFromBeforeTheRPCsIsToldThereIsNoSuchRoute(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
	h := func() http.Header {
		return http.Header{APIVersionHeader: {strconv.Itoa(api.Version)}, VersionHeader: {"v0"}}
	}
	resp := ts.post(t, "/v1/echo", h(), `{"text":"hi"}`)
	assert.Equal(t, http.StatusNotFound, resp.status)
	assert.Equal(t, strconv.Itoa(api.Version), resp.header.Get(APIVersionHeader))
	assert.Equal(t, "v1", resp.header.Get(VersionHeader))
	var eb ErrorBody
	require.NoError(t, json.Unmarshal([]byte(resp.body), &eb))
	assert.Equal(t, "no_route", eb.Code)
	assert.NotEmpty(t, eb.RequestID)

	unknown := h()
	unknown.Set("Authorization", "Bearer made-up")
	resp = ts.post(t, "/v1/echo", unknown, `{}`)
	assert.Equal(t, http.StatusUnauthorized, resp.status)
	assert.Contains(t, resp.body, `"code":"unknown_token"`)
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
	req, err := http.NewRequestWithContext(testwait.Context(t, "the answer to POST "+path), http.MethodPost, "http://slop-bot"+path, strings.NewReader(body))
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
	srv := &http.Server{ReadHeaderTimeout: testwait.Limit, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
}

func TestACallIsBoundedByTheClientsTimeout(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
	c := ts.client("")
	c.timeout = time.Millisecond
	_, err := Call(context.Background(), c, hangRoute, nil)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestARouteTimeoutReplacesTheClients(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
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
}

func TestTheDaemonEndingAStreamIsEOF(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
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
}

// A stopping daemon ends its streams cleanly as far as HTTP goes; without
// the daemon's own end, the reader knows the stream was lost, not finished.
func TestAStreamCutByAStopIsLost(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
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
}

// A stream lost midway is opened again, and what came meanwhile is the
// reader's to catch up on before the stream goes on.
// A stream that fails once it has begun can't be answered with an error
// status any more: the failure is logged, and the client sees the stream
// lost, which it may resume.
func TestAStreamThatFailsMidwayIsLoggedAndLost(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
	s, err := OpenStream(context.Background(), ts.client(""), brokenRoute, nil)
	require.NoError(t, err)
	defer func() { _ = s.Close() }()
	_, err = s.Next()
	require.NoError(t, err)
	_, err = s.Next()
	assert.ErrorIs(t, err, ErrStreamLost)
	assert.Contains(t, ts.logs.String(), "database is locked")
	assert.Contains(t, ts.logs.String(), brokenRoute.RPC.Procedure())
}

func TestFollowResumesALostStream(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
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
}

// The daemon going away during what a follow does once its stream is
// open (its first catch-up read, say) is the stream lost, not the follow's
// end, the first time as much as later.
func TestADaemonLostAsAFollowOpensIsResumed(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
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
}

func TestFollowGivesUpOnARefusal(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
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
	cut := &url.Error{Op: "Post", URL: "http://slop-bot/slopbot.v1.MessageService/AckInbox", Err: io.EOF}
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

// The CLI's build is only told to a daemon that has one to compare with.
func TestAClientNamesItsBuildOnlyWhenItHasOne(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		version string
		want    []string
	}{
		{"v1", []string{"v1"}},
		{"", nil},
	} {
		h := http.Header{}
		NewClient("unused", "", WithVersion(tc.version)).identify(h)
		assert.Equal(t, tc.want, h.Values(VersionHeader), "version %q", tc.version)
		assert.Equal(t, []string{strconv.Itoa(api.Version)}, h.Values(APIVersionHeader))
	}
}

// Another build is only the cause of a refusal when both builds are known
// and differ.
func TestABuildIsSkewedOnlyWhenBothAreKnownAndDiffer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, daemon, cli string
		want              bool
	}{
		{"another build", "v2", "v1", true},
		{"the same build", "v1", "v1", false},
		{"a daemon with no build", "", "v1", false},
		{"a client with no build", "v2", "", false},
	} {
		assert.Equal(t, tc.want, NewClient("unused", "", WithVersion(tc.cli)).skewed(tc.daemon), tc.name)
	}
}

// An older daemon refusing what it can't know is the skew, not the request;
// a refusal that is the call's own, or already the skew, is left as it was.
func TestARefusalFromAnotherBuildIsSkewOnlyWhenTheDaemonCouldntKnow(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, code, build string
		// rewritten is the refusal made the skew, whatever it said.
		rewritten bool
	}{
		{"no route", "no_route", "v2", true},
		{"a bad request", "bad_request", "v2", true},
		{"an uncoded refusal", "", "v2", true},
		{"a refusal of the call's own", "locked", "v2", false},
		{"an internal error", "internal", "v2", false},
		{"a bad request of the same build", "bad_request", "v1", false},
		{"a skew the daemon named itself", "version_skew", "v2", false},
	} {
		c := NewClient("unused", "", WithVersion("v1"), WithErrors(testErrors))
		e := c.refused(http.StatusBadRequest, &ErrorBody{Code: tc.code, Error: "as the daemon said"}, tc.build)
		assert.Equal(t, tc.rewritten, e.Message != "as the daemon said", tc.name)
		assert.Equal(t, tc.rewritten || tc.code == "version_skew", errors.Is(e, ErrVersionSkew), tc.name)
	}
}

func TestBuildsAreDescribedOnlyWhenBothAreKnown(t *testing.T) {
	t.Parallel()
	assert.Equal(t, " (daemon build d1, CLI build c1)", describeBuilds("d1", "c1"))
	assert.Empty(t, describeBuilds("d1", ""))
	assert.Empty(t, describeBuilds("", "c1"))
}

func TestCancelDependentsCrossTheWireAsTheyWere(t *testing.T) {
	t.Parallel()
	assert.Nil(t, dependentsFromWire(nil))
	want := &api.CancelDependents{Ticket: "7", Choices: []string{"cancel", "keep"}, Dependents: []api.Dependent{
		{WaitsOn: "7", Ticket: api.TicketRef{ID: "8", Title: "after", Status: "queued"}}}}
	assert.Equal(t, want, dependentsFromWire(dependentsToWire(want)))
}

// An error code with any part missing would answer wrongly later, so it
// fails when the registry is made.
func TestAnIncompleteErrorCodeIsRefused(t *testing.T) {
	t.Parallel()
	for name, code := range map[string]ErrorCode{
		"no code":   {Err: errLocked, Status: http.StatusConflict},
		"no error":  {Code: "locked", Status: http.StatusConflict},
		"no status": {Err: errLocked, Code: "locked"},
	} {
		assert.Panics(t, func() { NewErrors(code) }, name)
	}
}

// A refused connection is logged the 1st, 2nd, 4th, 8th... time, so one who
// can reach the socket can't flood the log.
func TestRefusedConnectionsAreLoggedLessAndLess(t *testing.T) {
	t.Parallel()
	logs := &syncBuffer{}
	l, err := Listen(filepath.Join(shortDir(t), "s.sock"), slog.New(slog.NewTextHandler(logs, nil)))
	require.NoError(t, err)
	defer func() { _ = l.Close() }()
	const strangers = 5
	var calls int
	l.peer = func(*net.UnixConn) (peerCred, error) {
		calls++
		if calls <= strangers {
			return peerCred{uid: l.uid + 1}, nil
		}
		return peerCred{uid: l.uid}, nil
	}
	for range strangers + 1 {
		c, err := net.Dial("unix", l.path)
		require.NoError(t, err)
		defer func() { _ = c.Close() }()
	}
	var c net.Conn
	require.True(t, testwait.Do(t, "the owner's connection to be accepted", func() { c, err = l.Accept() }))
	require.NoError(t, err)
	_ = c.Close()

	assert.Equal(t, 3, strings.Count(logs.String(), "refused a connection"), logs.String())
	for _, n := range []int{1, 2, 4} {
		assert.Contains(t, logs.String(), "refused_so_far="+strconv.Itoa(n)+"\n")
	}
}

// Closing is quiet about a socket file that has already gone, and loud
// about one it can't remove.
func TestCloseReportsOnlyASocketItCantRemove(t *testing.T) {
	t.Parallel()
	gone := filepath.Join(shortDir(t), "s.sock")
	l, err := Listen(gone, quiet)
	require.NoError(t, err)
	require.NoError(t, os.Remove(gone))
	assert.NoError(t, l.Close())

	l, err = Listen(filepath.Join(shortDir(t), "s.sock"), quiet)
	require.NoError(t, err)
	stuck := filepath.Join(shortDir(t), "stuck")
	require.NoError(t, os.MkdirAll(filepath.Join(stuck, "inside"), 0o700))
	l.path = stuck
	assert.Error(t, l.Close())
}

// connRecorder keeps the connections a listener accepted.
type connRecorder struct {
	net.Listener
	mu    sync.Mutex
	conns []*net.UnixConn
}

func (r *connRecorder) Accept() (net.Conn, error) {
	c, err := r.Listener.Accept()
	if uc, ok := c.(*net.UnixConn); ok {
		r.mu.Lock()
		r.conns = append(r.conns, uc)
		r.mu.Unlock()
	}
	return c, err
}

// A request that outlasts a stop's patience is cut off, not left running
// on a connection the daemon has given up on.
func TestAStopThatRunsOutOfPatienceClosesWhatIsInFlight(t *testing.T) {
	t.Parallel()
	l, err := Listen(filepath.Join(shortDir(t), "run", "s.sock"), quiet)
	require.NoError(t, err)
	rec := &connRecorder{Listener: l.Listener}
	l.Listener = rec
	s := NewServer(&ServerOptions{Logger: quiet, Version: "v1"})
	started, release := make(chan struct{}), make(chan struct{})
	// It ignores its context, as a handler stuck in a call would.
	Handle(s, hangRoute, func(*Request, *api.None) (*api.OK, error) {
		close(started)
		<-release
		return &api.OK{}, nil
	})
	s.Start(l, tokens{})
	t.Cleanup(func() { close(release) })
	go func() {
		_, _ = Call(testwait.Context(t, "the hanging call"), NewClient(l.path, "", WithVersion("v1")), hangRoute, nil)
	}()
	testwait.Recv(t, "the handler to start", started)

	impatient, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, s.Stop(impatient), context.Canceled)

	rec.mu.Lock()
	defer rec.mu.Unlock()
	require.Len(t, rec.conns, 1)
	// A deadline in the past fails a read that is still open as a timeout;
	// a closed connection fails it as closed.
	_ = rec.conns[0].SetReadDeadline(time.Unix(1, 0))
	_, err = rec.conns[0].Read(make([]byte, 1))
	assert.ErrorIs(t, err, net.ErrClosed)
}

// A CLI of another build is blamed for a request the daemon can't read; one
// of the same build, or that names none, is not.
func TestAnUnreadableRequestIsSkewOnlyFromAnotherBuild(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
	for _, tc := range []struct {
		name, build, code string
	}{
		{"another build", "v0", "version_skew"},
		{"the same build", "v1", "bad_request"},
		{"no build", "", "bad_request"},
	} {
		h := http.Header{APIVersionHeader: {strconv.Itoa(api.Version)}}
		if tc.build != "" {
			h.Set(VersionHeader, tc.build)
		}
		got := ts.post(t, echoRoute.RPC.Procedure(), h, `{"not`)
		assert.Equal(t, http.StatusBadRequest, got.status, tc.name)
		assert.Contains(t, got.body, `"code":"`+tc.code+`"`, tc.name)
	}
}
