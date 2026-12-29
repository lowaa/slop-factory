package agents

import (
	"context"
	"errors"
	"fmt"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// A ticket that isn't assigned to slop-bot's user any more (unassigned, or
// given to someone else) is someone else's work: its agent is stopped where
// it is, as a drain of the host stops every agent (hostservice.go), and
// nothing gives it a slot again until the ticket is the user's once more.
// It isn't ended: its worktrees, branch and conversation stay, so assigning
// it back carries on from where it was. Each host stops the agents it runs,
// so with several sharing a ticket server, whichever has the agent stops
// it.
//
// The ticket is the record: the pool's set is rebuilt from it at a start
// (resumeTickets), and kept in step by each sync.

// ErrNotAssigned refuses what would start the agent of a ticket that isn't
// the user's.
var ErrNotAssigned = errors.New("the ticket isn't assigned to slop-bot's user")

// assignedNote is what an agent is told when its ticket is the user's again.
const assignedNote = "Your ticket was taken off your user for a while, and slop-bot stopped you. " +
	"It is assigned to them again, so carry on, but read the ticket first (`slop-bot ticket show %s`): " +
	"its description, comments or blockers may have changed meanwhile."

// lostAssignment reports whether t isn't assigned to slop-bot's user.
func (m *Manager) lostAssignment(t *tickets.Ticket) bool {
	return m.opts.User != "" && t.AssigneeID != m.opts.User
}

// syncAssignment stops a's agent while its ticket t isn't the user's, and
// lets it go on when it is again. It reports whether the agent stays
// stopped, which leaves the rest of the sync for when it doesn't.
func (m *Manager) syncAssignment(ctx context.Context, a *state.Agent, t *tickets.Ticket) bool {
	away := m.lostAssignment(t)
	if !m.slots.setUnassigned(t.ID, away) {
		return away
	}
	if away {
		m.opts.Logger.Info("agents: stopping the agent of a ticket no longer assigned to the user", "agent", a.ID, "ticket", t.ID, "assignee", t.AssigneeID)
		// A go-ahead the user gave was for the work as theirs.
		m.revokeMerge(ctx, t.ID)
		m.notify.event(ctx, EventUnassigned, a.ID, t.ID, &api.AssignmentPayload{Assignee: string(t.AssigneeID)})
		m.Kick()
		return true
	}
	m.opts.Logger.Info("agents: a stopped agent's ticket is assigned to the user again", "agent", a.ID, "ticket", t.ID)
	m.notify.event(ctx, EventReassigned, a.ID, t.ID, &api.AssignmentPayload{Assignee: string(t.AssigneeID)})
	if m.enqueueTicketNotice(ctx, a.ID, fmt.Sprintf(assignedNote, t.ID)) {
		m.notifyMessage(ctx, a.ID, a.Ticket, state.UserParty, false)
	}
	m.Kick()
	return false
}

// pausedError says why a parked agent isn't resumed for a person, if it
// isn't: its host drains, or its ticket isn't the user's, or is leaving.
func (m *Manager) pausedError(id ident.AgentID) error {
	a, ok := m.agentOf(id)
	switch {
	case !ok || !m.isParked(id):
		return nil
	case m.slots.hostDraining():
		return fmt.Errorf("%w: %w, and agent %s is paused until it is back in service (slop-bot uncordon)", ErrNoLiveAgent, ErrHostDraining, id)
	case m.slots.unassigned(a.ticket):
		return fmt.Errorf("%w: %w, so agent %s is stopped: assign ticket %s to them again to carry on", ErrNoLiveAgent, ErrNotAssigned, id, a.ticket)
	case m.Leaving(a.ticket):
		return fmt.Errorf("%w: %w, so agent %s is paused", ErrNoLiveAgent, ErrLeavingHost, id)
	}
	return nil
}

// setUnassigned marks ticket's agent stopped (away) or not, reporting
// whether that changed anything.
func (s *slotScheduler) setUnassigned(ticket ident.TicketID, away bool) (changed bool) {
	s.do(func(p *pool) {
		if p.away[ticket] == away {
			return
		}
		changed = true
		if away {
			p.away[ticket] = true
			return
		}
		delete(p.away, ticket)
	})
	return changed
}

// unassigned reports whether ticket's agent is stopped for its assignment.
func (s *slotScheduler) unassigned(ticket ident.TicketID) (away bool) {
	s.do(func(p *pool) { away = p.away[ticket] })
	return away
}

// paused reports whether ticket's agent may be given no slot: its host
// drains, or the ticket isn't the user's, or is leaving this host.
func (s *slotScheduler) paused(ticket ident.TicketID) (paused bool) {
	s.do(func(p *pool) { paused = p.paused(ticket) })
	return paused
}

func (p *pool) paused(ticket ident.TicketID) bool {
	return p.hostDraining() || p.away[ticket] || p.departures[ticket] != nil
}
