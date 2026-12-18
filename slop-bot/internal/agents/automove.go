package agents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/agentspec"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func (m *Manager) holdWindow(name string) (since, until time.Time) {
	m.limits.mu.Lock()
	defer m.limits.mu.Unlock()
	until = m.latestUntilLocked(name, m.holdsUntil)
	if until.IsZero() {
		delete(m.limits.since, name)
	} else if _, ok := m.limits.since[name]; !ok {
		// A reload can lower the threshold without a new report.
		m.limits.since[name] = m.opts.Clock.Now()
	}
	return m.limits.since[name], until
}

func (m *Manager) moveDue(name string) bool {
	since, until := m.holdWindow(name)
	return !until.IsZero() && !m.opts.Clock.Now().Before(since.Add(m.cfg().Agents.AutoMove.After.D()))
}

// autoMove moves the agents of every harness held by its plan limit for
// agents.auto_move.after to the first harness of agents.auto_move.to that
// isn't held and runs their ticket: their work needn't wait for the
// reset. An agent mid-turn is left to end its turn (the turn's end kicks
// the scheduler again), as is one a person has or that is finishing. Only
// the scheduler goroutine calls it.
func (m *Manager) autoMove(ctx context.Context) {
	am := &m.cfg().Agents.AutoMove
	if !am.On() {
		return
	}
	var due []string
	for name := range m.cfg().Harnesses {
		since, until := m.holdWindow(name)
		if until.IsZero() {
			continue
		}
		if at := since.Add(am.After.D()); m.opts.Clock.Now().Before(at) {
			m.wakeAt(at)
			continue
		}
		// Looked at again as the hold ends, in case it is moved on by then.
		m.wakeAt(until)
		due = append(due, name)
	}
	if len(due) == 0 {
		return
	}
	live, err := m.opts.State.Agents.ListLive(ctx)
	if err != nil {
		m.opts.Logger.Warn("agents: listing agents to move off a held harness", "err", err)
		return
	}
	for _, a := range live {
		if slices.Contains(due, a.Harness) {
			m.autoMoveOne(ctx, a, am)
		}
	}
}

// autoMoveOne moves a, on a held harness, if it can be moved now and
// somewhere will take it.
func (m *Manager) autoMoveOne(ctx context.Context, a *state.Agent, am *config.AutoMove) {
	r, ok := m.agentOf(a.ID)
	if !ok || r.status.Load().Turning {
		return
	}
	to, ok := m.fallbackFor(a, am)
	if !ok {
		m.opts.Logger.Info("agents: no harness to move an agent off a held one to", "agent", a.ID, "harness", a.Harness)
		return
	}
	why := fmt.Sprintf("%s was held by its plan limit for %s", a.Harness, config.ShortDuration(am.After.D()))
	moved, err := m.move(ctx, &MoveRequest{Ticket: a.Ticket, Spec: tickets.AgentSpec{Harness: to}, Why: why}, a.ID)
	switch {
	case errors.Is(err, ErrNotMovable), errors.Is(err, ErrNoLiveAgent):
		// Its state moved on since it was read: the next pass looks again.
		m.opts.Logger.Debug("agents: not moving an agent off a held harness now", "agent", a.ID, "err", err)
	case err != nil:
		m.opts.Logger.Warn("agents: moving an agent off a held harness", "agent", a.ID, "err", err)
	default:
		m.tellUser(ctx, "", fmt.Sprintf("ticket %s moved from %s to %s: %s (agents.auto_move)", a.Ticket, moved.From, to, why))
	}
}

// fallbackFor is the first harness of am.To, not a's, that this build runs
// and isn't held, and that takes the spec a's ticket would start with
// there: its model and effort resolved afresh, since a's are its
// harness's.
func (m *Manager) fallbackFor(a *state.Agent, am *config.AutoMove) (string, bool) {
	background := m.background.has(a.Ticket)
	for _, n := range am.To {
		if n == a.Harness {
			continue
		}
		if _, ok := m.opts.Harnesses.Harness(n); !ok {
			continue
		}
		if _, held := m.heldUntil(n); held {
			continue
		}
		if background {
			if until, capped := m.cappedUntil(n); capped {
				m.wakeAt(until)
				continue
			}
		}
		if agentspec.Validate(agentspec.Resolve(tickets.AgentSpec{Harness: n}, m.cfg()), m.cfg()) == nil {
			return n, true
		}
	}
	return "", false
}
