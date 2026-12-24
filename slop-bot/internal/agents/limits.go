package agents

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/agentspec"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// NoResetHold is how long a window at its limit holds when the harness gave
// no reset time. Only an agent on the harness can report a lower figure,
// and a held harness starts none, so an open-ended hold could last forever.
const NoResetHold = 30 * time.Minute

// HarnessLimit is one of a harness's plan windows as it last reported it,
// for `slop-bot status`.
type HarnessLimit struct {
	Harness string
	// Window names it within the harness, e.g. "five_hour".
	Window      string
	UsedPercent float64
	// ResetsAt is when the window resets; zero when the harness didn't say.
	ResetsAt   time.Time
	ReportedAt time.Time
	// LapsesAt is when the report stops describing the window: its reset,
	// or NoResetHold after it was made when the harness gave no reset time.
	LapsesAt time.Time
	// Threshold is the harness's limit_threshold, and Held says this window
	// is at it: no new agent starts on the harness until it resets.
	Threshold float64
	Held      bool
	// Weekly marks the plan's weekly window, and BackgroundHeld says it is
	// at concurrency.background.max_weekly_usage: no background work runs
	// on the harness until it resets.
	Weekly         bool
	BackgroundHeld bool
}

// limitKey is one window of one harness. Every agent on a harness draws on
// the same plan, so the latest report of a window, from any of them, is the
// harness's.
type limitKey struct{ harness, window string }

// limits tracks each harness's latest report of each plan window.
type limits struct {
	reports sync.Mutex
	mu      sync.Mutex
	latest  map[limitKey]state.HarnessLimit
	// toldHeld is the hold each harness was last reported to the user for,
	// by when it ends, so a hold is announced once, not on every pass.
	toldHeld map[string]time.Time
	// heldTickets is the hold each held ticket's event was recorded for.
	heldTickets map[ident.TicketID]time.Time
	// since is the start of each uninterrupted hold in this daemon.
	since map[string]time.Time
}

func newLimits() *limits {
	return &limits{latest: map[limitKey]state.HarnessLimit{}, toldHeld: map[string]time.Time{}, heldTickets: map[ident.TicketID]time.Time{},
		since: map[string]time.Time{}}
}

// loadLimits restores the limits a previous run recorded, so a restarted
// daemon doesn't start agents on a harness that is still at its limit.
func (m *Manager) loadLimits(ctx context.Context) error {
	saved, err := m.opts.State.Settings.HarnessLimits(ctx)
	if err != nil {
		return err
	}
	m.limits.mu.Lock()
	defer m.limits.mu.Unlock()
	for _, l := range saved {
		m.limits.latest[limitKey{l.Harness, l.Window}] = l
		if !m.holdsUntil(&l).IsZero() {
			m.limits.since[l.Harness] = m.opts.Clock.Now()
		}
	}
	return nil
}

// reportLimit records a harness's report of a window, and has the scheduler
// look again: a lower figure may release a hold.
func (m *Manager) reportLimit(ctx context.Context, name string, l *harness.Limit) {
	// Keep concurrent reports in the same order in memory and on disk,
	// without holding the scheduler's read lock across a database write.
	m.limits.reports.Lock()
	defer m.limits.reports.Unlock()
	hl := state.HarnessLimit{Harness: name, Window: l.Window, UsedPercent: l.UsedPercent, ResetsAt: l.ResetsAt, ReportedAt: m.opts.Clock.Now(), Weekly: l.Weekly}
	m.limits.mu.Lock()
	// Track the transition here. Scheduler passes can coalesce a release
	// and a fresh hold, or run well after the first report.
	wasHeld := !m.latestUntilLocked(name, m.holdsUntil).IsZero()
	key := limitKey{hl.Harness, hl.Window}
	// Several turns can fail together. A less specific rejection must not
	// erase an active reset learned from another one.
	prev := m.limits.latest[key]
	if hl.UsedPercent == 100 && prev.ResetsAt.After(hl.ReportedAt) &&
		(hl.ResetsAt.IsZero() || (hl.Window == "turn" && prev.ResetsAt.After(hl.ResetsAt))) {
		hl.ResetsAt = prev.ResetsAt
	}
	m.limits.latest[key] = hl
	if m.latestUntilLocked(name, m.holdsUntil).IsZero() {
		delete(m.limits.since, name)
	} else if !wasHeld {
		m.limits.since[name] = hl.ReportedAt
	}
	m.limits.mu.Unlock()
	if err := m.opts.State.Settings.SetHarnessLimit(ctx, &hl); err != nil {
		m.opts.Logger.Warn("agents: recording a harness limit", "harness", name, "err", err)
	}
	m.Kick()
}

func (m *Manager) threshold(name string) float64 {
	if hc := m.cfg().Harnesses[name]; hc != nil {
		return hc.LimitThreshold
	}
	return 100
}

// lapsesAt is when l stops describing its window.
func lapsesAt(l *state.HarnessLimit) time.Time {
	if l.ResetsAt.IsZero() {
		return l.ReportedAt.Add(NoResetHold)
	}
	return l.ResetsAt
}

// holdsUntil is when l stops holding its harness; zero when it doesn't.
func (m *Manager) holdsUntil(l *state.HarnessLimit) time.Time {
	return m.atUntil(l, m.threshold(l.Harness))
}

// capsUntil is when l stops holding its harness's background work; zero
// when it doesn't. Only a weekly window caps it: the 5-hour one comes back
// within the day, and the plan-limit hold covers it at its threshold.
func (m *Manager) capsUntil(l *state.HarnessLimit) time.Time {
	if !l.Weekly {
		return time.Time{}
	}
	return m.atUntil(l, m.concurrency().Background.MaxWeeklyUsage)
}

// atUntil is when l, at or past percent, lapses; zero when it is below
// percent or has lapsed already.
func (m *Manager) atUntil(l *state.HarnessLimit, percent float64) time.Time {
	if l.UsedPercent < percent {
		return time.Time{}
	}
	until := lapsesAt(l)
	if !m.opts.Clock.Now().Before(until) {
		return time.Time{}
	}
	return until
}

// heldUntil reports whether name is at its limit in any window, and when
// the last of those resets: a 5-hour window resetting doesn't free a plan
// whose weekly window is still full.
func (m *Manager) heldUntil(name string) (time.Time, bool) {
	return m.latestUntil(name, m.holdsUntil)
}

// cappedUntil reports whether name's background work is held by its weekly
// usage (capsUntil), and until when. A harness that hasn't reported its
// week isn't: holding on no figure would hold background work until some
// normal ticket happened to run on the harness.
func (m *Manager) cappedUntil(name string) (time.Time, bool) {
	return m.latestUntil(name, m.capsUntil)
}

// latestUntil is the latest of until over name's windows, and whether any
// holds.
func (m *Manager) latestUntil(name string, until func(*state.HarnessLimit) time.Time) (time.Time, bool) {
	m.limits.mu.Lock()
	defer m.limits.mu.Unlock()
	last := m.latestUntilLocked(name, until)
	return last, !last.IsZero()
}

func (m *Manager) latestUntilLocked(name string, until func(*state.HarnessLimit) time.Time) time.Time {
	var last time.Time
	for k, l := range m.limits.latest {
		if k.harness != name {
			continue
		}
		if u := until(&l); u.After(last) {
			last = u
		}
	}
	return last
}

// Limits is every harness's latest report of each window, by harness and
// window.
func (m *Manager) Limits() []HarnessLimit {
	m.limits.mu.Lock()
	defer m.limits.mu.Unlock()
	out := make([]HarnessLimit, 0, len(m.limits.latest))
	for _, l := range m.limits.latest {
		out = append(out, HarnessLimit{Harness: l.Harness, Window: l.Window, UsedPercent: l.UsedPercent, ResetsAt: l.ResetsAt,
			ReportedAt: l.ReportedAt, LapsesAt: lapsesAt(&l), Threshold: m.threshold(l.Harness), Held: !m.holdsUntil(&l).IsZero(),
			Weekly: l.Weekly, BackgroundHeld: !m.capsUntil(&l).IsZero()})
	}
	slices.SortFunc(out, func(a, b HarnessLimit) int {
		if a.Harness != b.Harness {
			return cmp.Compare(a.Harness, b.Harness)
		}
		return cmp.Compare(a.Window, b.Window)
	})
	return out
}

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
	until, held := m.heldUntil(spec.Harness)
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
		if _, held := m.heldUntil(n); held {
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
	m.limits.mu.Lock()
	prev, ticketNoted := m.limits.heldTickets[t.ID]
	ticketNoted = ticketNoted && prev.Equal(hold.until)
	m.limits.heldTickets[t.ID] = hold.until
	prev, userTold := m.limits.toldHeld[hold.harness]
	userTold = userTold && prev.Equal(hold.until)
	m.limits.toldHeld[hold.harness] = hold.until
	m.limits.mu.Unlock()
	if !ticketNoted {
		m.event(ctx, EventHeld, "", t.ID, &api.HeldPayload{Harness: hold.harness, Until: hold.until})
	}
	if !userTold {
		m.tellUser(ctx, "", fmt.Sprintf("%s: new agents on it wait (`slop-bot status` shows the allowance)", hold.Error()))
	}
}

// unheld forgets t's hold once it starts, so a later hold is noted again
// and the map doesn't grow with every ticket ever held.
func (m *Manager) unheld(t ident.TicketID) {
	m.limits.mu.Lock()
	delete(m.limits.heldTickets, t)
	m.limits.mu.Unlock()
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

// canRetry reports whether a, waiting out its harness (LimitWait or
// NetworkWait), may have its turn tried again now: a second rejection can
// renew a plan's hold while the queue is being served.
func (s *slotScheduler) canRetry(a *agent) (ok bool) {
	s.do(func(p *pool) {
		ok = !p.harnessHolds(a) && p.stop == running && !p.paused(a.ticket) && p.canTake(a)
	})
	return ok
}
