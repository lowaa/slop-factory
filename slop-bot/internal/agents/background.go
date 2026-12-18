package agents

import (
	"sync"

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
