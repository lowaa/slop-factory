package agents

import (
	"context"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Past concurrency.max_live, a start that needs a process stops the
// longest-waiting idle agent first: it is parked. A parked agent keeps its
// state (what it waits on), its record and its machine (Lifecycle Parked),
// has no process, and holds no live place; state.db marks it (agent_runs.parked_at), so a restart leaves it
// stopped. Its messages queue as usual, and the first one, or a change to
// its ticket it must hear of, queues it for a slot, to be resumed by
// conversation id when it gets one.

// EventParked is an agent stopped to free a process.
const EventParked = string(api.EventParked)

// EventParkRefused is a park given up: a person is in the agent's TUI
// session.
const EventParkRefused = string(api.EventParkRefused)

// parkGrace is how long a parked agent's harness gets to stop cleanly before
// it is killed. It is between turns, so a clean stop is quick; the bound is
// its own, not the start's, so a slow stop can't eat the time of the start
// it makes room for.
const parkGrace = 10 * time.Second

// admit reports whether a start for ticket ("" for any normal one) may
// take a place in pl now: none of the pool's agents that go first is
// queued for a slot (new work never jumps one), the pool has a free slot,
// and there is a live place, or an agent that can be parked for one
// (victim). The background cap is the caller's to check: it depends on
// the harness the start resolves to.
func (p *pool) admit(pl state.Pool, ticket ident.TicketID) (ok bool, victim *agent) {
	if p.ahead(pl, "", ticket) || !p.slotFree(pl, "", "") {
		return false, nil
	}
	return p.room("", p.m.background.has(ticket))
}

// room reports whether there is a live place for one more process, or an
// agent to park for one, on behalf of head (a queued agent being served, or
// "" for new work). A start counts only until its agent is adopted, so an
// agent being resumed or handed back isn't counted twice. Background work
// (bg) parks only background agents: it runs on spare capacity, and an
// agent parked for it would cost a resume later.
func (p *pool) room(head ident.AgentID, bg bool) (ok bool, victim *agent) {
	live := p.parking
	for _, a := range p.live {
		if !p.parked(a) {
			live++
		}
	}
	for ticket := range p.starting {
		if !p.hasRunner(ticket) {
			live++
		}
	}
	if p.parker.room(live) {
		return true, nil
	}
	// A start parks at most one agent, so past max_live (lowered at run
	// time below what is live) it waits, rather than park one and stay as
	// far over: the live count comes down only as agents end.
	if p.parker.over(live) {
		return false, nil
	}
	victim = p.victim(head, bg)
	return victim != nil, victim
}

// victim is the agent to park for head (a queued agent being served, or ""
// for new work), by the park policy, or nil. Not one a start is in flight
// for (a resume or hand-back still settling), nor one a CLI is streaming
// from.
func (p *pool) victim(head ident.AgentID, bg bool) *agent {
	headAt := -1
	if head != "" {
		headAt = p.queuedAt(head)
	}
	var cands []parkCandidate
	for id, a := range p.live {
		if _, starting := p.starting[a.ticket]; starting || p.streams[id] > 0 || !p.parkable(a) {
			continue
		}
		cand := parkCandidate{a: a, since: a.since(), queuedAt: p.queuedAt(id), background: p.m.background.has(a.ticket)}
		if !bg && cand.background {
			// Even a queued background agent gives way to normal work.
			cand.queuedAt = -1
		}
		if bg && !cand.background {
			continue
		}
		cands = append(cands, cand)
	}
	return p.parker.victim(headAt, cands)
}

// park chooses v to be parked: from this step on it holds no live place,
// and a delivery already past this point finds it parked (takeSlot) and
// queues it for a slot instead. Its queue place, if it has one, is kept.
// Its machine stops it (Manager.park), and may refuse: the policy decides
// on what v last published, the machine on what it is now. It reports
// false, choosing nothing, when v isn't parkable.
func (p *pool) park(v *agent) bool {
	if !p.parkable(v) {
		return false
	}
	p.intents[v.id] = intentPark
	return true
}

// park has v's machine stop it and waits for it to exit, on the goroutine
// of the start it makes room for. It is between turns, so a clean stop
// loses nothing; one that outlives parkGrace is killed. A TUI session a
// person turns out to be in isn't stopped, nor an agent that stopped being
// parkable before its machine had the park: it is live again, and park
// reports false, so the start it was for doesn't go ahead.
//
// The park intent is dropped once the machine has had ParkChosen: from
// there its status (Parking, Parked) says whether it is parked.
func (m *Manager) park(ctx context.Context, v *agent) bool {
	return m.parkBy(ctx, v, agentfsm.ParkChosen{When: v.now()})
}

// parkBy is park, for the event that asks for it.
func (m *Manager) parkBy(ctx context.Context, v *agent, ev agentfsm.Event) bool {
	keep := context.WithoutCancel(ctx)
	err := v.fire(keep, ev)
	if m.parkChosen != nil {
		m.parkChosen(v.id)
	}
	m.slots.answer(v, intentPark)
	st := v.status.Load()
	if err == nil {
		// Its process can exit, and its machine have the park, before this
		// goroutine looks: Parked then, not Parking, and no refusal.
		st, err = v.await(keep, func(st *agentStatus) bool { return !st.Parking })
	}
	if err != nil || !st.Parked {
		// Live again: the next pass may find it parkable, or another.
		m.Kick()
		return false
	}
	return true
}

// goPark parks a, with no start waiting on it, on a goroutine of its own.
// The caller has found a can be, in this step of the pool.
func (p *pool) goPark(a *agent, ev agentfsm.Event) {
	m := p.m
	p.intents[a.id] = intentPark
	p.parking++
	m.starts.Go(func() {
		m.parkBy(m.base, a, ev)
		m.slots.do(func(p *pool) { p.parking-- })
		m.Kick()
	})
}

// adoptParked takes on an agent that was parked when the daemon last
// stopped: it stays stopped, and is resumed when it next has work, as if
// the daemon had never stopped.
func (m *Manager) adoptParked(ctx context.Context, a *state.Agent) {
	ag, err := m.restore(a, nil, nil, agentfsm.Parked)
	if err != nil {
		m.opts.Logger.Error("agents: restoring a parked agent", "agent", a.ID, "err", err)
		return
	}
	if !m.slots.keep(ag, true) {
		m.opts.Logger.Warn("agents: not taking on a parked agent: the daemon is stopping", "agent", a.ID)
		return
	}
	// A message whose queue place was lost (the daemon died between the
	// two writes) still wakes it.
	if pending, err := m.opts.State.Messages.Pending(ctx, state.AgentParty(a.ID)); err == nil && len(pending) > 0 {
		m.wakeParked(a.ID)
	}
}

// wakeParked queues a parked agent for a slot, to be resumed: something came for
// it. It reports whether id is parked.
func (m *Manager) wakeParked(id ident.AgentID) (ok bool) {
	var a *agent
	m.slots.do(func(p *pool) {
		// Queued here, in the step that finds it parked: its machine may not
		// have the park yet, and would take a Wake as nothing.
		if a, ok = p.parkedAgent(id); ok {
			p.enqueue(slotWait{agent: a.id, ticket: a.ticket, pool: a.pool})
		}
	})
	if ok {
		a.post(agentfsm.Wake{When: a.now()})
		m.Kick()
	}
	return ok
}

func (m *Manager) isParked(id ident.AgentID) (ok bool) {
	m.slots.do(func(p *pool) { _, ok = p.parkedAgent(id) })
	return ok
}

// parkedAgent is the live agent id if it is parked.
func (p *pool) parkedAgent(id ident.AgentID) (*agent, bool) {
	a, ok := p.live[id]
	return a, ok && p.parked(a)
}

// unparkWhenServed resumes a parked agent queued for a slot once it is
// its turn: first of its pool in the queue, with a free slot and a live
// place (parking another agent for one if need be). It holds a slot and
// the place while it resumes, like any start.
func (m *Manager) unparkWhenServed(id ident.AgentID) {
	m.slots.do(func(p *pool) { p.unparkWhenServed(id) })
}

// unparkWhenServed serves only an agent its machine has finished parking:
// one still stopping its process is served on a later pass (its park's
// start kicks one as it settles), so one conversation never runs in two
// processes.
func (p *pool) unparkWhenServed(id ident.AgentID) {
	m := p.m
	a, ok := p.parkedAgent(id)
	if !ok || p.stop != running || p.hostDraining() || p.intents[id] == intentPark || !a.status.Load().Parked {
		return
	}
	if _, busy := p.starting[a.ticket]; busy || p.waits(a.pool, id, a.ticket, a.harness) || !p.slotFree(a.pool, "", "") {
		return
	}
	room, victim := p.room(id, m.background.has(a.ticket))
	if !room {
		return
	}
	if victim != nil && !p.park(victim) {
		return // it stopped being parkable: the next pass looks again
	}
	p.goStart(a.ticket, a.pool, admitHeld, func(ctx context.Context) {
		if victim != nil && !m.park(ctx, victim) {
			return // no room after all: it stays parked and queued, served again later
		}
		m.unpark(ctx, a)
	})
}

// dropStray takes out of the slot queue an agent that is neither live
// (running or parked) nor being started: nothing would ever serve it, and
// its pool would wait behind it for good.
func (m *Manager) dropStray(id ident.AgentID) {
	m.slots.do(func(p *pool) {
		i := p.queuedAt(id)
		if i < 0 {
			return
		}
		_, live := p.live[id]
		_, starting := p.starting[p.queue[i].ticket]
		if !live && !starting {
			p.dequeue(id)
		}
	})
}

// unpark resumes a parked agent by conversation id, through its machine.
// What was waiting for it is delivered as it resumes, taking the slot the
// queue kept for it. One that doesn't resume stays Parked, so parked and
// still queued, to be served again; a daemon stopping leaves it parked for
// the next.
func (m *Manager) unpark(ctx context.Context, a *agent) {
	_, _ = a.resumeAndWait(ctx, agentfsm.SlotServed{When: a.now()})
}

// syncParked keeps a parked agent in step with its ticket. A change it must
// be told of (its blockers, new repos) wakes it, and resume's own sync tells
// it; otherwise an open, unblocked ticket's work is started for it.
func (m *Manager) syncParked(ctx context.Context, a *state.Agent, t *tickets.Ticket) {
	r, ok := m.agentOf(a.ID)
	if !ok || !m.isParked(a.ID) {
		return
	}
	if m.slots.parker.mustWake(a, r.status.Load().BlockedTold, t) {
		m.wakeParked(a.ID)
		return
	}
	if t.Status == tickets.StatusOpen && len(t.BlockedBy) == 0 {
		if err := m.advanceTo(ctx, ident.AgentPrincipal(a.ID, a.Ticket), t.ID, tickets.StatusInProgress); err != nil {
			m.opts.Logger.Debug("agents: starting a parked agent's ticket's work", "ticket", t.ID, "err", err)
		}
	}
}
