package agents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/hosts"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// One ticket can leave a host that stays in service. Its agent is paused as
// a drain pauses every agent (hostservice.go), and once it is, the ticket is
// let go as a drained host's is (movehost.go). The scheduler sees to it, not
// the caller, so neither a closed terminal nor a restart loses a move, or
// leaves an agent paused for nothing: a ticket that can't leave has its agent
// carry on.
//
// A host in service would claim the ticket straight back, so it remembers
// that it let it go, until another host has taken it or the user pins it
// here.

// ErrLeavingHost refuses what would start, or take over, the agent of a
// ticket on its way off this host.
var ErrLeavingHost = errors.New("the ticket is being moved off this host")

// departTimeout bounds a paused agent's ticket leaving: mostly the pushes.
const departTimeout = 15 * time.Minute

// departure is a ticket's, as the pool has it.
type departure struct {
	state.Departure
	// busy is one being seen to on a goroutine of its own.
	busy bool
	// gone is one whose agent here has ended, its claim released.
	gone bool
	// calledOff is one whose ticket the user pinned here meanwhile.
	calledOff bool
}

// startLeaving has req's ticket leave once its agent is paused. Asked again
// of one that is leaving, it takes the new request's word on WIP and the
// timeout.
func (m *Manager) startLeaving(ctx context.Context, req *HostMoveRequest) (*api.MovedOffHost, error) {
	rec, err := m.agentToMove(ctx, req.Ticket, "only a ticket with an agent here moves")
	if err != nil {
		return nil, err
	}
	// No sync, nor a departure already under way, changes it meanwhile.
	unlock, err := m.syncLocks.Lock(ctx, rec.Ticket)
	if err != nil {
		return nil, err
	}
	defer unlock()
	doing := DoingStart
	var since time.Time
	if r, ok := m.agentOf(rec.ID); ok {
		r.handled(ctx)
		st := r.status.Load()
		if st.Finishing || st.Ending || st.Ended {
			return nil, fmt.Errorf("%w: %w: agent %s", ErrNotMovable, ErrAgentFinishing, rec.ID)
		}
		doing, since = doingOf(st), st.TurnSince
	}
	l := &leaving{m: m, rec: rec}
	if l.ticket, err = m.opts.Tickets.Get(ctx, rec.Ticket); err != nil {
		return nil, err
	}
	// What would refuse it later is said before its agent is stopped for it.
	if err := l.mayLeave(ctx); err != nil {
		return nil, err
	}
	// Read before anything can come of it, so a caller following from here
	// misses nothing.
	after, err := m.opts.State.Events.Latest(ctx)
	if err != nil {
		return nil, err
	}
	now := m.opts.Clock.Now()
	d := state.Departure{Agent: rec.ID, WIP: req.WIP, Since: now}
	if req.Timeout > 0 {
		d.Deadline = now.Add(req.Timeout)
	}
	if err := m.opts.State.Settings.SetDeparture(ctx, rec.Ticket, &d); err != nil {
		return nil, err
	}
	m.slots.setDeparture(rec.Ticket, &departure{Departure: d})
	m.Kick()
	return &api.MovedOffHost{
		Agent: string(rec.ID), Needs: l.ticket.Needs, EventsAfter: after,
		Waits: &api.HostAgent{Agent: string(rec.ID), Ticket: string(rec.Ticket), Doing: string(doing), Since: since},
	}, nil
}

// doingOf is doing, for an agent that may be paused already.
func doingOf(st *agentStatus) Doing {
	if st.Parked && !st.Resuming {
		return DoingPause
	}
	return doing(st)
}

// loadDepartures puts the recorded departures in force, before any agent is
// resumed: one that is leaving stays paused.
func (m *Manager) loadDepartures(ctx context.Context) error {
	ds, err := m.opts.State.Settings.Departures(ctx)
	if err != nil {
		return err
	}
	for ticket, d := range ds {
		_, err := m.opts.State.Agents.LiveForTicket(ctx, ticket)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return err
		}
		m.slots.setDeparture(ticket, &departure{Departure: d, gone: err != nil && !d.LeftAt.IsZero()})
	}
	return nil
}

// departReady lets go of each leaving ticket whose agent is paused by now,
// or has ended.
func (m *Manager) departReady() {
	m.slots.do(func(p *pool) {
		if p.stop != running {
			return
		}
		for ticket, d := range p.departures {
			if d.busy || d.gone || !p.departable(ticket, d) {
				continue
			}
			d.busy = true
			m.starts.Go(func() { m.depart(ticket) })
		}
	})
}

// departable reports whether there is something to do about a leaving
// ticket: its agent has nothing running, or is no more, or it is to stay.
func (p *pool) departable(ticket ident.TicketID, d *departure) bool {
	if d.calledOff {
		return true
	}
	if p.starting[ticket] != nil {
		return false
	}
	a, ok := p.agents[d.Agent]
	if !ok {
		return true
	}
	st := a.status.Load()
	_, asked := p.intents[a.id]
	return st.Ended || (st.Parked && !st.Resuming && !st.Ending && !asked)
}

// depart sees a leaving ticket off, or has its agent carry on and says why.
func (m *Manager) depart(ticket ident.TicketID) {
	d, ok := m.slots.departure(ticket)
	if !ok {
		return
	}
	ctx, cancel := withTimeout(m.base, m.opts.Clock, departTimeout)
	defer cancel()
	err := m.letDepart(ctx, ticket, &d)
	switch {
	case err == nil:
		m.slots.departed(ticket)
		// Another host may have taken it already.
		m.syncNow(m.base, ticket)
	case m.base.Err() != nil:
		// The next start sees to it.
	default:
		m.stay(m.base, ticket, &d, err)
	}
	m.Kick()
}

func (m *Manager) letDepart(ctx context.Context, ticket ident.TicketID, d *state.Departure) error {
	if now, ok := m.slots.departureOf(ticket); ok && now.calledOff {
		return m.pinnedHere(ticket)
	}
	rec, err := m.agentToMove(ctx, ticket, "its agent here has ended")
	if err != nil {
		if errors.Is(err, ErrNoLiveAgent) && !d.LeftAt.IsZero() {
			return nil // it left, and a restart came before that was noted
		}
		return err
	}
	_, err = m.movePaused(ctx, rec, &leaving{m: m, departure: d})
	return err
}

// stay gives up on ticket's move: its agent goes on where it was.
func (m *Manager) stay(ctx context.Context, ticket ident.TicketID, d *state.Departure, why error) {
	m.opts.Logger.Info("agents: a ticket stays on this host", "ticket", ticket, "agent", d.Agent, "err", why)
	m.forgetDeparture(ctx, ticket)
	m.notify.event(ctx, string(api.EventStaysOnHost), d.Agent, ticket, &api.StaysOnHostPayload{Why: why.Error()})
	if errors.Is(why, ErrNoLiveAgent) || errors.Is(why, ErrAgentFinishing) {
		return // it finished, which says so itself
	}
	m.notify.tellUser(ctx, d.Agent, fmt.Sprintf("ticket %s wasn't moved off this host, so its agent %s carries on here: %v", ticket, d.Agent, why))
	// Its claim may be released already.
	m.syncNow(ctx, ticket)
	m.wakeWaited(ctx, d.Agent)
}

// wakeWaited queues a parked agent for a slot if messages wait for it.
func (m *Manager) wakeWaited(ctx context.Context, id ident.AgentID) {
	pending, err := m.opts.State.Messages.Pending(ctx, state.AgentParty(id))
	if err != nil {
		m.opts.Logger.Warn("agents: reading what waits for a paused agent", "agent", id, "err", err)
	}
	if err != nil || len(pending) > 0 {
		m.wakeParked(id)
	}
}

// syncDeparture forgets a ticket let go of once that has served its purpose:
// another host has it, the user pins it here, or it has ended. t is nil for
// one that isn't there any more. A pin calls off a move under way too, before
// it has the agent's turn cut short.
func (m *Manager) syncDeparture(ctx context.Context, ticket ident.TicketID, t *tickets.Ticket) {
	d, ok := m.slots.departureOf(ticket)
	if !ok {
		return
	}
	pinned := t != nil && m.pinned(t)
	switch {
	case !d.gone && pinned:
		m.slots.callOff(ticket)
	case d.gone && (pinned || t == nil || t.Status.Terminal() || hosts.Other(t, m.opts.Machine) != ""):
		m.forgetDeparture(ctx, ticket)
	default:
		return
	}
	m.Kick()
}

// pinned reports whether t is pinned to this host.
func (m *Manager) pinned(t *tickets.Ticket) bool {
	return slices.Contains(t.Needs, tickets.HostLabel(m.hostName()))
}

func (m *Manager) pinnedHere(ticket ident.TicketID) error {
	return staysHere("ticket %s is pinned to this host (%s)", ticket, tickets.HostLabel(m.hostName()))
}

func (m *Manager) forgetDeparture(ctx context.Context, ticket ident.TicketID) {
	if err := m.opts.State.Settings.ClearDeparture(ctx, ticket); err != nil {
		m.opts.Logger.Warn("agents: forgetting a ticket's move off this host", "ticket", ticket, "err", err)
	}
	m.slots.do(func(p *pool) { delete(p.departures, ticket) })
}

// LetGo reports whether this host let ticket go for another to work, and so
// doesn't start it itself.
func (m *Manager) LetGo(ticket ident.TicketID) bool {
	d, ok := m.slots.departureOf(ticket)
	return ok && d.gone
}

// Leaving reports whether ticket is on its way off this host.
func (m *Manager) Leaving(ticket ident.TicketID) bool {
	d, ok := m.slots.departureOf(ticket)
	return ok && !d.gone
}

func (s *slotScheduler) setDeparture(ticket ident.TicketID, d *departure) {
	s.do(func(p *pool) {
		if was, ok := p.departures[ticket]; ok {
			d.busy = was.busy
		}
		p.departures[ticket] = d
	})
}

func (s *slotScheduler) callOff(ticket ident.TicketID) {
	s.do(func(p *pool) {
		if d, ok := p.departures[ticket]; ok {
			d.calledOff = true
		}
	})
}

// departed marks ticket's agent ended and its claim released.
func (s *slotScheduler) departed(ticket ident.TicketID) {
	s.do(func(p *pool) {
		if d, ok := p.departures[ticket]; ok {
			d.busy, d.gone = false, true
		}
	})
}

func (s *slotScheduler) departureOf(ticket ident.TicketID) (d departure, ok bool) {
	s.do(func(p *pool) {
		if at, has := p.departures[ticket]; has {
			d, ok = *at, true
		}
	})
	return d, ok
}

// departs reports whether ticket is leaving this host or has left it: either
// way it gets no new agent here.
func (s *slotScheduler) departs(ticket ident.TicketID) bool {
	_, ok := s.departureOf(ticket)
	return ok
}

// goneTickets are those this host let go of.
func (s *slotScheduler) goneTickets() (ids []ident.TicketID) {
	s.do(func(p *pool) {
		for id, d := range p.departures {
			if d.gone {
				ids = append(ids, id)
			}
		}
	})
	return ids
}

func (s *slotScheduler) departure(ticket ident.TicketID) (state.Departure, bool) {
	d, ok := s.departureOf(ticket)
	return d.Departure, ok
}
