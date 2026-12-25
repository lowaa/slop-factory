package control

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"

	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/controltest/v1"
	pbconnect "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/controltest/v1/controltestv1connect"
	apipb "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/api/rpc"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// noRPCs is a daemon from before the RPCs: it answers each as a path it
// doesn't have, once it has read some of the body.
type noRPCs struct {
	t     *testing.T
	reads int64
	calls int
}

func (d *noRPCs) RoundTrip(r *http.Request) (*http.Response, error) {
	d.calls++
	_, err := io.CopyN(io.Discard, r.Body, d.reads)
	require.NoError(d.t, err)
	_ = r.Body.Close()
	h := http.Header{}
	h.Set(APIVersionHeader, strconv.Itoa(api.Version))
	h.Set(VersionHeader, "old")
	return &http.Response{StatusCode: http.StatusNotFound, Header: h, Request: r, Body: io.NopCloser(strings.NewReader(`{"code":"no_route"}`))}, nil
}

// A daemon with no RPCs is a skew the CLI names, with how to end it, whatever
// the kind of call: health too, which every daemon since answers.
func TestADaemonWithNoRPCsIsVersionSkew(t *testing.T) {
	t.Parallel()
	upload := func(c *Client) error {
		_, err := Call(context.Background(), c, api.ArtifactAddRoute, &api.Upload{Body: strings.NewReader(strings.Repeat("x", 2*transferChunk))},
			Query(url.Values{"title": {"t"}, "size": {"1"}}))
		return err
	}
	for _, tc := range []struct {
		name  string
		reads int64
		call  func(*Client) error
	}{
		{"a call", 0, func(c *Client) error {
			_, err := Call(context.Background(), c, echoRoute, &echo{Text: "hi"})
			return err
		}},
		{"an unversioned call", 0, func(c *Client) error { _, err := Call(context.Background(), c, helloRoute, nil); return err }},
		{"a stream", 0, func(c *Client) error { _, err := OpenStream(context.Background(), c, countRoute, nil); return err }},
		{"a download", 0, func(c *Client) error {
			_, err := Download(context.Background(), c, api.ArtifactGetRoute, Params("1"))
			return err
		}},
		{"an upload", 0, upload},
		{"an upload that has begun", transferChunk / 2, upload},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := &noRPCs{t: t, reads: tc.reads}
			c := NewClient("unused", "", WithVersion("new"))
			c.http.Transport = d
			err := tc.call(c)
			require.ErrorIs(t, err, ErrVersionSkew)
			assert.EqualError(t, err, "the slop-bot CLI and daemon are different versions: the daemon has no RPCs (it predates them), "+
				"and this CLI calls nothing else (daemon build old, CLI build new); "+RestartHint)
			assert.True(t, Refused(err), "a skew is a refusal, not worth a follow's retry")
			assert.Equal(t, 1, d.calls)
		})
	}
}

// Nothing the schema doesn't label is served, nor a method bound to messages
// that aren't its own: the daemon doesn't start.
func TestAMethodWithNoCallerCantBeServed(t *testing.T) {
	t.Parallel()
	s := NewServer(&ServerOptions{Logger: quiet})
	ok := func(*Request, *api.None) (*api.OK, error) { return &api.OK{OK: true}, nil }
	unlabelled := api.Route[api.None, api.OK]{
		RPC: rpc.Of[pb.UnlabelledRequest, pb.UnlabelledResponse](pbconnect.ControlTestServiceUnlabelledProcedure)}
	assert.PanicsWithValue(t, "control: slopbot.controltest.v1.ControlTestService.Unlabelled doesn't say who may call it: give it the caller option",
		func() { Handle(s, unlabelled, ok) })
	assert.Panics(t, func() { Handle(s, newRoute, ok) }, "a method the schema lacks")
	assert.Panics(t, func() { Handle(s, api.Route[api.None, api.OK]{}, ok) }, "no RPC at all")
	swapped := mineRoute
	swapped.RPC = rpc.Of[pb.TheirsRequest, pb.TheirsResponse](pbconnect.ControlTestServiceMineProcedure)
	assert.Panics(t, func() { Handle(s, swapped, ok) }, "another method's messages")
	assert.Panics(t, func() {
		Handle(s, newerEchoRoute, func(*Request, *newerEcho) (*echo, error) { return nil, nil })
	}, "a field the schema lacks")
	assert.Empty(t, s.Routes())
}

// A proxy, or a script, may speak Connect's JSON: it is held to the same
// rules, a field the daemon doesn't know among them.
func TestTheRPCsAnswerJSON(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
	h := func() http.Header { return http.Header{APIVersionHeader: {"2"}} }
	got := ts.post(t, echoRoute.RPC.Procedure(), h(), `{"text":"hi"}`)
	assert.Equal(t, http.StatusOK, got.status)
	assert.JSONEq(t, `{"text":"hi"}`, got.body)
	assert.NotEmpty(t, got.header.Get(RequestIDHeader))
	got = ts.post(t, echoRoute.RPC.Procedure(), h(), `{"text":"hi","extra":"x"}`)
	assert.Equal(t, http.StatusBadRequest, got.status)
	assert.Contains(t, got.body, "extra")
	assert.Equal(t, int32(1), ts.echoed.Load())
}

// A request that isn't its message is held to the policy and logged, as one
// that is: only who may call a method learns more than that they may not.
func TestAnUnreadableRequestIsRefusedAsAnyCall(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{"tok": ident.AgentPrincipal("a1", "7")})
	h := func(token string) http.Header {
		h := http.Header{APIVersionHeader: {"2"}, VersionHeader: {"v1"}}
		if token != "" {
			h.Set("Authorization", "Bearer "+token)
		}
		return h
	}
	got := ts.post(t, mineRoute.RPC.Procedure(), h("tok"), `{"not`)
	assert.Equal(t, http.StatusForbidden, got.status, got.body)

	got = ts.post(t, mineRoute.RPC.Procedure(), h(""), `{"not`)
	assert.Equal(t, http.StatusBadRequest, got.status, got.body)
	assert.Contains(t, got.body, `"details"`)
	assert.Contains(t, ts.logs.String(), "code=bad_request")
	assert.Contains(t, ts.logs.String(), "request_id="+got.header.Get(RequestIDHeader))
}

// A part a newer daemon added to a transfer is passed over, and the end
// still comes.
func TestAPartWithNoBytesIsSkipped(t *testing.T) {
	t.Parallel()
	parts := [][]byte{nil, []byte("ab"), nil, nil, []byte("c")}
	b, err := io.ReadAll(&chunks{next: func() ([]byte, error) {
		if len(parts) == 0 {
			return nil, io.EOF
		}
		p := parts[0]
		parts = parts[1:]
		return p, nil
	}})
	require.NoError(t, err)
	assert.Equal(t, "abc", string(b))
}

// A code from a newer daemon's registry keeps the meaning of the Connect
// code it came with.
func TestAnUnknownCodeTakesItsStatusFromTheConnectCode(t *testing.T) {
	t.Parallel()
	errs := NewErrors()
	for status, code := range connectCodes {
		if status == http.StatusRequestEntityTooLarge || status == http.StatusTooManyRequests || status == http.StatusGone {
			assert.Equal(t, http.StatusConflict, errs.status("newer", code), "a refusal, for one of several")
			continue
		}
		assert.Equal(t, status, errs.status("newer", code), "%v", code)
	}
	assert.Equal(t, connect.CodeUnknown, connectCode(&ErrorCode{Err: errors.New("x"), Status: http.StatusTeapot}))
	assert.Equal(t, connect.CodeUnimplemented, connectCode(NewErrors().For(ErrNoRoute)))
}

// A token the daemon can't look up is it failing, not a refusal, and a hook or a follow tells the two apart by it.
func TestATokenLookupFailureIsTheDaemonFailing(t *testing.T) {
	t.Parallel()
	ts := serve(t, failingResolver{errors.New("database is locked")})
	_, err := Call(context.Background(), ts.client("tok"), whoamiRoute, nil)
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusServiceUnavailable, apiErr.Status)
	assert.NotEmpty(t, apiErr.RequestID)
	assert.False(t, Refused(err))
	_, err = OpenStream(context.Background(), ts.client("tok"), countRoute, nil)
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusServiceUnavailable, apiErr.Status)
}

// An upload is what it is, once, and then its bytes: anything else is a bad
// request, and none of it is taken for a file.
func TestAnUploadOutOfOrderIsABadRequest(t *testing.T) {
	t.Parallel()
	sock := filepath.Join(shortDir(t), "run", "s.sock")
	l, err := Listen(sock, quiet)
	require.NoError(t, err)
	s := NewServer(&ServerOptions{Logger: quiet, Version: "v1"})
	Handle(s, api.ArtifactAddRoute, func(_ *Request, in *api.Upload) (*api.Artifact, error) {
		n, err := io.Copy(io.Discard, in.Body)
		return &api.Artifact{Size: n}, err
	})
	s.Start(l, tokens{"tok": ident.AgentPrincipal("a1", "7")})
	t.Cleanup(func() { _ = s.Stop(context.Background()) })

	start := &apipb.UploadArtifactRequest{Part: &apipb.UploadArtifactRequest_Start{Start: &apipb.UploadStart{Title: "t"}}}
	chunk := &apipb.UploadArtifactRequest{Part: &apipb.UploadArtifactRequest_Chunk{Chunk: []byte("ab")}}
	newer := &apipb.UploadArtifactRequest{Part: start.GetPart()}
	newer.ProtoReflect().SetUnknown(protowire.AppendVarint(protowire.AppendTag(nil, 99, protowire.VarintType), 1))
	for _, tc := range []struct {
		name  string
		parts []*apipb.UploadArtifactRequest
		want  error
	}{
		{"in order", []*apipb.UploadArtifactRequest{start, chunk, chunk}, nil},
		{"nothing", nil, ErrBadRequest},
		{"bytes first", []*apipb.UploadArtifactRequest{chunk, start}, ErrBadRequest},
		{"started twice", []*apipb.UploadArtifactRequest{start, chunk, start}, ErrBadRequest},
		{"a field the daemon doesn't know", []*apipb.UploadArtifactRequest{newer, chunk}, ErrBadRequest},
	} {
		c := NewClient(sock, "tok", WithVersion("v1"))
		call := c.rpc(api.ArtifactAddRoute.RPC, false)
		stream, err := call.client(0).CallClientStream(context.Background(), call.method.Spec(connect.StreamTypeClient))
		require.NoError(t, err)
		for _, p := range tc.parts {
			// The daemon may have refused it already: its answer says so.
			_ = stream.Send(p)
		}
		require.NoError(t, stream.CloseSend())
		err = stream.Receive(call.method.NewResponse())
		if tc.want == nil {
			assert.NoError(t, err, tc.name)
			continue
		}
		assert.ErrorIs(t, call.failure(err), tc.want, tc.name)
	}
}

// wholeBody answers nothing until it has read a request to its end.
type wholeBody struct{}

func (wholeBody) RoundTrip(r *http.Request) (*http.Response, error) {
	// As http.Transport does, it gives up on a call that is canceled.
	defer context.AfterFunc(r.Context(), func() { _ = r.Body.Close() })()
	defer func() { _ = r.Body.Close() }()
	if _, err := io.Copy(io.Discard, r.Body); err != nil {
		return nil, err
	}
	return nil, errors.New("the upload was taken for whole")
}

// A file that can't be read to its end fails its upload, which the daemon
// must not take for a whole one; a query an upload can't carry is refused.
func TestAnUploadThatCantBeSentWholeIsAnError(t *testing.T) {
	t.Parallel()
	c := NewClient("unused", "")
	c.http.Transport = wholeBody{}
	broken := io.MultiReader(strings.NewReader("half"), iotest.ErrReader(errors.New("disk I/O error")))
	_, err := Call(context.Background(), c, api.ArtifactAddRoute, &api.Upload{Body: broken}, Query(url.Values{"title": {"t"}}))
	assert.ErrorContains(t, err, "disk I/O error")

	for _, q := range []url.Values{{"title": {"a", "b"}}, {"size": {"big"}}, {"other": {"x"}}} {
		_, err := Call(context.Background(), c, api.ArtifactAddRoute, &api.Upload{Body: strings.NewReader("x")}, Query(q))
		assert.ErrorIs(t, err, ErrBadRequest, "%v", q)
	}
}

func TestEachChunkSendsOnlyWhatIsThereAndAllOfWhatWasPromised(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		body   string
		size   int64
		chunks int
		want   error
	}{
		{"nothing, as promised", "", 0, 0, nil},
		{"a body that fills whole chunks", strings.Repeat("x", 2*transferChunk), 2 * transferChunk, 2, nil},
		{"a body of unknown size", "abc", -1, 1, nil},
		{"more than promised", "abc", 0, 1, io.ErrUnexpectedEOF},
		{"less than promised", "abc", 4, 1, io.ErrUnexpectedEOF},
	} {
		var chunks int
		err := eachChunk(strings.NewReader(tc.body), tc.size, func(c []byte) error {
			assert.NotEmpty(t, c, tc.name)
			chunks++
			return nil
		})
		assert.ErrorIs(t, err, tc.want, tc.name)
		assert.Equal(t, tc.chunks, chunks, tc.name)
	}
}

// What a file failed with is told from the end of its bytes, which isn't a
// failure.
func TestAnUploadBodyNotesOnlyItsFailures(t *testing.T) {
	t.Parallel()
	failed := errors.New("disk I/O error")
	for _, tc := range []struct {
		name string
		from io.Reader
		want error
	}{
		{"its end", strings.NewReader(""), nil},
		{"a failure", iotest.ErrReader(failed), failed},
	} {
		b := &uploadBody{Reader: tc.from}
		_, _ = b.Read(make([]byte, 1))
		assert.Equal(t, tc.want, b.err, tc.name)
	}
}

// What an upload says about itself reaches the handler, and what it leaves
// out is not made up.
func TestAnUploadsRepoAndSizeAreTheHandlersOnlyWhenGiven(t *testing.T) {
	t.Parallel()
	sock := filepath.Join(shortDir(t), "run", "s.sock")
	l, err := Listen(sock, quiet)
	require.NoError(t, err)
	s := NewServer(&ServerOptions{Logger: quiet, Version: "v1"})
	queries := make(chan url.Values, 1)
	Handle(s, api.ArtifactAddRoute, func(r *Request, in *api.Upload) (*api.Artifact, error) {
		queries <- r.URL.Query()
		n, err := io.Copy(io.Discard, in.Body)
		return &api.Artifact{Size: n}, err
	})
	s.Start(l, tokens{"tok": ident.AgentPrincipal("a1", "7")})
	t.Cleanup(func() { _ = s.Stop(context.Background()) })
	c := NewClient(sock, "tok", WithVersion("v1"))
	for _, tc := range []struct {
		name string
		q    url.Values
	}{
		{"just a title", url.Values{"title": {"t"}}},
		{"a repo", url.Values{"title": {"t"}, "repo": {"r"}}},
		{"a size of nothing", url.Values{"title": {"t"}, "size": {"0"}}},
		{"both", url.Values{"title": {"t"}, "repo": {"r"}, "size": {"2"}}},
	} {
		_, err := Call(testwait.Context(t, "an upload"), c, api.ArtifactAddRoute, &api.Upload{Body: strings.NewReader("ab")}, Query(tc.q))
		require.NoError(t, err, tc.name)
		got, _ := testwait.Recv(t, "the upload's query", queries)
		assert.Equal(t, tc.q, got, tc.name)
	}
}

// A stream whose handler fails before it has begun is answered with that
// failure; one that finishes without a word is a stream that ended.
func TestAStreamsFirstAnswerIsItsHandlersFailureOrItsEnd(t *testing.T) {
	t.Parallel()
	sock := filepath.Join(shortDir(t), "run", "s.sock")
	l, err := Listen(sock, quiet)
	require.NoError(t, err)
	s := NewServer(&ServerOptions{Logger: quiet, Version: "v1", Errors: testErrors})
	HandleStream(s, countRoute, func(*Request, *api.None, *Stream[echo]) error { return nil })
	HandleStream(s, myCountRoute, func(*Request, *api.None, *Stream[echo]) error { return errLocked })
	s.Start(l, tokens{})
	t.Cleanup(func() { _ = s.Stop(context.Background()) })
	c := NewClient(sock, "", WithVersion("v1"), WithErrors(testErrors))

	ctx := testwait.Context(t, "the streams' first answers")
	empty, err := OpenStream(ctx, c, countRoute, nil)
	require.NoError(t, err)
	defer func() { _ = empty.Close() }()
	_, err = empty.Next()
	assert.ErrorIs(t, err, io.EOF)

	_, err = OpenStream(ctx, c, myCountRoute, nil)
	assert.ErrorIs(t, err, errLocked)
}
