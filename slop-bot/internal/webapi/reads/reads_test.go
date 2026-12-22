package reads

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestDisplay(t *testing.T) {
	t.Parallel()
	for _, s := range []string{
		"Authorization: Bearer example", "SLOP_BOT_AGENT_TOKEN=example",
		"https://user:pass@example.invalid", "export VENDOR_SECRET='a b'",
		"ghp_" + strings.Repeat("x", 20), strings.Repeat("z", 43),
		`{"api_key": "example"}`, "# Working under slop-bot\nprivate",
		"-----BEGIN PRIVATE KEY-----\nexample", "RUN_MODE=example",
	} {
		assert.Equal(t, hidden, display(s))
	}
	for _, url := range []string{"http://example.invalid", "javascript:alert(1)", "https://x:y@example.invalid"} {
		assert.Empty(t, reviewURL(url))
	}
	assert.NotContains(t, rpcError(errors.New("private")).Error(), "private")
	assert.Equal(t, connect.CodeCanceled, connect.CodeOf(rpcError(context.Canceled)))
}

// A failing check is in none of the page's lists, so its item carries what
// is wrong, redacted as the rest of the page is. Other items carry ids only.
func TestAttentionCarriesAFailingChecksText(t *testing.T) {
	t.Parallel()
	got := attention(&api.Attention{Count: 3, Items: []api.AttentionItem{
		{Kind: "doctor", Count: 1, Check: "harness codex, signed in", Text: "not signed in"},
		{Kind: "doctor", Count: 1, Check: "repos, app", Text: "/home/ada/src/app: no such file or directory"},
		{Kind: "message", Count: 1, Text: "private", Messages: []int64{4}},
	}})
	require.Len(t, got.Items, 3)
	assert.Equal(t, "harness codex, signed in", got.Items[0].Check)
	assert.Equal(t, "not signed in", got.Items[0].Text)
	assert.Equal(t, "repos, app", got.Items[1].Check)
	assert.Equal(t, hidden, got.Items[1].Text)
	assert.Empty(t, got.Items[2].Text)
}

func TestTranscriptProjection(t *testing.T) {
	t.Parallel()
	es := []transcript.Entry{{Kind: transcript.User, Text: "hello"}, {Kind: transcript.ToolCall, Text: "canary"},
		{Kind: transcript.ToolResult, Text: "ok\npassword=canary"}, {Kind: transcript.UsageKind, Usage: &transcript.Usage{Input: 100}},
		{Kind: transcript.Assistant, Text: strings.Repeat("hello ", 3000)}}
	out := entries(es, 0)
	assert.Empty(t, out[1].Text)
	assert.Equal(t, hidden, out[2].Text)
	assert.Equal(t, int64(100), out[3].InputTokens)
	assert.True(t, out[4].Truncated)
	assert.True(t, valid(cursor("a", nil), "a", nil))
	c := cursor("a", out[1])
	assert.False(t, valid(c, "b", es))
	assert.False(t, valid(c, "a", es[:1]))
	c.Position = -1
	assert.False(t, valid(c, "a", es))
}

func TestCapacityAndActivity(t *testing.T) {
	t.Parallel()
	now := time.Unix(120, 0)
	st := &api.Status{
		Settings: []api.Setting{{Key: config.KeyMaxLive, Value: "4", Source: "derived", Note: "canary"}, {Key: "workspace_dir", Value: "canary"}},
		Limits:   []api.HarnessLimit{{Harness: "scripted", UsedPercent: 95, Held: true, Weekly: true, BackgroundHeld: true}},
		Triggers: []api.TriggerProgress{{Repo: "demo", MergedPRs: 10, MergedPRThreshold: 12, Failed: true}},
	}
	svc := &Service{Current: func() *config.Config { return &config.Config{} }}
	out := &pb.GetDashboardResponse{}
	svc.capacity(out, st)
	require.Len(t, out.Concurrency, 1)
	assert.NotContains(t, out.String(), "canary")
	assert.True(t, out.Limits[0].Held)
	assert.True(t, out.Limits[0].BackgroundHeld)
	assert.Equal(t, int64(12), out.Audits[0].MergedPrThreshold)
	assert.True(t, out.Audits[0].Failed)
	a := agent(&api.AgentStatus{Since: now.Add(-time.Minute), ParkedAt: &now}, now)
	assert.Equal(t, int64(60), a.ElapsedSeconds)
	assert.Equal(t, stamp(now), a.ParkedAt)
	assert.Equal(t, "paused", agent(&api.AgentStatus{Drain: api.DrainPaused}, now).Drain)
	assert.Nil(t, host(nil))
	h := host(&api.Host{State: api.HostDraining, Since: now, Agents: 2, Left: []api.HostAgent{{Agent: "a", Ticket: "1", Doing: api.DoingTurn}}})
	assert.Equal(t, stamp(now), h.Since)
	assert.Empty(t, h.Deadline)
	assert.Equal(t, int64(2), h.Agents)
	require.Len(t, h.Left, 1)
	assert.Equal(t, "in_turn", h.Left[0].Doing)
	ev := activity(&state.Event{Type: "harness.tool_started", Payload: []byte(`{"tool":"exec","text":"canary"}`)})
	assert.Equal(t, "exec", ev.Tool)
	assert.NotContains(t, ev.String(), "canary")
}

func TestUIFixtures(t *testing.T) {
	t.Parallel()
	for name, msg := range map[string]proto.Message{
		"dashboard": &pb.GetDashboardResponse{}, "ticket": &pb.GetTicketResponse{}, "activity": &pb.FollowActivityResponse{},
		"tickets": &pb.ListTicketsResponse{}, "transcript": &pb.GetTranscriptResponse{}, "follow": &pb.FollowTranscriptResponse{},
	} {
		data, err := os.ReadFile("../../../webapi/fixtures/" + name + ".json")
		require.NoError(t, err)
		require.NoError(t, protojson.Unmarshal(data, msg), name)
	}
}

func TestPermissionPreview(t *testing.T) {
	t.Parallel()
	p := &state.Permission{Tool: "Bash", Cwd: "/home/example/repo", Input: []byte(`{"command":"echo example"}`)}
	trees := []state.Worktree{{Repo: "example", Path: p.Cwd, Branch: "review"}}
	assert.False(t, Permission(p, nil).CanAllow)
	call := Permission(p, trees)
	assert.True(t, call.CanAllow)
	assert.Contains(t, call.Call, "worktree example (review)")
	assert.NotContains(t, call.Call, p.Cwd)
	p.Reason = "fine\nDirectory · misleading"
	assert.False(t, Permission(p, trees).CanAllow)
	p.Reason = ""
	for _, raw := range []string{`{"id":1234567890123456789012345678901234567890123456789}`, `{"command":"echo \u202emasked"}`, `{"command":"echo","environ":{"A":"B"}}`, `{"command":"echo pa\u0073sword=abc"}`, strings.Repeat("x", 16385)} {
		p.Input = []byte(raw)
		assert.Empty(t, Permission(p, trees).Call)
	}
}

// awayTickets are tickets on a server that can't be reached.
type awayTickets struct{}

func (awayTickets) List(context.Context, *tickets.Query) (*tickets.TicketPage, error) {
	return nil, fmt.Errorf("%w: refused", tickets.ErrUnreachable)
}

func TestTheDashboardShowsItsAgentsWithoutTheTickets(t *testing.T) {
	t.Parallel()
	st, now := openState(t), time.Unix(200, 0)
	status := &api.Status{Agents: []api.AgentStatus{{ID: "a1"}}}
	s := &Service{
		Agents: st.Agents, Events: st.Events, Messages: st.Messages, Grants: st.MergeGrants, Tickets: awayTickets{},
		Status:  func(context.Context) (*api.Status, error) { return status, nil },
		Debt:    func(context.Context) ([]api.Debt, error) { return []api.Debt{{ID: 1, Repo: "demo"}}, nil },
		Current: func() *config.Config { return &config.Config{} }, Now: func() time.Time { return now },
	}
	get := func() *pb.GetDashboardResponse {
		t.Helper()
		out, err := s.GetDashboard(t.Context(), connect.NewRequest(&pb.GetDashboardRequest{}))
		require.NoError(t, err)
		return out.Msg
	}
	out := get()
	assert.Len(t, out.Agents, 1)
	assert.Len(t, out.Debt, 1)
	assert.Equal(t, stamp(now), out.TicketsAway.GetSince(), "the feed hasn't found out yet")
	assert.Contains(t, out.TicketsAway.GetError(), "refused")

	since := time.Unix(100, 0)
	status.TicketFeed = &api.FeedProblem{Error: "no route", Since: since}
	out = get()
	assert.Equal(t, stamp(since), out.TicketsAway.GetSince(), "since the feed first failed")
	assert.Equal(t, "no route", out.TicketsAway.GetError())
}
