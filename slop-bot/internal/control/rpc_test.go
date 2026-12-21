package control

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/iotest"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/controltest/v1"
	pbconnect "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/controltest/v1/controltestv1connect"
	"github.com/lowaa/slop-factory/slop-bot/internal/api/rpc"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// wireTap counts the calls a client makes on each wire.
type wireTap struct {
	to       http.RoundTripper
	rpcs, v1 int
}

func (w *wireTap) RoundTrip(r *http.Request) (*http.Response, error) {
	if isRPC(r) {
		w.rpcs++
	} else {
		w.v1++
	}
	return w.to.RoundTrip(r)
}

// A call goes on its old route only when the daemon has no RPCs, and then
// it runs once: the daemon that answers a call is never asked again.
func TestAnOldRouteIsCalledOnlyWhenTheDaemonHasNoRPCs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		wire     wireName
		rpcs, v1 int
	}{{"rpc", 1, 0}, {"v1", 1, 1}} {
		t.Run(string(tc.wire), func(t *testing.T) {
			t.Parallel()
			ts := serve(t, tc.wire, tokens{})
			c := ts.client("")
			tap := &wireTap{to: c.http.Transport}
			c.http.Transport = tap
			_, err := Call(context.Background(), c, echoRoute, &echo{Text: "hi"})
			require.NoError(t, err)
			assert.Equal(t, []int{tc.rpcs, tc.v1}, []int{tap.rpcs, tap.v1})
			assert.Equal(t, int32(1), ts.echoed.Load())

			s, err := OpenStream(context.Background(), c, countRoute, nil)
			require.NoError(t, err)
			require.NoError(t, s.Close())
			assert.Equal(t, []int{2 * tc.rpcs, 2 * tc.v1}, []int{tap.rpcs, tap.v1})
		})
	}
}

// A refusal, or a failure, from a daemon with the RPCs is its answer: on the
// old route the call would run again.
func TestARefusedRPCIsntRepeatedOnTheOldRoute(t *testing.T) {
	t.Parallel()
	ts := serve(t, "rpc", tokens{})
	for _, token := range []string{"", "made-up"} {
		c := ts.client(token)
		tap := &wireTap{to: c.http.Transport}
		c.http.Transport = tap
		_, err := Call(context.Background(), c, failRoute, nil, Params("other"))
		require.Error(t, err)
		_, err = Call(context.Background(), c, newRoute, nil)
		require.Error(t, err)
		assert.Equal(t, 2, tap.rpcs)
		assert.Zero(t, tap.v1)
	}
}

// Nothing the schema doesn't label is served, nor a method bound to messages
// that aren't its own: the daemon doesn't start.
func TestAMethodWithNoCallerCantBeServed(t *testing.T) {
	t.Parallel()
	s := NewServer(&ServerOptions{Logger: quiet})
	ok := func(*Request, *api.None) (*api.OK, error) { return &api.OK{OK: true}, nil }
	unlabelled := api.Route[api.None, api.OK]{Method: http.MethodGet, Pattern: "/v1/unlabelled",
		RPC: rpc.Of[pb.UnlabelledRequest, pb.UnlabelledResponse](pbconnect.ControlTestServiceUnlabelledProcedure)}
	assert.PanicsWithValue(t, "control: slopbot.controltest.v1.ControlTestService.Unlabelled doesn't say who may call it: give it the caller option",
		func() { Handle(s, unlabelled, ok) })
	assert.Panics(t, func() { Handle(s, newRoute, ok) }, "a method the schema lacks")
	assert.Panics(t, func() { Handle(s, api.Route[api.None, api.OK]{Pattern: "/v1/x"}, ok) }, "no RPC at all")
	swapped := mineRoute
	swapped.RPC = rpc.Of[pb.TheirsRequest, pb.TheirsResponse](pbconnect.ControlTestServiceMineProcedure)
	assert.Panics(t, func() { Handle(s, swapped, ok) }, "another method's messages")
	assert.Panics(t, func() {
		Handle(s, newerEchoRoute, func(*Request, *newerEcho) (*echo, error) { return nil, nil })
	}, "a field the schema lacks")
	assert.Empty(t, s.Routes())
}

// The interceptor goes by the schema it is given at each call, so a method
// that reached it unlabelled is refused, not open.
func TestTheInterceptorRefusesAnUnlabelledMethod(t *testing.T) {
	t.Parallel()
	ts := serve(t, "rpc", tokens{})
	m := rpc.Of[pb.UnlabelledRequest, pb.UnlabelledResponse](pbconnect.ControlTestServiceUnlabelledProcedure)
	md, err := rpc.Describe(m)
	require.NoError(t, err)
	p := &policy{ts.s}
	ctx := context.WithValue(context.Background(), rpcCallKey{}, &servedCall{info: &RouteInfo{}})
	assert.ErrorContains(t, p.admit(ctx, connect.Spec{Schema: md}, http.Header{}), "doesn't say who may call it")
	assert.ErrorContains(t, p.admit(ctx, connect.Spec{}, http.Header{}), "without its schema")
}

// A proxy, or a script, may speak Connect's JSON: it is held to the same
// rules, a field the daemon doesn't know among them.
func TestTheRPCsAnswerJSON(t *testing.T) {
	t.Parallel()
	ts := serve(t, "rpc", tokens{})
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
	ts := serve(t, "rpc", tokens{"tok": ident.AgentPrincipal("a1", "7")})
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

// A token the daemon can't look up is it failing, on the RPCs as on the old
// routes, and a hook or a follow tells the two apart by it.
func TestATokenLookupFailureCrossesEachWire(t *testing.T) {
	t.Parallel()
	onEachWire(t, func(t *testing.T, w wireName) {
		ts := serve(t, w, failingResolver{errors.New("database is locked")})
		_, err := Call(context.Background(), ts.client("tok"), whoamiRoute, nil)
		var apiErr *APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusServiceUnavailable, apiErr.Status)
		assert.NotEmpty(t, apiErr.RequestID)
		assert.False(t, Refused(err))
		_, err = OpenStream(context.Background(), ts.client("tok"), countRoute, nil)
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusServiceUnavailable, apiErr.Status)
	})
}

// slowOldDaemon is one from before the RPCs that answers an upload only once
// some of its body has come.
type slowOldDaemon struct {
	t     *testing.T
	after int64
	v1    int
}

func (d *slowOldDaemon) RoundTrip(r *http.Request) (*http.Response, error) {
	if !isRPC(r) {
		d.v1++
	}
	_, err := io.CopyN(io.Discard, r.Body, d.after)
	require.NoError(d.t, err)
	_ = r.Body.Close()
	return &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{}, Request: r, Body: http.NoBody}, nil
}

// An upload whose body an old daemon had begun to take isn't repeated on the
// old route: what is left of it isn't the file.
func TestAnUploadThatHasBegunIsntRepeated(t *testing.T) {
	t.Parallel()
	d := &slowOldDaemon{t: t, after: transferChunk / 2}
	c := NewClient("unused", "")
	c.http.Transport = d
	_, err := Call(context.Background(), c, api.ArtifactAddRoute, &api.Upload{Body: strings.NewReader(strings.Repeat("x", 2*transferChunk))},
		Query(url.Values{"title": {"t"}, "size": {"1"}}))
	assert.ErrorContains(t, err, "after the upload began: try again")
	assert.Zero(t, d.v1)
}

// wholeBody answers nothing until it has read a request to its end.
type wholeBody struct{}

func (wholeBody) RoundTrip(r *http.Request) (*http.Response, error) {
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
