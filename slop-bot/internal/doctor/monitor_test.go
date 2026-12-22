package doctor_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/doctor"
)

// monitored is a Monitor over a report the test sets, and a clock it moves.
type monitored struct {
	*doctor.Monitor
	t      *testing.T
	now    time.Time
	report []doctor.Result
	runs   int
}

func newMonitored(t *testing.T) *monitored {
	m := &monitored{t: t, now: time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)}
	m.Monitor = doctor.NewMonitor(&doctor.MonitorOptions{
		Check: func(context.Context) *doctor.Report {
			m.runs++
			return &doctor.Report{Results: m.report}
		},
		Clock: clock.Func(func() time.Time { return m.now }), Logger: slog.New(slog.DiscardHandler),
	})
	return m
}

// tick moves the clock on by d and ticks.
func (m *monitored) tick(d time.Duration) {
	m.t.Helper()
	m.now = m.now.Add(d)
	require.NoError(m.t, m.Tick(m.t.Context()))
}

func TestAHealthyMachineIsCheckedAtStartAndThenHourly(t *testing.T) {
	t.Parallel()
	m := newMonitored(t)
	m.report = []doctor.Result{{Group: "harness codex", Name: "version", Level: doctor.Warn}}
	m.tick(0)
	assert.Equal(t, 1, m.runs)
	m.tick(doctor.CheckEvery - time.Second)
	assert.Equal(t, 1, m.runs, "not due yet")
	m.tick(time.Second)
	assert.Equal(t, 2, m.runs)
	assert.Empty(t, m.Failures(), "a warning isn't a failure")
}

func TestAFailureIsCheckedAgainAtEachTickUntilItPasses(t *testing.T) {
	t.Parallel()
	m := newMonitored(t)
	signedOut := doctor.Result{Group: "harness codex", Name: "signed in", Level: doctor.Fail, Detail: "not signed in"}
	noGit := doctor.Result{Group: "prerequisites", Name: "git", Level: doctor.Fail}
	m.report = []doctor.Result{signedOut}
	first := m.now
	m.tick(0)
	// doctor.require can list git too, under the same name.
	m.report = []doctor.Result{noGit, noGit, signedOut}
	m.tick(doctor.RecheckEvery)
	assert.Equal(t, 2, m.runs)
	assert.Equal(t, []doctor.Failure{{Result: noGit, Since: m.now}, {Result: signedOut, Since: first}}, m.Failures(),
		"each once, and since it first failed")

	m.report = nil
	m.tick(doctor.RecheckEvery)
	assert.Empty(t, m.Failures())
	m.tick(doctor.RecheckEvery)
	assert.Equal(t, 3, m.runs, "nothing fails: back to hourly")
}

// The daemon stopping kills the probes, which then fail: that says nothing
// about the machine.
func TestARunCutShortIsNotKept(t *testing.T) {
	t.Parallel()
	m := newMonitored(t)
	m.report = []doctor.Result{{Group: "harness codex", Name: "signed in", Level: doctor.Fail}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, m.Tick(ctx), context.Canceled)
	assert.Empty(t, m.Failures())
}
