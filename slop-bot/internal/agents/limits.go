package agents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/planlimits"
	"github.com/lowaa/slop-factory/slop-bot/internal/agentspec"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// NoResetHold is how long a window at its limit holds when the harness gave
// no reset time (planlimits.NoResetHold).
const NoResetHold = planlimits.NoResetHold

// HarnessLimit is one of a harness's plan windows as it last reported it,
// for `slop-bot status`.
type HarnessLimit = planlimits.Limit

// limitPolicy is the configuration the plan limits are measured against,
// read live: a reload changes it.
type limitPolicy struct{ m *Manager }

func (p limitPolicy) Threshold(name string) float64 {
	if hc := p.m.cfg().Harnesses[name]; hc != nil {
		return hc.LimitThreshold
	}
	return 100
}

func (p limitPolicy) MaxWeeklyUsage() float64 { return p.m.concurrency().Background.MaxWeeklyUsage }

func (m *Manager) newPlanLimits() *planlimits.Book {
	var settings planlimits.Settings
	if m.opts.State != nil {
		settings = m.opts.State.Settings
	}
	return planlimits.New(m.opts.Clock, settings, limitPolicy{m}, m.opts.Logger)
}

// reportLimit records a harness's report of a window, and has the scheduler
// look again: a lower figure may release a hold.
func (m *Manager) reportLimit(ctx context.Context, name string, l *harness.Limit) {
	m.limits.Report(ctx, name, l)
	m.Kick()
}

// Limits is every harness's latest report of each window, by harness and
// window.
func (m *Manager) Limits() []HarnessLimit { return m.limits.Snapshot() }

// errHeld is a ticket that can't start yet: its harness is at its limit
// until until.
type errHeld struct {
	harness string
	until   time.Time
}

func (e *errHeld) Error() string {
	return fmt.Sprintf("%s is at its plan limit until %s", e.harness, e.until.Format(time.RFC3339))
}

// specFor is the agent spec t starts with. A started ticket that left its
// harness blank starts again on the harness its last agent ran on. If that
// harness was removed, validation parks the ticket instead of moving it.
// When its harness is at its limit, a ticket that left the harness, model and effort blank and has never
// been started goes to another configured harness that isn't; any other
// ticket waits. A ticket that names a harness chose it, and a started
// ticket's conversation lives in its harness, so neither is moved. A model
// or effort is one harness's, and not every harness's efforts are checked
// before a spawn.
func (m *Manager) specFor(ctx context.Context, rows *teamflow.Rows, t *tickets.Ticket) (tickets.AgentSpec, error) {
	cfg := m.cfg()
	asked, err := m.asked(ctx, rows, t)
	if err != nil {
		return asked, err
	}
	spec := agentspec.Resolve(asked, cfg)
	until, held := m.limits.HeldUntil(spec.Harness)
	if !held {
		return spec, nil
	}
	hold := &errHeld{harness: spec.Harness, until: until}
	if asked.Harness != "" || asked.Model != "" || asked.Effort != "" {
		return spec, hold
	}
	names := make([]string, 0, len(cfg.Harnesses))
	for n := range cfg.Harnesses {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		if n == spec.Harness {
			continue
		}
		if _, ok := m.opts.Harnesses.Harness(n); !ok {
			continue
		}
		if _, held := m.limits.HeldUntil(n); held {
			continue
		}
		// Resolved afresh, not spec with the harness swapped: the blank
		// model resolved to the held harness's, which n may not run.
		asked := t.Agent
		asked.Harness = n
		alt := agentspec.Resolve(asked, cfg)
		if agentspec.Validate(alt, cfg) == nil {
			return alt, nil
		}
	}
	return spec, hold
}

// asked is t's own spec, with a blank harness filled from its last agent
// when it has been started (specFor). Never guess on a failed lookup.
func (m *Manager) asked(ctx context.Context, rows *teamflow.Rows, t *tickets.Ticket) (tickets.AgentSpec, error) {
	asked := withRoleDefaults(t.Agent, m.roleDefaults(ctx, rows, t.ID))
	if asked.Harness != "" {
		return asked, nil
	}
	a, err := m.opts.State.Agents.LatestForTicket(ctx, t.ID)
	switch {
	case errors.Is(err, state.ErrNotFound):
		return asked, nil
	case err != nil:
		return asked, err
	}
	asked.Harness = a.Harness
	return asked, nil
}

// noteHeld records, once per hold, that t is waiting on its harness's
// limit, and tells the user once per harness.
func (m *Manager) noteHeld(ctx context.Context, t *tickets.Ticket, hold *errHeld) {
	ticketNew, userNew := m.limits.NoteHeld(t.ID, hold.harness, hold.until)
	if ticketNew {
		m.notify.event(ctx, EventHeld, "", t.ID, &api.HeldPayload{Harness: hold.harness, Until: hold.until})
	}
	if userNew {
		m.notify.tellUser(ctx, "", fmt.Sprintf("%s: new agents on it wait (`slop-bot status` shows the allowance)", hold.Error()))
	}
}

// wakeAt has the scheduler look again at t, when a held harness's hold
// ends. An earlier wake already set stands: that pass sets the next. Only
// the scheduler goroutine calls it.
func (m *Manager) wakeAt(t time.Time) {
	if t.IsZero() || (m.wake != nil && !t.Before(m.wakeTime)) {
		return
	}
	m.wakeTime = t
	m.wake = m.opts.Clock.After(t.Sub(m.opts.Clock.Now()))
}
