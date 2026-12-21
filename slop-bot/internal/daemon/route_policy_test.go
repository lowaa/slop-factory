package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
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
	"GET /v1/activity":                           api.UserOnly,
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
	}
	for key := range routePolicy {
		assert.True(t, registered[key], "%s is in routePolicy but not served", key)
	}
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
