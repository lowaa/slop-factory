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
		},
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
