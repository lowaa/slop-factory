package agents

import (
	"sync"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Background tickets (tickets.Ticket.Background) run on spare capacity
// only. They take the normal pool's slots, but:
//   - new background work starts only when no normal agent is queued for a
//     slot and every eligible normal ticket has been offered one first;
//   - a background agent with something to act on is served only when no
//     normal agent is queued for a slot at all, wherever it is in the queue;
//   - neither happens while the harness's weekly window is at
//     concurrency.background.max_weekly_usage;
//   - past max_live, a background agent is parked before any other, and a
//     background start parks only another background agent.
//
// A parked background agent keeps its queue place, and is resumed when the
// rules above let it be served.

// backgroundTickets is which tickets the scheduler treats as background,
// as last read: the pool decides in its own steps, where it can't read a
// ticket. A ticket is noted as its agent is started and at each sync, so a
// user taking a ticket out of the background is seen at its next event.
type backgroundTickets struct {
	mu  sync.Mutex
	ids map[ident.TicketID]bool
}

func newBackgroundTickets() *backgroundTickets {
	return &backgroundTickets{ids: map[ident.TicketID]bool{}}
}

// note records t's flag, and reports whether it changed.
func (b *backgroundTickets) note(t *tickets.Ticket) (changed bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ids[t.ID] == t.Background {
		return false
	}
	if t.Background {
		b.ids[t.ID] = true
	} else {
		delete(b.ids, t.ID)
	}
	return true
}

func (b *backgroundTickets) has(id ident.TicketID) bool {
	if id == "" {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ids[id]
}

// forget drops a ticket whose agent has ended.
func (b *backgroundTickets) forget(id ident.TicketID) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.ids, id)
}

// A capped agent keeps its place. Sending it SlotServed while it cannot
// take a slot would only kick the scheduler straight back into this pass.
func (m *Manager) canServeBackground(id ident.AgentID) (ok bool) {
	var until time.Time
	m.slots.do(func(p *pool) {
		a := p.live[id]
		if a == nil {
			ok = true
			return
		}
		until, _ = m.cappedUntil(a.harness)
		if i := p.queuedAt(id); i >= 0 {
			ok = until.IsZero() && !p.ahead(a.pool, id, a.ticket) && p.slotFree(a.pool, id, a.ticket)
			p.queue[i].offered = ok
		}
	})
	m.wakeAt(until)
	return ok
}

// Wait for a turn boundary. The usual park handshake keeps the conversation
// and pending messages, including an answer queued while the plan is full.
func (m *Manager) parkBackground() {
	m.slots.do(func(p *pool) {
		if p.drain != running {
			return
		}
		for id, a := range p.live {
			if !m.background.has(a.ticket) || !p.parkable(a) || p.streams[id] > 0 || p.starting[a.ticket] != nil {
				continue
			}
			_, capped := m.cappedUntil(a.harness)
			if !capped && (p.queuedAt(id) < 0 || p.slotFree(state.PoolNormal, id, a.ticket)) {
				continue
			}
			if p.park(a) {
				p.parking++
				m.starts.Go(func() {
					m.park(m.base, a)
					m.slots.do(func(p *pool) { p.parking-- })
					m.Kick()
				})
			}
		}
	})
}

func (m *Manager) syncPriority(t *tickets.Ticket) {
	if m.background.note(t) {
		m.Kick()
	}
}

// A running turn can take much longer than a slot hand-off. Ask only
// enough turns to yield for the normal work waiting, plus every capped
// turn. The machine never interrupts a tool call or a person's session.
func (m *Manager) backgroundCapacity() (turns []*agent, spare bool) {
	m.slots.do(func(p *pool) {
		spare = p.slotFree(state.PoolNormal, "", "")
		for _, a := range p.live {
			if st := a.status.Load(); st.Turning && !st.Held && m.background.has(a.ticket) {
				turns = append(turns, a)
			}
		}
	})
	return turns, spare
}

func (m *Manager) requestYields(turns []*agent, waiting int) {
	if len(turns) == 0 {
		return
	}
	m.slots.do(func(p *pool) {
		for _, w := range p.queue {
			if m.slotPool(w.pool) == state.PoolNormal && !m.background.has(w.ticket) && !p.held(w) {
				waiting++
			}
		}
		if p.slotFree(state.PoolNormal, "", "") {
			waiting = 0
		}
	})
	var candidates []*agent
	for _, a := range turns {
		if a.status.Load().Yielding {
			waiting--
		} else if _, capped := m.cappedUntil(a.harness); capped {
			a.post(agentfsm.YieldRequested{When: a.now()})
			waiting--
		} else if s := a.session(); s != nil && s.caps.TurnScopedSteer {
			candidates = append(candidates, a)
		}
	}
	for _, a := range candidates {
		if waiting <= 0 {
			break
		}
		a.post(agentfsm.YieldRequested{When: a.now()})
		waiting--
	}
}
