package agents

import (
	"context"
	"errors"
	"fmt"
	"time"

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

// startTimedOut reports whether a start failed because ctx, the start's
// own, ran past the start timeout: not the daemon stopping, nor an error
// of its own.
func (m *Manager) startTimedOut(ctx context.Context) bool {
	return m.base.Err() == nil && errors.Is(ctx.Err(), context.DeadlineExceeded)
}

// retryTimedOutStart counts t's start, which ran out of time, and lets
// its claim go so the start can be tried again after a wait; or, its tries
// used up, parks it as misconfigured. A count that can't be saved parks it
// too: without one the tries would have no bound.
func (m *Manager) retryTimedOutStart(ctx context.Context, t *tickets.Ticket, cause error) error {
	ctx = context.WithoutCancel(ctx)
	tries := 1
	all, err := m.opts.State.StartTimeouts.All(ctx)
	if err == nil {
		if prev := all[t.ID]; prev != nil && prev.TicketVersion == t.Version {
			tries = prev.Tries + 1
		}
	}
	if err == nil && tries < MaxStartTimeouts {
		err = m.opts.State.StartTimeouts.Record(ctx, &state.StartTimeout{
			Ticket: t.ID, Tries: tries, RetryAt: m.opts.Clock.Now().Add(startRetryWait(tries)), TicketVersion: t.Version,
		})
		if err == nil {
			if _, err := m.opts.Tickets.Release(ctx, ident.UserPrincipal(), t.ID, m.opts.Machine); err != nil {
				m.opts.Logger.Warn("agents: releasing the claim of a ticket whose start timed out", "ticket", t.ID, "err", err)
			}
			m.opts.Logger.Info("agents: a ticket's start timed out, and will be tried again",
				"ticket", t.ID, "count", tries, "retry_in", startRetryWait(tries), "err", cause)
			return fmt.Errorf("%w: ticket %s, try %d of %d: %w", errStartTimedOut, t.ID, tries, MaxStartTimeouts, cause)
		}
	}
	if err != nil {
		m.opts.Logger.Warn("agents: counting a ticket's timed-out start", "ticket", t.ID, "err", err)
	}
	m.clearStartTimeouts(ctx, t.ID)
	return m.misconfigure(ctx, t, fmt.Errorf("its agent's start ran out of time %d times in a row: %w", tries, cause))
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
