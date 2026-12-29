package agents

import (
	"context"
	"errors"
	"slices"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// slotWait is one agent in the slot queue: an agent with something to act
// on and no free slot. It may be live, parked, or (after a restart) still
// being resumed, so it carries its own ticket and pool.
type slotWait struct {
	agent  ident.AgentID
	ticket ident.TicketID
	pool   state.Pool
	// Only the scheduler can offer a background turn, after new normal
	// tickets. A second tell must not treat queue membership as an offer.
	offered bool
}

// enqueue puts w at the back of the slot queue unless it is already
// queued, and records it in state.db. The write goes to the queue writer,
// in the order the slotScheduler made the changes, so state.db's order is
// always the order here, without a contended write holding up the loop.
func (p *pool) enqueue(w slotWait) {
	if p.queuedAt(w.agent) >= 0 {
		return
	}
	p.queue = append(p.queue, w)
	m := p.m
	p.write(func(ctx context.Context) {
		if err := m.queue.PushFront(ctx, w.pool, w.ticket); err != nil {
			m.opts.Logger.Warn("agents: recording a slot queue place", "agent", w.agent, "err", err)
		}
	})
}

// dequeue takes id out of the slot queue, and state.db's.
func (p *pool) dequeue(id ident.AgentID) {
	i := p.queuedAt(id)
	if i < 0 {
		return
	}
	w := p.queue[i]
	p.queue = slices.Delete(p.queue, i, i+1)
	m := p.m
	p.write(func(ctx context.Context) {
		if _, err := m.queue.Remove(ctx, w.ticket); err != nil {
			m.opts.Logger.Warn("agents: removing a slot queue place", "agent", id, "err", err)
		}
	})
}

// write has the queue writer record a change, in order, and the request
// that made it wait for it (see slotScheduler.do).
func (p *pool) write(f func(ctx context.Context)) {
	p.pending = append(p.pending, p.writer.add(f))
}

func (p *pool) queuedAt(id ident.AgentID) int {
	return slices.IndexFunc(p.queue, func(w slotWait) bool { return w.agent == id })
}

// ahead reports whether an agent of pl is queued ahead of id, or, for id
// "", queued at all, that a turn or start for ticket must let go first. A
// background agent never holds up a normal one; for background work, a
// normal agent queued anywhere, even behind it, goes first.
func (p *pool) ahead(pl state.Pool, id ident.AgentID, ticket ident.TicketID) bool {
	bg := p.m.background.has(ticket)
	passed := false
	for _, w := range p.queue {
		if w.agent == id {
			if !bg {
				return false
			}
			passed = true
			continue
		}
		if p.m.slotPool(w.pool) != p.m.slotPool(pl) || p.held(w) {
			continue
		}
		if !p.m.background.has(w.ticket) || (bg && !passed) {
			return true
		}
	}
	return false
}

// harnessHolds reports whether a waits for its harness, not for a slot: a
// plan at its limit, or a network retry not yet due.
func (p *pool) harnessHolds(a *agent) bool {
	st := a.status.Load()
	if st.LimitWait {
		_, held := p.m.limits.HeldUntil(a.harness)
		return held
	}
	return p.m.opts.Clock.Now().Before(st.NetworkRetryAt)
}

// Keep a waiter's FIFO place, but let other agents use this pool until what
// it waits for clears.
func (p *pool) held(w slotWait) bool {
	if p.away[w.ticket] || p.departures[w.ticket] != nil {
		return true
	}
	a := p.live[w.agent]
	if a == nil {
		return false
	}
	if p.harnessHolds(a) {
		return true
	}
	if !p.m.background.has(w.ticket) {
		return false
	}
	_, held := p.m.limits.CappedUntil(a.harness)
	return held
}

func (p *pool) deliveryReady(a *agent, held bool) bool {
	if !p.m.background.has(a.ticket) {
		return held || p.canTake(a)
	}
	i := p.queuedAt(a.id)
	if i < 0 {
		p.m.Kick()
		return false
	}
	offered := p.queue[i].offered
	p.queue[i].offered = false
	return offered && p.canTake(a)
}

func (p *pool) canTake(a *agent) bool {
	return !p.waits(a.pool, a.id, a.ticket, a.harness) && p.slotFree(a.pool, a.id, a.ticket)
}

// waits reports whether agent id of ticket, on harness, must wait for its
// turn: someone goes first (ahead), or it is background work and the
// harness's week is at its cap.
func (p *pool) waits(pl state.Pool, id ident.AgentID, ticket ident.TicketID, harness string) bool {
	if p.ahead(pl, id, ticket) {
		return true
	}
	if !p.m.background.has(ticket) {
		return false
	}
	_, capped := p.m.limits.CappedUntil(harness)
	return capped
}

// loadQueue rebuilds the slot queue from state.db, before any agent is
// resumed: resumes run at once, and without it the first to finish would
// take the slot, whatever its place. A place whose ticket has no live
// agent, or one a person has attached (an attached agent holds a slot of
// its own), is dropped.
func (m *Manager) loadQueue(ctx context.Context) error {
	var ws []slotWait
	for _, pool := range append([]state.Pool{state.PoolNormal, state.PoolUrgent}, m.rolePools()...) {
		places, err := m.opts.State.Queue.List(ctx, pool)
		if err != nil {
			return err
		}
		for _, q := range places {
			a, err := m.opts.State.Agents.LiveForTicket(ctx, q.Ticket)
			switch {
			case errors.Is(err, state.ErrNotFound) || (err == nil && a.Mode == state.ModeAttached):
				if _, err := m.opts.State.Queue.Remove(ctx, q.Ticket); err != nil {
					return err
				}
				continue
			case err != nil:
				return err
			}
			ws = append(ws, slotWait{agent: a.ID, ticket: a.Ticket, pool: a.Pool})
		}
	}
	m.slots.loadQueue(ws)
	return nil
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
