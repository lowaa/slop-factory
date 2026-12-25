// Package planlimits keeps each harness's plan windows as its agents last
// reported them, and decides from them which harnesses are held: no new
// agent starts on a harness at its limit_threshold, and no background work
// runs on one whose week is at concurrency.background.max_weekly_usage.
package planlimits

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// NoResetHold is how long a window at its limit holds when the harness gave
// no reset time. Only an agent on the harness can report a lower figure,
// and a held harness starts none, so an open-ended hold could last forever.
const NoResetHold = 30 * time.Minute

// Limit is one of a harness's plan windows as it last reported it, for
// `slop-bot status`.
type Limit struct {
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

// Settings is where reports outlive the daemon: state.Settings.
type Settings interface {
	HarnessLimits(ctx context.Context) ([]state.HarnessLimit, error)
	SetHarnessLimit(ctx context.Context, l *state.HarnessLimit) error
}

// Policy is the configuration holds are measured against. A Book reads it
// at each use, never caching it: a reload can lower a threshold without a
// new report, and the hold must follow.
type Policy interface {
	// Threshold is the harness's limit_threshold, 100 when it has none.
	Threshold(harness string) float64
	// MaxWeeklyUsage is concurrency.background.max_weekly_usage.
	MaxWeeklyUsage() float64
}

// key is one window of one harness. Every agent on a harness draws on the
// same plan, so the latest report of a window, from any of them, is the
// harness's.
type key struct{ harness, window string }

// Book is every harness's latest report of each window. It calls nothing
// outside itself while holding its lock but Policy and the clock, so a
// caller may ask it from under a lock of its own (the slot pool does).
type Book struct {
	clk      clock.Clock
	settings Settings
	policy   Policy
	logger   *slog.Logger

	// reports keeps concurrent reports in the same order in memory and on
	// disk, without holding mu across a database write.
	reports sync.Mutex
	mu      sync.Mutex
	latest  map[key]state.HarnessLimit
	// toldHeld is the hold each harness was last reported to the user for,
	// by when it ends, so a hold is announced once, not on every pass.
	toldHeld map[string]time.Time
	// heldTickets is the hold each held ticket's event was recorded for.
	heldTickets map[ident.TicketID]time.Time
	// since is the start of each uninterrupted hold in this daemon.
	since map[string]time.Time
}

// New is an empty Book; Load fills it from settings.
func New(clk clock.Clock, settings Settings, policy Policy, logger *slog.Logger) *Book {
	return &Book{
		clk: clk, settings: settings, policy: policy, logger: logger,
		latest: map[key]state.HarnessLimit{}, toldHeld: map[string]time.Time{},
		heldTickets: map[ident.TicketID]time.Time{}, since: map[string]time.Time{},
	}
}

// Load restores the limits a previous run recorded, so a restarted daemon
// doesn't start agents on a harness that is still at its limit.
func (b *Book) Load(ctx context.Context) error {
	saved, err := b.settings.HarnessLimits(ctx)
	if err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, l := range saved {
		b.latest[key{l.Harness, l.Window}] = l
		if !b.holdsUntil(&l).IsZero() {
			b.since[l.Harness] = b.clk.Now()
		}
	}
	return nil
}

// Report records a harness's report of a window. The caller has the
// scheduler look again: a lower figure may release a hold.
func (b *Book) Report(ctx context.Context, name string, l *harness.Limit) {
	b.reports.Lock()
	defer b.reports.Unlock()
	hl := state.HarnessLimit{Harness: name, Window: l.Window, UsedPercent: l.UsedPercent, ResetsAt: l.ResetsAt, ReportedAt: b.clk.Now(), Weekly: l.Weekly}
	b.mu.Lock()
	// Track the transition here. Scheduler passes can coalesce a release
	// and a fresh hold, or run well after the first report.
	wasHeld := !b.latestUntilLocked(name, b.holdsUntil).IsZero()
	k := key{hl.Harness, hl.Window}
	// Several turns can fail together. A less specific rejection must not
	// erase an active reset learned from another one.
	prev := b.latest[k]
	if hl.UsedPercent == 100 && prev.ResetsAt.After(hl.ReportedAt) &&
		(hl.ResetsAt.IsZero() || (hl.Window == "turn" && prev.ResetsAt.After(hl.ResetsAt))) {
		hl.ResetsAt = prev.ResetsAt
	}
	b.latest[k] = hl
	if b.latestUntilLocked(name, b.holdsUntil).IsZero() {
		delete(b.since, name)
	} else if !wasHeld {
		b.since[name] = hl.ReportedAt
	}
	b.mu.Unlock()
	if err := b.settings.SetHarnessLimit(ctx, &hl); err != nil {
		b.logger.Warn("agents: recording a harness limit", "harness", name, "err", err)
	}
}

// HeldUntil reports whether name is at its limit in any window, and when
// the last of those resets: a 5-hour window resetting doesn't free a plan
// whose weekly window is still full.
func (b *Book) HeldUntil(name string) (time.Time, bool) {
	return b.latestUntil(name, b.holdsUntil)
}

// CappedUntil reports whether name's background work is held by its weekly
// usage, and until when. A harness that hasn't reported its week isn't:
// holding on no figure would hold background work until some normal ticket
// happened to run on the harness.
func (b *Book) CappedUntil(name string) (time.Time, bool) {
	return b.latestUntil(name, b.capsUntil)
}

// HoldWindow is when name's current hold began in this daemon and when it
// ends; both zero when it isn't held.
func (b *Book) HoldWindow(name string) (since, until time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	until = b.latestUntilLocked(name, b.holdsUntil)
	if until.IsZero() {
		delete(b.since, name)
	} else if _, ok := b.since[name]; !ok {
		// A reload can lower the threshold without a new report.
		b.since[name] = b.clk.Now()
	}
	return b.since[name], until
}

// NoteHeld records that ticket waits on harness until until, and says what
// is new: the ticket's hold (it hasn't been recorded for this hold) and the
// harness's (the user hasn't been told of it). A hold is new again once its
// end moves.
func (b *Book) NoteHeld(ticket ident.TicketID, harness string, until time.Time) (ticketNew, userNew bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	prev, noted := b.heldTickets[ticket]
	b.heldTickets[ticket] = until
	told, ok := b.toldHeld[harness]
	b.toldHeld[harness] = until
	return !noted || !prev.Equal(until), !ok || !told.Equal(until)
}

// Unheld forgets ticket's hold once it starts, so a later hold is noted
// again and the map doesn't grow with every ticket ever held.
func (b *Book) Unheld(ticket ident.TicketID) {
	b.mu.Lock()
	delete(b.heldTickets, ticket)
	b.mu.Unlock()
}

// Snapshot is every harness's latest report of each window, by harness and
// window.
func (b *Book) Snapshot() []Limit {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Limit, 0, len(b.latest))
	for _, l := range b.latest {
		out = append(out, Limit{Harness: l.Harness, Window: l.Window, UsedPercent: l.UsedPercent, ResetsAt: l.ResetsAt,
			ReportedAt: l.ReportedAt, LapsesAt: lapsesAt(&l), Threshold: b.policy.Threshold(l.Harness), Held: !b.holdsUntil(&l).IsZero(),
			Weekly: l.Weekly, BackgroundHeld: !b.capsUntil(&l).IsZero()})
	}
	slices.SortFunc(out, func(a, c Limit) int {
		if a.Harness != c.Harness {
			return cmp.Compare(a.Harness, c.Harness)
		}
		return cmp.Compare(a.Window, c.Window)
	})
	return out
}

// lapsesAt is when l stops describing its window.
func lapsesAt(l *state.HarnessLimit) time.Time {
	if l.ResetsAt.IsZero() {
		return l.ReportedAt.Add(NoResetHold)
	}
	return l.ResetsAt
}

// holdsUntil is when l stops holding its harness; zero when it doesn't.
func (b *Book) holdsUntil(l *state.HarnessLimit) time.Time {
	return b.atUntil(l, b.policy.Threshold(l.Harness))
}

// capsUntil is when l stops holding its harness's background work; zero
// when it doesn't. Only a weekly window caps it: the 5-hour one comes back
// within the day, and the plan-limit hold covers it at its threshold.
func (b *Book) capsUntil(l *state.HarnessLimit) time.Time {
	if !l.Weekly {
		return time.Time{}
	}
	return b.atUntil(l, b.policy.MaxWeeklyUsage())
}

// atUntil is when l, at or past percent, lapses; zero when it is below
// percent or has lapsed already.
func (b *Book) atUntil(l *state.HarnessLimit, percent float64) time.Time {
	if l.UsedPercent < percent {
		return time.Time{}
	}
	until := lapsesAt(l)
	if !b.clk.Now().Before(until) {
		return time.Time{}
	}
	return until
}

// latestUntil is the latest of until over name's windows, and whether any
// holds.
func (b *Book) latestUntil(name string, until func(*state.HarnessLimit) time.Time) (time.Time, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	last := b.latestUntilLocked(name, until)
	return last, !last.IsZero()
}

func (b *Book) latestUntilLocked(name string, until func(*state.HarnessLimit) time.Time) time.Time {
	var last time.Time
	for k, l := range b.latest {
		if k.harness != name {
			continue
		}
		if u := until(&l); u.After(last) {
			last = u
		}
	}
	return last
}
