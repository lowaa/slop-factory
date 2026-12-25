package planlimits_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/planlimits"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// settings returns what a test gives it and records what it is given.
type settings struct {
	saved   []state.HarnessLimit
	loadErr error
	setErr  error
	set     []state.HarnessLimit
}

func (s *settings) HarnessLimits(context.Context) ([]state.HarnessLimit, error) {
	return s.saved, s.loadErr
}

func (s *settings) SetHarnessLimit(_ context.Context, l *state.HarnessLimit) error {
	s.set = append(s.set, *l)
	return s.setErr
}

// policy is a configuration a test may change between calls, as a reload
// would.
type policy struct {
	threshold map[string]float64
	weekly    float64
}

func (p *policy) Threshold(name string) float64 {
	if v, ok := p.threshold[name]; ok {
		return v
	}
	return 100
}

func (p *policy) MaxWeeklyUsage() float64 { return p.weekly }

type book struct {
	*planlimits.Book
	clk      *clock.Fake
	settings *settings
	policy   *policy
	log      *bytes.Buffer
}

func newBook(t *testing.T) *book {
	t.Helper()
	b := &book{clk: clock.NewFake(t0), settings: &settings{}, policy: &policy{threshold: map[string]float64{}, weekly: 100}, log: &bytes.Buffer{}}
	b.Book = planlimits.New(b.clk, b.settings, b.policy, slog.New(slog.NewTextHandler(b.log, nil)))
	return b
}

func (b *book) report(name string, l harness.Limit) { b.Report(context.Background(), name, &l) }

func (b *book) at(d time.Duration) time.Time { return t0.Add(d) }

func TestAWindowAtItsThresholdHoldsUntilItResets(t *testing.T) {
	t.Parallel()
	b := newBook(t)
	b.policy.threshold["pi"] = 80
	b.report("pi", harness.Limit{Window: "at", UsedPercent: 80, ResetsAt: b.at(time.Hour)})
	b.report("pi", harness.Limit{Window: "below", UsedPercent: 79.9, ResetsAt: b.at(2 * time.Hour)})

	until, held := b.HeldUntil("pi")
	assert.True(t, held, "the threshold is the first held percentage, not the last free one")
	assert.Equal(t, b.at(time.Hour), until)
	_, held = b.HeldUntil("codex")
	assert.False(t, held, "a hold is its harness's alone")

	b.clk.Advance(time.Hour)
	_, held = b.HeldUntil("pi")
	assert.False(t, held)
}

func TestAHoldLastsUntilItsLastFullWindowResets(t *testing.T) {
	t.Parallel()
	b := newBook(t)
	b.policy.threshold["pi"] = 95
	b.report("pi", harness.Limit{Window: "five_hour", UsedPercent: 99, ResetsAt: b.at(time.Hour)})
	b.report("pi", harness.Limit{Window: "seven_day", UsedPercent: 96, ResetsAt: b.at(72 * time.Hour)})
	b.report("pi", harness.Limit{Window: "five_hour", UsedPercent: 98, ResetsAt: b.at(time.Hour)})

	until, held := b.HeldUntil("pi")
	assert.True(t, held)
	assert.Equal(t, b.at(72*time.Hour), until, "the 5-hour window resetting doesn't free a full week")
	var windows []string
	for _, l := range b.Snapshot() {
		windows = append(windows, l.Window)
		assert.True(t, l.Held, l.Window)
	}
	assert.Equal(t, []string{"five_hour", "seven_day"}, windows, "a report of one window doesn't replace another's")
}

func TestAHoldWithNoResetTimeLapses(t *testing.T) {
	t.Parallel()
	b := newBook(t)
	b.report("pi", harness.Limit{UsedPercent: 100})
	assert.Equal(t, t0.Add(planlimits.NoResetHold), b.Snapshot()[0].LapsesAt)
	until, held := b.HeldUntil("pi")
	assert.True(t, held)
	assert.Equal(t, t0.Add(planlimits.NoResetHold), until)

	b.clk.Advance(planlimits.NoResetHold - time.Nanosecond)
	_, held = b.HeldUntil("pi")
	assert.True(t, held)
	b.clk.Advance(time.Nanosecond)
	_, held = b.HeldUntil("pi")
	assert.False(t, held, "no agent is left on the harness to report it lower")
}

func TestALowerReportReleasesTheHold(t *testing.T) {
	t.Parallel()
	b := newBook(t)
	b.policy.threshold["pi"] = 80
	b.report("pi", harness.Limit{UsedPercent: 85})
	_, held := b.HeldUntil("pi")
	require.True(t, held)
	b.report("pi", harness.Limit{UsedPercent: 20})
	_, held = b.HeldUntil("pi")
	assert.False(t, held)
}

// Several turns can fail together: a less specific rejection keeps a reset
// learned from another, and a turn's rejection keeps the later of the two.
func TestARejectionKeepsAnActiveResetItKnowsLess(t *testing.T) {
	t.Parallel()
	const soon, late = time.Hour, 5 * time.Hour
	for name, tc := range map[string]struct {
		window string
		used   float64
		resets time.Duration
		want   time.Duration
	}{
		"at the limit, no reset given":       {window: "week", used: 100, want: late},
		"under the limit, no reset given":    {window: "week", used: 50},
		"a turn's rejection, sooner":         {window: "turn", used: 100, resets: soon, want: late},
		"a plan window's own, sooner":        {window: "week", used: 100, resets: soon, want: soon},
		"a turn's rejection, later":          {window: "turn", used: 100, resets: 2 * late, want: 2 * late},
		"under the limit, a sooner turn one": {window: "turn", used: 50, resets: soon, want: soon},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newBook(t)
			at := func(d time.Duration) time.Time {
				if d == 0 {
					return time.Time{}
				}
				return b.at(d)
			}
			b.report("pi", harness.Limit{Window: tc.window, UsedPercent: 100, ResetsAt: at(late)})
			b.report("pi", harness.Limit{Window: tc.window, UsedPercent: tc.used, ResetsAt: at(tc.resets)})
			got := b.Snapshot()
			require.Len(t, got, 1)
			assert.Equal(t, at(tc.want), got[0].ResetsAt)
			require.Len(t, b.settings.set, 2)
			assert.Equal(t, at(tc.want), b.settings.set[1].ResetsAt, "what is kept is what is recorded")
		})
	}
}

func TestAnExpiredResetIsNotKept(t *testing.T) {
	t.Parallel()
	b := newBook(t)
	b.report("pi", harness.Limit{Window: "week", UsedPercent: 100, ResetsAt: b.at(time.Hour)})
	b.clk.Advance(time.Hour)
	b.report("pi", harness.Limit{Window: "week", UsedPercent: 100})
	assert.True(t, b.Snapshot()[0].ResetsAt.IsZero())
}

func TestEachReportIsRecordedInTheOrderItIsKept(t *testing.T) {
	t.Parallel()
	b := newBook(t)
	b.report("pi", harness.Limit{Window: "week", UsedPercent: 10, Weekly: true})
	b.clk.Advance(time.Minute)
	b.report("pi", harness.Limit{Window: "week", UsedPercent: 20, Weekly: true})
	assert.Equal(t, []state.HarnessLimit{
		{Harness: "pi", Window: "week", UsedPercent: 10, ReportedAt: t0, Weekly: true},
		{Harness: "pi", Window: "week", UsedPercent: 20, ReportedAt: t0.Add(time.Minute), Weekly: true},
	}, b.settings.set)
	assert.Equal(t, 20.0, b.Snapshot()[0].UsedPercent)
}

func TestAReportThatCannotBeRecordedStillHolds(t *testing.T) {
	t.Parallel()
	b := newBook(t)
	b.settings.setErr = errors.New("disk full")
	b.report("pi", harness.Limit{UsedPercent: 100})
	_, held := b.HeldUntil("pi")
	assert.True(t, held)
	assert.Contains(t, b.log.String(), "disk full")
}

// HoldWindow's since is when the hold began in this daemon: a report that
// renews a hold doesn't restart it, and a reload that lowers the threshold
// starts one with no report.
func TestAHoldsStartIsKeptUntilItEnds(t *testing.T) {
	t.Parallel()
	b := newBook(t)
	since, until := b.HoldWindow("pi")
	assert.True(t, since.IsZero())
	assert.True(t, until.IsZero())

	b.report("pi", harness.Limit{UsedPercent: 100, ResetsAt: b.at(5 * time.Hour)})
	b.clk.Advance(time.Hour)
	b.report("pi", harness.Limit{UsedPercent: 100, ResetsAt: b.at(6 * time.Hour)})
	since, until = b.HoldWindow("pi")
	assert.Equal(t, t0, since, "renewed, not restarted")
	assert.Equal(t, b.at(6*time.Hour), until)

	b.report("pi", harness.Limit{UsedPercent: 50, ResetsAt: b.at(6 * time.Hour)})
	since, until = b.HoldWindow("pi")
	assert.True(t, since.IsZero(), "released")
	assert.True(t, until.IsZero())

	b.clk.Advance(time.Hour)
	b.policy.threshold["pi"] = 40
	since, until = b.HoldWindow("pi")
	assert.Equal(t, b.at(2*time.Hour), since, "a reload held it")
	assert.Equal(t, b.at(6*time.Hour), until)
	b.clk.Advance(time.Hour)
	since, _ = b.HoldWindow("pi")
	assert.Equal(t, b.at(2*time.Hour), since)

	b.policy.threshold["pi"] = 100
	since, until = b.HoldWindow("pi")
	assert.True(t, since.IsZero(), "a reload released it")
	assert.True(t, until.IsZero())
}

func TestAHoldThatLapsesWithoutAReportEndsItsWindow(t *testing.T) {
	t.Parallel()
	b := newBook(t)
	b.report("pi", harness.Limit{UsedPercent: 100, ResetsAt: b.at(time.Hour)})
	b.clk.Advance(time.Hour)
	since, until := b.HoldWindow("pi")
	assert.True(t, since.IsZero())
	assert.True(t, until.IsZero())
	b.report("pi", harness.Limit{UsedPercent: 100, ResetsAt: b.at(3 * time.Hour)})
	since, _ = b.HoldWindow("pi")
	assert.Equal(t, b.at(time.Hour), since, "a hold after a lapse is a new one")
}

func TestBackgroundCapIsPerHarnessAndOnlyCountsWeeklyWindows(t *testing.T) {
	t.Parallel()
	b := newBook(t)
	b.policy.weekly = 65
	b.report("first", harness.Limit{Window: "short", UsedPercent: 80})
	b.report("first", harness.Limit{Window: "week", Weekly: true, UsedPercent: 64})
	_, capped := b.CappedUntil("first")
	assert.False(t, capped, "a short window past the cap and a week below it")
	reset := b.at(time.Hour)
	b.report("first", harness.Limit{Window: "week", Weekly: true, UsedPercent: 65, ResetsAt: reset})
	until, capped := b.CappedUntil("first")
	assert.True(t, capped)
	assert.Equal(t, reset, until)
	_, capped = b.CappedUntil("second")
	assert.False(t, capped, "a harness that hasn't reported its week isn't capped")

	limits := b.Snapshot()
	require.Len(t, limits, 2)
	assert.False(t, limits[0].BackgroundHeld, limits[0].Window)
	assert.True(t, limits[1].BackgroundHeld, limits[1].Window)

	b.policy.weekly = 70
	_, capped = b.CappedUntil("first")
	assert.False(t, capped, "the cap is read live")
	b.policy.weekly = 65
	b.clk.Advance(time.Hour)
	_, capped = b.CappedUntil("first")
	assert.False(t, capped, "the week reset")
}

func TestARestartedBookStillHoldsWhatWasRecorded(t *testing.T) {
	t.Parallel()
	b := newBook(t)
	b.policy.weekly = 65
	b.settings.saved = []state.HarnessLimit{
		{Harness: "pi", Window: "five_hour", UsedPercent: 100, ResetsAt: b.at(time.Hour), ReportedAt: t0.Add(-time.Hour)},
		{Harness: "pi", Window: "week", UsedPercent: 70, Weekly: true, ResetsAt: b.at(48 * time.Hour), ReportedAt: t0.Add(-time.Hour)},
		{Harness: "codex", Window: "five_hour", UsedPercent: 10, ResetsAt: b.at(time.Hour), ReportedAt: t0.Add(-time.Hour)},
	}
	require.NoError(t, b.Load(context.Background()))
	until, held := b.HeldUntil("pi")
	assert.True(t, held)
	assert.Equal(t, b.at(time.Hour), until)
	until, capped := b.CappedUntil("pi")
	assert.True(t, capped)
	assert.Equal(t, b.at(48*time.Hour), until)
	_, held = b.HeldUntil("codex")
	assert.False(t, held)

	b.clk.Advance(time.Minute)
	since, _ := b.HoldWindow("pi")
	assert.Equal(t, t0, since, "the hold began, for this daemon, when it loaded")
	since, _ = b.HoldWindow("codex")
	assert.True(t, since.IsZero())
}

func TestALoadThatFailsSaysSo(t *testing.T) {
	t.Parallel()
	b := newBook(t)
	b.settings.loadErr = errors.New("locked")
	require.ErrorIs(t, b.Load(context.Background()), b.settings.loadErr)
}

func TestASnapshotIsByHarnessThenWindow(t *testing.T) {
	t.Parallel()
	b := newBook(t)
	b.policy.threshold["codex"] = 90
	for _, l := range []struct{ harness, window string }{
		{"codex", "weekly"}, {"codex", "five_hour"}, {"claude-code", "seven_day"}, {"claude-code", "five_hour"}, {"codex", "daily"},
	} {
		b.report(l.harness, harness.Limit{Window: l.window})
	}
	var got []string
	for _, l := range b.Snapshot() {
		got = append(got, l.Harness+"/"+l.Window)
	}
	assert.Equal(t, []string{
		"claude-code/five_hour", "claude-code/seven_day", "codex/daily", "codex/five_hour", "codex/weekly",
	}, got)
	assert.Equal(t, planlimits.Limit{
		Harness: "codex", Window: "daily", ReportedAt: t0, LapsesAt: t0.Add(planlimits.NoResetHold), Threshold: 90,
	}, b.Snapshot()[2])
}

func TestEachHoldIsNotedOnce(t *testing.T) {
	t.Parallel()
	b := newBook(t)
	first, second := b.at(time.Hour), b.at(2*time.Hour)
	for i, step := range []struct {
		ticket             ident.TicketID
		harness            string
		until              time.Time
		ticketNew, userNew bool
	}{
		{"1", "pi", first, true, true},
		{"1", "pi", first, false, false},
		{"2", "pi", first, true, false},
		{"1", "pi", second, true, true},
		{"1", "codex", second, false, true},
	} {
		ticketNew, userNew := b.NoteHeld(step.ticket, step.harness, step.until)
		assert.Equal(t, step.ticketNew, ticketNew, "step %d: the ticket's", i)
		assert.Equal(t, step.userNew, userNew, "step %d: the user's", i)
	}
	b.Unheld("1")
	ticketNew, userNew := b.NoteHeld("1", "codex", second)
	assert.True(t, ticketNew, "a ticket that started is noted again when next held")
	assert.False(t, userNew)
}
