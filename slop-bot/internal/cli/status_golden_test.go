package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

// The status text, from a fixed status: the golden (testdata/status.golden)
// is rewritten with `go test ./internal/cli -run StatusGolden -update`.
func TestStatusGolden(t *testing.T) {
	t.Parallel()
	// Local, as the plan times are: the text shows them in local time.
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.Local)
	at := func(d time.Duration) *time.Time { v := now.Add(-d); return &v }
	st := &api.Status{
		Autonomy: true, Budget: 50, Outstanding: 3,
		Pools: []api.PoolUsage{{Pool: "normal", Active: 1, Max: 4}, {Pool: "urgent", Active: 0, Max: 1}},
		Limits: []api.HarnessLimit{
			{Harness: "claude-code", Window: "five_hour", UsedPercent: 97, Threshold: 95, Held: true,
				ResetsAt: time.Date(2026, 11, 28, 14, 0, 0, 0, time.Local), ReportedAt: now.Add(-10 * time.Minute),
				LapsesAt: time.Date(2026, 11, 28, 14, 0, 0, 0, time.Local)},
			{Harness: "claude-code", Window: "seven_day", UsedPercent: 33, Threshold: 95,
				ResetsAt: time.Date(2026, 11, 20, 21, 0, 0, 0, time.Local), ReportedAt: now.Add(-9 * 24 * time.Hour),
				LapsesAt: time.Date(2026, 11, 20, 21, 0, 0, 0, time.Local)},
		},
		Agents: []api.AgentStatus{
			{ID: "t2-bbbbbb", Ticket: "2", Title: "Add the CSV export", TicketStatus: "in_progress", State: "working",
				Since: now.Add(-42 * time.Minute), Harness: "claude-code", Model: "opus", Effort: "high", Pool: "normal",
				Note: "writing the exporter", LastEventAt: at(40 * time.Minute), LastTool: "Bash",
				Reviews: []api.Review{{Repo: "app", URL: "https://forge.example/o/app/pull/34", Number: 34, State: "open"}}},
			{ID: "t1-aaaaaa", Ticket: "1", Title: "Fix login", TicketStatus: "preparing", State: "waiting_user",
				Since: now.Add(2 * -time.Hour), Harness: "codex", Pool: "normal", Blockers: []string{"3"},
				ParkedAt: at(time.Hour), Nudges: 1, LastEventAt: at(2 * time.Hour),
				Reviews: []api.Review{{Repo: "app", Number: 7, State: "merged"}, {Repo: "lib", Number: 12, State: "open"}}},
			{ID: "t4-dddddd", Ticket: "4", Title: "Fresh", TicketStatus: "open", State: "starting", Since: now,
				Harness: "pi", Pool: "urgent"},
			{ID: "t5-eeeeee", Ticket: "5", Title: "Render", TicketStatus: "in_progress", State: "working", Since: now,
				Harness: "pi", Pool: "normal", OutgrewHost: "needs gpu; this host provides host:den"},
			{ID: "t6-ffffff", Ticket: "6", Title: "Bake", TicketStatus: "in_progress", State: "working", Since: now,
				Harness: "pi", Pool: "normal", OutgrewHost: "needs gpu; this host provides host:den", LeavingHost: true},
		},
		Attention: &api.Attention{Count: 8, UnreadCount: 30, Items: []api.AttentionItem{
			{Kind: "question", Count: 1, Agent: "t1-aaaaaa", Ticket: "1", Ask: 5, Text: "Which login provider?\nGoogle or email."},
			{Kind: "permission", Count: 1, Agent: "t1-aaaaaa", Ticket: "1", Ask: 6, Text: "permission to run Bash"},
			{Kind: "discussion", Count: 1, Ticket: "3", Text: "Drop the legacy table"},
			{Kind: "merge", Count: 1, Agent: "t2-bbbbbb", Ticket: "2", Text: "Add the CSV export"},
			{Kind: "stalled", Count: 1, Agent: "t1-aaaaaa", Ticket: "1", Messages: []int64{40, 41},
				Text: "agent t1-aaaaaa (ticket 1) keeps stopping without saying why: it's stalled."},
			{Kind: "unassigned", Count: 1, Ticket: "9", Text: "Follow up the flaky test"},
			{Kind: "cancelled_blocker", Count: 1, Ticket: "12", Text: "Move the parser", Dependents: []string{"13", "14"}},
			{Kind: "doctor", Count: 1, Check: "harness codex, signed in", Text: "not signed in: Not logged in"},
		}, Unread: []api.AttentionItem{
			{Kind: "message", Count: 25, Agent: "t4-dddddd", Ticket: "4", Text: "agent t4-dddddd (ticket 4) keeps stopping without saying why: it's stalled."},
			{Kind: "message", Count: 1, Text: strings.Repeat("a very long notice ", 10)},
			{Kind: "message", Count: 1, Agent: "t2-bbbbbb", Ticket: "2", Text: "halfway"},
			{Kind: "message", Count: 1, Agent: "t2-bbbbbb", Ticket: "2", Text: "three quarters"},
			{Kind: "message", Count: 1, Agent: "t2-bbbbbb", Ticket: "2", Text: "nearly"},
			{Kind: "message", Count: 1, Agent: "t2-bbbbbb", Ticket: "2", Text: "done"},
		}, PutOff: []api.AttentionItem{
			{Kind: "put_off", Count: 1, Ticket: "10", Text: "Rename the flag", Reason: "after the release"},
			{Kind: "put_off", Count: 1, Ticket: "11", Text: "Split the module"},
		}},
		Unstartable: []api.UnstartableTicket{{ID: "9", Title: "Render the scan", Why: "needs gpu; this host provides host:den"}},
		Settings: []api.Setting{
			{Key: "concurrency.max_live", Value: "12", Source: "derived", Note: "3 × max_active"},
			{Key: "agents.stall_after", Value: "0s", Source: "file", Note: "stall detection off"},
			{Key: "user", Value: "", Source: "default", Note: "the OS user"},
		},
	}
	var b strings.Builder
	require.NoError(t, writeStatus(&b, st, now, true))
	golden(t, "status", b.String())
}

// With nothing waiting, the section is one line; an older daemon's status,
// or an agent's, has no section.
func TestStatusAttentionSection(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.Local)
	var b strings.Builder
	require.NoError(t, writeStatus(&b, &api.Status{Attention: &api.Attention{Items: []api.AttentionItem{}}}, now, false))
	require.True(t, strings.HasPrefix(b.String(), "Needs attention: nothing\n\npool n/a"), b.String())
	b.Reset()
	require.NoError(t, writeStatus(&b, &api.Status{Attention: &api.Attention{UnreadCount: 1, Unread: []api.AttentionItem{
		{Kind: "message", Count: 1, Agent: "a1", Text: "done"}}}}, now, false))
	require.True(t, strings.HasPrefix(b.String(), "Needs attention: nothing\nUnread messages: 1: `slop-bot inbox`\n  a1: done\n\npool n/a"), b.String())
	b.Reset()
	require.NoError(t, writeStatus(&b, &api.Status{}, now, false))
	require.NotContains(t, b.String(), "Needs attention")
}
