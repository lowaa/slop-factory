package doctor

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/lowaa/go-server-kit/clock"
)

const (
	// CheckEvery is how often the daemon checks a machine with nothing
	// wrong. The checks take about a second and spend no tokens, but each
	// starts the harnesses' CLIs, and agy's asks its server.
	CheckEvery = time.Hour
	// RecheckEvery is how often it checks one with a failure, so that a fix
	// shows soon after it is made. It is the monitor's tick.
	RecheckEvery = 5 * time.Minute
)

// Failure is a failing check, and when it was first seen failing.
type Failure struct {
	Result
	Since time.Time
}

// MonitorOptions are a Monitor's inputs; all are required.
type MonitorOptions struct {
	// Check runs the checks.
	Check  func(context.Context) *Report
	Clock  clock.Clock
	Logger *slog.Logger
}

// Monitor keeps what fails of the checks the daemon runs on a schedule. It
// is safe for concurrent use.
type Monitor struct {
	opts *MonitorOptions

	mu       sync.Mutex
	ran      time.Time
	failures []Failure
}

// NewMonitor returns a Monitor that has checked nothing yet.
func NewMonitor(opts *MonitorOptions) *Monitor { return &Monitor{opts: opts} }

// Tick runs the checks if they are due: CheckEvery after the last run, or
// at the next tick while something fails. Call it every RecheckEvery.
func (m *Monitor) Tick(ctx context.Context) error {
	if !m.due() {
		return nil
	}
	report := m.opts.Check(ctx)
	if err := ctx.Err(); err != nil {
		// Stopping cut the probes short: what they say is about that.
		return err
	}
	m.keep(report)
	return nil
}

// Failures are the checks that failed when last run, in the report's order.
func (m *Monitor) Failures() []Failure {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Failure(nil), m.failures...)
}

func (m *Monitor) due() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ran.IsZero() || len(m.failures) > 0 || m.opts.Clock.Now().Sub(m.ran) >= CheckEvery
}

type checkID struct{ group, name string }

func (m *Monitor) keep(r *Report) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.opts.Clock.Now()
	before := make(map[checkID]time.Time, len(m.failures))
	for _, f := range m.failures {
		before[checkID{f.Group, f.Name}] = f.Since
	}
	var out []Failure
	seen := map[checkID]bool{}
	for _, res := range r.Results {
		id := checkID{res.Group, res.Name}
		// One tool can be checked twice under one name (git, when
		// doctor.require lists it too): it is one thing to fix.
		if res.Level != Fail || seen[id] {
			continue
		}
		seen[id] = true
		since, known := before[id]
		if !known {
			since = now
			m.opts.Logger.Warn("doctor: a check fails", "check", res.Group+": "+res.Name, "detail", res.Detail)
		}
		out = append(out, Failure{Result: res, Since: since})
	}
	for id := range before {
		if !seen[id] {
			m.opts.Logger.Info("doctor: a check no longer fails", "check", id.group+": "+id.name)
		}
	}
	m.ran, m.failures = now, out
}
