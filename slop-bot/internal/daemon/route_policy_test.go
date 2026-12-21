package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/api/rpc"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// rawReq is a request made by hand, as no client of this build would.
type rawReq struct {
	// token is the caller's: "" for the user.
	token, method, path, body string
	// api is the API version it speaks: 0 for none, as a CLI from before
	// them.
	api int
}

// rawRequest sends r to the daemon at socket; the caller closes the answer.
func rawRequest(t *testing.T, socket string, r *rawReq) *http.Response {
	t.Helper()
	c := &http.Client{Transport: &http.Transport{DialContext: control.Dialer(socket)}}
	req, err := http.NewRequestWithContext(context.Background(), r.method, "http://slop-bot"+r.path, strings.NewReader(r.body))
	require.NoError(t, err)
	if r.token != "" {
		req.Header.Set("Authorization", "Bearer "+r.token)
	}
	if r.api != 0 {
		req.Header.Set(control.APIVersionHeader, strconv.Itoa(r.api))
	}
	resp, err := c.Do(req)
	require.NoError(t, err)
	return resp
}

// rawCallCode sends an empty body to method path as token ("" for the
// user), speaking apiVersion, and returns the status and error code: a
// refusal by version or policy comes before the body is read.
func rawCallCode(t *testing.T, socket, token, method, path string, apiVersion int) (int, string) {
	t.Helper()
	resp := rawRequest(t, socket, &rawReq{token: token, method: method, path: path, api: apiVersion})
	defer func() { _ = resp.Body.Close() }()
	var eb control.ErrorBody
	_ = json.NewDecoder(resp.Body).Decode(&eb)
	return resp.StatusCode, eb.Code
}

// rawCall sends body to method path as token ("" for the user), and returns
// the status.
func rawCall(t *testing.T, socket, token, method, path, body string) int {
	t.Helper()
	resp := rawRequest(t, socket, &rawReq{token: token, method: method, path: path, body: body, api: api.Version})
	_ = resp.Body.Close()
	return resp.StatusCode
}

// routePolicy is every route's policy, written out: a route registered
// without a line here, or with another policy, fails the test, so a
// route's policy changes only on purpose.
var routePolicy = map[string]api.Who{
	"POST /v1/artifacts":                         api.AgentOnly,
	"GET /v1/artifacts":                          api.Any,
	"GET /v1/artifacts/{id}":                     api.Any,
	"GET /v1/artifacts/{id}/content":             api.UserOnly,
	"GET /v1/health":                             api.Any,
	"POST /v1/tell":                              api.Any,
	"GET /v1/inbox":                              api.Any,
	"POST /v1/inbox/ack":                         api.Any,
	"GET /v1/inbox/log":                          api.UserOnly,
	"POST /v1/ask":                               api.AgentOnly,
	"GET /v1/asks":                               api.UserOnly,
	"POST /v1/asks/{ask}/permit":                 api.UserOnly,
	"POST /v1/discuss":                           api.AgentOnly,
	"GET /v1/discussions":                        api.UserOnly,
	"POST /v1/discussions/{ticket}/resolve":      api.UserOnly,
	"POST /v1/ready-to-merge":                    api.AgentOnly,
	"POST /v1/done":                              api.AgentOnly,
	"POST /v1/review":                            api.AgentOnly,
	"POST /v1/attachments":                       api.Any,
	"POST /v1/wait":                              api.AgentOnly,
	"POST /v1/status/note":                       api.AgentOnly,
	"GET /v1/status":                             api.Any,
	"GET /v1/events":                             api.Any,
	"GET /v1/autonomy":                           api.Any,
	"POST /v1/autonomy":                          api.UserOnly,
	"GET /v1/concurrency":                        api.Any,
	"POST /v1/concurrency":                       api.UserOnly,
	"POST /v1/concurrency/reset":                 api.UserOnly,
	"GET /v1/harnesses":                          api.Any,
	"GET /v1/harnesses/default":                  api.UserOnly,
	"POST /v1/harnesses/default":                 api.UserOnly,
	"POST /v1/harnesses/default/reset":           api.UserOnly,
	"POST /v1/config/reload":                     api.UserOnly,
	"GET /v1/transcript/{target}":                api.UserOnly,
	"GET /v1/watch/{target}":                     api.UserOnly,
	"POST /v1/guard/pre-tool":                    api.Any,
	"POST /v1/hooks/tui":                         api.AgentOnly,
	"POST /v1/agents/{agent}/attach":             api.UserOnly,
	"POST /v1/agents/{agent}/attach/launched":    api.UserOnly,
	"POST /v1/agents/{agent}/handback":           api.UserOnly,
	"POST /v1/agents/{agent}/detach":             api.UserOnly,
	"GET /v1/worktrees":                          api.UserOnly,
	"POST /v1/worktrees/{ticket}/clean":          api.UserOnly,
	"POST /v1/tickets":                           api.Any,
	"GET /v1/tickets":                            api.Any,
	"GET /v1/tickets/{id}":                       api.Any,
	"PATCH /v1/tickets/{id}":                     api.Any,
	"DELETE /v1/tickets/{id}":                    api.UserOnly,
	"POST /v1/tickets/{id}/assign":               api.Any,
	"POST /v1/tickets/{id}/comments":             api.Any,
	"POST /v1/tickets/{id}/decision":             api.UserOnly,
	"POST /v1/tickets/{id}/blockers":             api.Any,
	"DELETE /v1/tickets/{id}/blockers/{blocker}": api.Any,
	"POST /v1/tickets/{id}/reviews/refresh":      api.UserOnly,
	"POST /v1/tickets/{id}/move":                 api.UserOnly,
	"POST /v1/debt":                              api.Any,
	"GET /v1/debt":                               api.Any,
	"GET /v1/debt/{id}":                          api.Any,
	"POST /v1/debt/{id}/close":                   api.Any,
}

// concrete fills a pattern's wildcards with values that name the test's
// agent and ticket.
func concrete(pattern string) string {
	return strings.NewReplacer("{agent}", "t1-aaaaaa", "{target}", "t1-aaaaaa", "{ticket}", "1", "{id}", "1", "{blocker}", "2").Replace(pattern)
}

// Every route the daemon serves refuses whom its policy says, over the
// socket, before its handler can run: an agent's token on a user-only
// route, and the user on an agent-only one.
func TestEveryRouteHoldsItsPolicy(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	token, err := control.NewToken()
	require.NoError(t, err)
	_, err = d.state.Agents.Create(context.Background(), &state.NewAgent{
		ID: "t1-aaaaaa", Ticket: "1", Harness: "claude-code", Driver: "stream-json",
		Pool: state.PoolNormal, State: state.StateStarting, TokenHash: control.HashToken(token),
	})
	require.NoError(t, err)

	routes := d.server.Routes()
	registered := map[string]bool{}
	for _, r := range routes {
		key := r.Method + " " + r.Pattern
		registered[key] = true
		want, listed := routePolicy[key]
		if !assert.True(t, listed, "%s has no policy in routePolicy", key) {
			continue
		}
		assert.Equal(t, want, r.Who, key)
		assert.Equal(t, key == "GET /v1/health", r.Unversioned, "%s: only health answers every API version", key)
		if !r.Unversioned {
			status, gotCode := rawCallCode(t, p.Socket(), "", r.Method, concrete(r.Pattern), 0)
			assert.Equal(t, http.StatusBadRequest, status, key)
			assert.Equal(t, "version_skew", gotCode, "%s answers a CLI from before API versions", key)
			assert.Equal(t, "version_skew", rpcRefusal(t, p.Socket(), "", r.Procedure, 0), r.Procedure)
		}
		var refused, code string
		switch r.Who {
		case api.UserOnly:
			refused, code = token, "user_only_route"
		case api.AgentOnly:
			refused, code = "", "agent_only_route"
		default:
			continue
		}
		status, gotCode := rawCallCode(t, p.Socket(), refused, r.Method, concrete(r.Pattern), api.Version)
		assert.Equal(t, http.StatusForbidden, status, key)
		assert.Equal(t, code, gotCode, key)
		assert.Equal(t, code, rpcRefusal(t, p.Socket(), refused, r.Procedure, api.Version), r.Procedure)
	}
	for key := range routePolicy {
		assert.True(t, registered[key], "%s is in routePolicy but not served", key)
	}
}

// rpcRefusal calls procedure as token ("" for the user), speaking
// apiVersion, with an empty request, and returns the error code it is
// refused with. It knows the method from the schema alone, as a proxy
// would.
func rpcRefusal(t *testing.T, socket, token, procedure string, apiVersion int) string {
	t.Helper()
	d, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(strings.ReplaceAll(procedure[1:], "/", ".")))
	require.NoError(t, err)
	md := d.(protoreflect.MethodDescriptor)
	hc := &http.Client{Transport: &http.Transport{DialContext: control.Dialer(socket), DisableKeepAlives: true}}
	c := connect.NewClient[emptypb.Empty, emptypb.Empty](hc, "http://slop-bot"+procedure)
	set := func(h http.Header) {
		if token != "" {
			h.Set("Authorization", "Bearer "+token)
		}
		if apiVersion != 0 {
			h.Set(control.APIVersionHeader, strconv.Itoa(apiVersion))
		}
	}
	ctx := context.Background()
	switch {
	case md.IsStreamingClient():
		s := c.CallClientStream(ctx)
		set(s.RequestHeader())
		_, err = s.CloseAndReceive()
	case md.IsStreamingServer():
		req := connect.NewRequest(&emptypb.Empty{})
		set(req.Header())
		var s *connect.ServerStreamForClient[emptypb.Empty]
		if s, err = c.CallServerStream(ctx, req); err == nil {
			assert.False(t, s.Receive(), "%s sent something", procedure)
			err = s.Err()
			_ = s.Close()
		}
	default:
		req := connect.NewRequest(&emptypb.Empty{})
		set(req.Header())
		_, err = c.CallUnary(ctx, req)
	}
	var ce *connect.Error
	if !assert.ErrorAs(t, err, &ce, procedure) || !assert.Len(t, ce.Details(), 1, "%s: %v", procedure, err) {
		return ""
	}
	v, err := ce.Details()[0].Value()
	require.NoError(t, err)
	return v.(*pb.ErrorDetail).GetCode()
}

// A CLI from before the RPCs may send a query this build's refuses before
// sending, or can't express: the old routes still say it is a bad one.
func TestTheOldRoutesRefuseAQueryTheyCantRead(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	token, err := control.NewToken()
	require.NoError(t, err)
	_, err = d.state.Agents.Create(context.Background(), &state.NewAgent{
		ID: "t1-aaaaaa", Ticket: "1", Harness: "claude-code", Driver: "stream-json",
		Pool: state.PoolNormal, State: state.StateStarting, TokenHash: control.HashToken(token),
	})
	require.NoError(t, err)
	for _, tc := range []rawReq{
		{method: http.MethodGet, path: "/v1/transcript/t1-aaaaaa?tail=many"},
		{method: http.MethodGet, path: "/v1/transcript/t1-aaaaaa?since=yesterday"},
		{method: http.MethodGet, path: "/v1/transcript/t1-aaaaaa?after=x"},
		{method: http.MethodGet, path: "/v1/events?after=x"},
		{method: http.MethodGet, path: "/v1/watch/t1-aaaaaa?after=x"},
		{method: http.MethodGet, path: "/v1/artifacts"},
		{method: http.MethodPost, path: "/v1/artifacts?title=t&size=1", token: token},
	} {
		tc.api = api.Version
		resp := rawRequest(t, p.Socket(), &tc)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode, tc.path)
	}
	for _, q := range []string{"title=t&size=big", "title=t&title=u&size=1", "title=t&size=1&other=x"} {
		assert.Equal(t, http.StatusBadRequest, uploadStatus(t, p.Socket(), token, q), q)
	}
}

// uploadStatus is the old upload route's answer to a byte sent with query q.
func uploadStatus(t *testing.T, socket, token, q string) int {
	t.Helper()
	hc := &http.Client{Transport: &http.Transport{DialContext: control.Dialer(socket), DisableKeepAlives: true}}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "http://slop-bot/v1/artifacts?"+q, strings.NewReader("x"))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set(control.APIVersionHeader, strconv.Itoa(api.Version))
	resp, err := hc.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	return resp.StatusCode
}

// Every method of the schema says who may call it, and the daemon serves
// every one: a method is in slopbot.v1 because a route is it.
func TestEveryMethodOfTheSchemaHasACallerAndIsServed(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	served := map[string]bool{}
	for _, r := range d.server.Routes() {
		assert.False(t, served[r.Procedure], "%s is two routes'", r.Procedure)
		served[r.Procedure] = true
	}
	protoregistry.GlobalFiles.RangeFilesByPackage("slopbot.v1", func(f protoreflect.FileDescriptor) bool {
		for i := range f.Services().Len() {
			for j := range f.Services().Get(i).Methods().Len() {
				md := f.Services().Get(i).Methods().Get(j)
				procedure := "/" + string(md.Parent().FullName()) + "/" + string(md.Name())
				assert.NotEqual(t, pb.Caller_CALLER_UNSPECIFIED, rpc.CallerOf(md), "%s doesn't say who may call it", procedure)
				assert.True(t, served[procedure], "%s isn't served", procedure)
				delete(served, procedure)
			}
		}
		return true
	})
	assert.Empty(t, served, "served, and not in the schema")
}

func TestTheHookRelayRefusesTheUserAndAnotherAgentsSession(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	token, err := control.NewToken()
	require.NoError(t, err)
	_, err = d.state.Agents.Create(context.Background(), &state.NewAgent{
		ID: ident.AgentID("t1-aaaaaa"), Ticket: "1", Harness: "agy", Driver: "tui",
		Pool: state.PoolNormal, State: state.StateStarting, TokenHash: control.HashToken(token),
	})
	require.NoError(t, err)
	assert.Equal(t, http.StatusForbidden, rawCall(t, p.Socket(), "", http.MethodPost, "/v1/hooks/tui", `{"session":"agy-t1-aaaaaa","event":"Stop"}`))
	assert.Equal(t, http.StatusForbidden, rawCall(t, p.Socket(), token, http.MethodPost, "/v1/hooks/tui", `{"session":"agy-t2-bbbbbb","event":"Stop"}`))
	assert.NotEqual(t, http.StatusForbidden, rawCall(t, p.Socket(), token, http.MethodPost, "/v1/hooks/tui", `{"session":"agy-t1-aaaaaa","event":"Stop"}`),
		"its own session gets past the ownership check")
}

// readEvents reads the whole event log as token sees it.
func readEvents(t *testing.T, socket, token string) []map[string]any {
	t.Helper()
	resp := rawRequest(t, socket, &rawReq{token: token, method: http.MethodGet, path: "/v1/events", api: api.Version})
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var out []map[string]any
	dec := json.NewDecoder(resp.Body)
	for dec.More() {
		var e map[string]any
		require.NoError(t, dec.Decode(&e))
		out = append(out, e)
	}
	return out
}

// An agent following the log sees that things happened to other agents,
// never what they said: their questions, the user's messages to them, or
// their conversation; and event types not known to be safe not at all.
func TestAnAgentSeesOtherAgentsEventsRedacted(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	ctx := context.Background()
	token, err := control.NewToken()
	require.NoError(t, err)
	_, err = d.state.Agents.Create(ctx, &state.NewAgent{
		ID: "t1-aaaaaa", Ticket: "1", Harness: "claude-code", Driver: "stream-json",
		Pool: state.PoolNormal, State: state.StateStarting, TokenHash: control.HashToken(token),
	})
	require.NoError(t, err)
	for _, e := range []*state.NewEvent{
		{Type: "agent.asked", Agent: "t2-bbbbbb", Ticket: "2", Payload: []byte(`{"question":"the secret plan?"}`)},
		{Type: "user.told", Agent: "t2-bbbbbb", Payload: []byte(`{"body":"psst"}`)},
		{Type: "harness.text", Agent: "t2-bbbbbb", Payload: []byte(`{"text":"thinking"}`)},
		{Type: "merge.refused", Agent: "t2-bbbbbb", Payload: []byte(`{"kind":"push","detail":"git push origin main"}`)},
		{Type: "some.future_event", Agent: "t2-bbbbbb", Payload: []byte(`{"detail":"x"}`)},
		{Type: "message.queued", Agent: "t1-aaaaaa", Payload: []byte(`{"to":"t1-aaaaaa","from":"user"}`)},
	} {
		_, err := d.state.Events.Append(ctx, e)
		require.NoError(t, err)
	}

	got := readEvents(t, p.Socket(), token)
	types := []string{}
	for _, e := range got {
		types = append(types, e["type"].(string))
		if e["agent"] != "t1-aaaaaa" {
			assert.Nil(t, e["payload"], "%s's payload is another agent's", e["type"])
		}
	}
	assert.Equal(t, []string{"agent.asked", "user.told", "message.queued"}, types)
	mine := got[len(got)-1]
	assert.NotNil(t, mine["payload"], "its own events are whole")

	assert.Len(t, readEvents(t, p.Socket(), ""), 6, "the user sees everything")
}
