package cli

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

// A window's figure is its use now only until the window lapses: its
// reset, or (with no reset time) the end of the daemon's hold on it.
func TestDescribeLimitTellsALiveWindowFromALapsedOne(t *testing.T) {
	t.Parallel()
	reported := time.Date(2026, 12, 6, 18, 0, 0, 0, time.Local)
	resets := time.Date(2026, 12, 6, 21, 0, 0, 0, time.Local)
	week := api.HarnessLimit{Harness: "claude-code", Window: "seven_day", UsedPercent: 33, Threshold: 95,
		ResetsAt: resets, ReportedAt: reported, LapsesAt: resets}
	noReset := api.HarnessLimit{Harness: "codex", UsedPercent: 97, Threshold: 95, Held: true,
		ReportedAt: reported, LapsesAt: reported.Add(30 * time.Minute)}
	for name, tc := range map[string]struct {
		l    api.HarnessLimit
		now  time.Time
		want string
	}{
		"before its reset": {week, reported.Add(2 * time.Hour),
			"plan claude-code seven_day: 33% used (new agents wait at 95%), resets Dec 6 21:00, reported 2h0m ago\n"},
		"at its reset": {week, resets,
			"plan claude-code seven_day: reset Dec 6 21:00; no report since (last 33%)\n"},
		"days after its reset": {week, resets.Add(8 * 24 * time.Hour),
			"plan claude-code seven_day: reset Dec 6 21:00; no report since (last 33%)\n"},
		"no reset time, within the hold": {noReset, reported.Add(5 * time.Minute),
			"plan codex: 97% used (new agents wait at 95%), reported 5m ago: holding new agents\n"},
		"no reset time, past the hold": {noReset, reported.Add(2 * time.Hour),
			"plan codex: no report since Dec 6 18:00 (last 97%)\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, describeLimit(&tc.l, tc.now))
		})
	}
}
