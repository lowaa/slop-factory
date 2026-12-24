package agents

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// A start that only ran out of time is no misconfiguration: an overloaded
// host can be slow to make worktrees or bring a harness up. It is tried
// again after a wait that grows with each timeout, its claim let go so
// another host may take it meanwhile; the ticket is parked only once
// MaxStartTimeouts in a row have timed out here. The count is this host's
// own: with several hosts the first to use its tries up parks the ticket,
// which still bounds the tries.
const (
	// MaxStartTimeouts is how many starts of one ticket in a row may run out
	// of time on this host before it is parked as misconfigured.
	MaxStartTimeouts = 3
	// StartRetryFirst is the wait after a ticket's first timed-out start;
	// each further one doubles it.
	StartRetryFirst = time.Minute
)

// errStartTimedOut is a start that ran out of time and will be tried again.
var errStartTimedOut = errors.New("agents: the start timed out")

func startRetryWait(tries int) time.Duration { return StartRetryFirst << (tries - 1) }

// startDeadlineKey is the start timeout's deadline, carried by the start's
// context. A deadline on a clock other than the wall's may end the context
// as Canceled rather than DeadlineExceeded (older go-server-kit clocks do),
// so a start that ran out of time is told by its clock, not its error.
type startDeadlineKey struct{}

// startContext is a start's context: ended by Stop, or at the start
// timeout on the injected clock.
func (m *Manager) startContext() (context.Context, context.CancelFunc) {
	deadline := m.opts.Clock.Now().Add(m.startTimeout())
	ctx, cancel := clock.WithDeadline(m.base, m.opts.Clock, deadline)
	return context.WithValue(ctx, startDeadlineKey{}, deadline), cancel
}

// startTimedOut reports whether a start failed because ctx, the start's
// own, ran past the start timeout: not the daemon stopping, nor an error
// of its own.
func (m *Manager) startTimedOut(ctx context.Context) bool {
	deadline, ok := ctx.Value(startDeadlineKey{}).(time.Time)
	return ok && m.base.Err() == nil && ctx.Err() != nil && !m.opts.Clock.Now().Before(deadline)
}

// timedOutStart is a start of t that ran out of time, counted: tries in a
// row on this host, and whether the count was saved.
type timedOutStart struct {
	t       *tickets.Ticket
	tries   int
	counted bool
	cause   error
}

// retryTimedOutStart counts and settles t's start, which ran out of time
// before it recorded an agent.
func (m *Manager) retryTimedOutStart(ctx context.Context, t *tickets.Ticket, cause error) error {
	return m.settleTimedOutStart(ctx, m.countTimedOutStart(ctx, t, cause))
}

// countTimedOutStart counts t's start, which ran out of time, and sets the
// wait before the next. It is saved before the start lets its agent go:
// the scheduler's pass that brings must find the ticket waiting, or it
// would start it again at once.
func (m *Manager) countTimedOutStart(ctx context.Context, t *tickets.Ticket, cause error) *timedOutStart {
	ctx = context.WithoutCancel(ctx)
	s := &timedOutStart{t: t, tries: 1, cause: cause}
	all, err := m.opts.State.StartTimeouts.All(ctx)
	if err == nil {
		if prev := all[t.ID]; prev != nil && prev.TicketVersion == t.Version {
			s.tries = prev.Tries + 1
		}
		if s.tries >= MaxStartTimeouts {
			// The count is kept: a park the ticket server couldn't take
			// leaves the next start the last try, and one it took changes
			// the ticket, which starts the count again once it is requeued.
			return s
		}
		err = m.opts.State.StartTimeouts.Record(ctx, &state.StartTimeout{
			Ticket: t.ID, Tries: s.tries, RetryAt: m.opts.Clock.Now().Add(startRetryWait(s.tries)), TicketVersion: t.Version,
		})
	}
	if err != nil {
		m.opts.Logger.Warn("agents: counting a ticket's timed-out start", "ticket", t.ID, "err", err)
	}
	s.counted = err == nil
	return s
}

// settleTimedOutStart lets the claim of s's ticket go, so another host
// may take it while this one waits to try again; or, its tries used up,
// parks it as misconfigured. A count that couldn't be saved parks it too:
// without one the tries would have no bound.
func (m *Manager) settleTimedOutStart(ctx context.Context, s *timedOutStart) error {
	ctx = context.WithoutCancel(ctx)
	t := s.t
	if !s.counted {
		return m.misconfigure(ctx, t, fmt.Errorf("its agent's start ran out of time %d times in a row: %w", s.tries, s.cause))
	}
	if _, err := m.opts.Tickets.Release(ctx, ident.UserPrincipal(), t.ID, m.opts.Machine); err != nil {
		m.opts.Logger.Warn("agents: releasing the claim of a ticket whose start timed out", "ticket", t.ID, "err", err)
	}
	m.opts.Logger.Info("agents: a ticket's start timed out, and will be tried again",
		"ticket", t.ID, "count", s.tries, "retry_in", startRetryWait(s.tries), "err", s.cause)
	return fmt.Errorf("%w: ticket %s, try %d of %d: %w", errStartTimedOut, t.ID, s.tries, MaxStartTimeouts, s.cause)
}

// clearStartTimeouts starts ticket's count of timed-out starts again.
func (m *Manager) clearStartTimeouts(ctx context.Context, ticket ident.TicketID) {
	if err := m.opts.State.StartTimeouts.Clear(context.WithoutCancel(ctx), ticket); err != nil {
		m.opts.Logger.Warn("agents: clearing a ticket's timed-out starts", "ticket", ticket, "err", err)
	}
}

// startRetries is which of ts wait here after a timed-out start; the
// scheduler wakes when the first wait is over. A ticket changed since its
// last timeout (the user requeued it, say) counts afresh.
func (m *Manager) startRetries(ctx context.Context, ts []*tickets.Ticket) map[ident.TicketID]bool {
	all, err := m.opts.State.StartTimeouts.All(ctx)
	if err != nil {
		m.opts.Logger.Warn("agents: reading timed-out starts", "err", err)
		return nil
	}
	if len(all) == 0 {
		return nil
	}
	now := m.opts.Clock.Now()
	waits := map[ident.TicketID]bool{}
	for _, t := range ts {
		st := all[t.ID]
		switch {
		case st == nil:
		case st.TicketVersion != t.Version:
			m.clearStartTimeouts(ctx, t.ID)
		case now.Before(st.RetryAt):
			waits[t.ID] = true
			m.wakeAt(st.RetryAt)
		}
	}
	return waits
}
