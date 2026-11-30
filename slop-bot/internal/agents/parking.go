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
// has no process, and holds no live place; state.db marks it (agents.parked_at), so a restart leaves it
// stopped. Its messages queue as usual, and the first one, or a change to
// its ticket it must hear of, queues it for a slot, to be resumed by
// conversation id when it gets one.

// EventParked is an agent stopped to free a process.
const EventParked = string(api.EventParked)

// EventParkRefused is a park given up: a person is in the agent's TUI
// session.
const EventParkRefused = string(api.EventParkRefused)

// parkedAgent is a live agent with no process, waiting for work.
type parkedAgent struct {
	agent *agent
	// stopped is closed once its process has exited, or the park was given
	// up (kept): a resume waits for it, so one conversation never runs in
	// two processes.
	stopped chan struct{}
	// kept is a park given up: a person is in its TUI session, or it
	// stopped being parkable before its machine had the park. The agent is
	// live again, and nothing is to resume. Set before stopped is closed.
	kept bool
}

// newParked is the entry for an agent that already has no process.
func newParked(a *agent) *parkedAgent {
	p := &parkedAgent{agent: a, stopped: make(chan struct{})}
	close(p.stopped)
	return p
}

// parkGrace is how long a parked agent's harness gets to stop cleanly before
// it is killed. It is between turns, so a clean stop is quick; the bound is
// its own, not the start's, so a slow stop can't eat the time of the start
// it makes room for.
const parkGrace = 10 * time.Second

// admit reports whether a start may take a place in pl now: none of the
// pool's agents is queued for a slot (new work never jumps one), the pool
// has a free slot, and there is a live place, or an agent that can be
// parked for one (victim).
func (p *pool) admit(pl state.Pool) (ok bool, victim *agent) {
	if p.ahead(pl, "") || !p.slotFree(pl, "", "") {
		return false, nil
	}
	return p.room("")
}

// room reports whether there is a live place for one more process, or an
// agent to park for one, on behalf of head (a queued agent being served, or
// "" for new work). A start counts only until its agent is adopted, so an
// agent being resumed or handed back isn't counted twice.
func (p *pool) room(head ident.AgentID) (ok bool, victim *agent) {
	live := len(p.live)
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
	victim = p.victim(head)
	return victim != nil, victim
}

// victim is the agent to park for head (a queued agent being served, or ""
// for new work), by the park policy, or nil. Not one a start is in flight
// for (a resume or hand-back still settling), nor one a CLI is streaming
// from.
func (p *pool) victim(head ident.AgentID) *agent {
	headAt := -1
	if head != "" {
		headAt = p.queuedAt(head)
	}
	var cands []parkCandidate
	for id, a := range p.live {
		if _, starting := p.starting[a.ticket]; starting || p.streams[id] > 0 || !a.parkable() {
			continue
		}
		cands = append(cands, parkCandidate{a: a, since: a.since(), queuedAt: p.queuedAt(id)})
	}
	return p.parker.victim(headAt, cands)
}

// park takes v out of the live agents, so it holds no live place: a
// delivery already past this point finds it parking (takeSlot) and queues
// it for a slot instead. Its queue place, if it has one, is kept. Its
// machine stops it (Manager.park), and may refuse: the policy decides on
// what v last published, the machine on what it is now. It returns nil,
// parking nothing, when v isn't parkable.
func (p *pool) park(v *agent) *parkedAgent {
	if !v.parkable() {
		return nil
	}
	delete(p.live, v.id)
	pa := &parkedAgent{agent: v, stopped: make(chan struct{})}
	p.parked[v.id] = pa
	return pa
}

// park has v's machine stop it and waits for it to exit, on the goroutine
// of the start it makes room for. It is between turns, so a clean stop
// loses nothing; one that outlives parkGrace is killed. A TUI session a
// person turns out to be in isn't stopped, nor an agent that stopped being
// parkable before its machine had the park: it is kept live, and park
// reports false, so the start it was for doesn't go ahead.
func (m *Manager) park(ctx context.Context, v *agent, pa *parkedAgent) bool {
	keep := context.WithoutCancel(ctx)
	if err := v.fire(keep, agentfsm.ParkChosen{When: v.now()}); err != nil || !v.status.Load().Parking {
		m.keepLive(v, pa)
		return false
	}
	if st, err := v.await(keep, func(st *agentStatus) bool { return !st.Parking }); err == nil && st.Parked {
		close(pa.stopped)
		return true
	}
	m.keepLive(v, pa)
	return false
}

// keepLive undoes a park its agent's machine refused or gave up: it is live
// again, holding its place.
func (m *Manager) keepLive(v *agent, pa *parkedAgent) {
	m.slots.do(func(p *pool) {
		if p.parked[v.id] == pa {
			delete(p.parked, v.id)
		}
		if !v.status.Load().Ended {
			p.live[v.id] = v
		}
		pa.kept = true
		close(pa.stopped)
	})
	m.Kick()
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
	if !m.slots.keep(ag, false, true) {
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
	var pa *parkedAgent
	m.slots.do(func(p *pool) {
		// Queued here, in the step that finds it parked: its machine may not
		// have the park yet, and would take a Wake as nothing.
		if pa, ok = p.parked[id]; ok {
			a := pa.agent
			p.enqueue(slotWait{agent: a.id, ticket: a.ticket, pool: a.pool})
		}
	})
	if ok {
		pa.agent.post(agentfsm.Wake{When: pa.agent.now()})
		m.Kick()
	}
	return ok
}

func (m *Manager) isParked(id ident.AgentID) (ok bool) {
	m.slots.do(func(p *pool) { _, ok = p.parked[id] })
	return ok
}

// unparkWhenServed resumes a parked agent queued for a slot once it is
// its turn: first of its pool in the queue, with a free slot and a live
// place (parking another agent for one if need be). It holds a slot and
// the place while it resumes, like any start.
func (m *Manager) unparkWhenServed(id ident.AgentID) {
	m.slots.do(func(p *pool) { p.unparkWhenServed(id) })
}

func (p *pool) unparkWhenServed(id ident.AgentID) {
	m := p.m
	pa, ok := p.parked[id]
	if !ok || p.drain != running {
		return
	}
	a := pa.agent
	if _, busy := p.starting[a.ticket]; busy || p.ahead(a.pool, id) || !p.slotFree(a.pool, "", "") {
		return
	}
	room, victim := p.room(id)
	if !room {
		return
	}
	var parkedVictim *parkedAgent
	if victim != nil {
		if parkedVictim = p.park(victim); parkedVictim == nil {
			return // it stopped being parkable: the next pass looks again
		}
	}
	delete(p.parked, id)
	p.goStart(a.ticket, a.pool, false, func(ctx context.Context) {
		if victim != nil && !m.park(ctx, victim, parkedVictim) {
			m.repark(pa) // no room after all: served again later
			return
		}
		// Its own park, if still stopping its process: one conversation
		// never runs in two.
		select {
		case <-pa.stopped:
		case <-ctx.Done():
			m.repark(pa)
			return
		}
		if pa.kept {
			return // it never stopped: it is live, and delivers as any live agent
		}
		m.unpark(ctx, pa)
	})
}

// repark puts pa back among the parked, still queued: a resume that
// couldn't go ahead is tried again when the queue is next served, rather
// than lost.
func (m *Manager) repark(pa *parkedAgent) {
	m.slots.do(func(p *pool) {
		if p.drain == running {
			p.parked[pa.agent.id] = pa
		}
	})
}

// dropStray takes out of the slot queue an agent that is neither running,
// parked nor being started: nothing would ever serve it, and its pool would
// wait behind it for good.
func (m *Manager) dropStray(id ident.AgentID) {
	m.slots.do(func(p *pool) {
		i := p.queuedAt(id)
		if i < 0 {
			return
		}
		_, running := p.live[id]
		_, parked := p.parked[id]
		_, starting := p.starting[p.queue[i].ticket]
		if !running && !parked && !starting {
			p.dequeue(id)
		}
	})
}

// unpark resumes a parked agent by conversation id, through its machine.
// What was waiting for it is delivered as it resumes, taking the slot the
// queue kept for it. One that didn't resume, and wasn't given up on, stays
// parked, to try again; a daemon stopping leaves it parked for the next.
func (m *Manager) unpark(ctx context.Context, pa *parkedAgent) {
	a := pa.agent
	st, err := a.resumeAndWait(ctx, agentfsm.SlotServed{When: a.now()})
	if err == nil && (st.ConvUp || st.Ended) {
		return
	}
	if m.base.Err() != nil {
		// Behind a SlotServed's unmark the outbox may still owe: in order,
		// or the unmark landing after would say unparked.
		a.hand(a.owedBy(agentfsm.MarkParked{Parked: true})[0])
	}
	m.repark(pa)
}

func (m *Manager) setParked(ctx context.Context, id ident.AgentID, parked bool) {
	if err := m.opts.State.Agents.SetParked(ctx, id, parked); err != nil {
		m.opts.Logger.Warn("agents: recording whether an agent is parked", "agent", id, "parked", parked, "err", err)
	}
}

// syncParked keeps a parked agent in step with its ticket. A change it must
// be told of (its blockers, new repos) wakes it, and resume's own sync tells
// it; otherwise an open, unblocked ticket's work is started for it.
func (m *Manager) syncParked(ctx context.Context, a *state.Agent, t *tickets.Ticket) {
	if !m.isParked(a.ID) {
		return
	}
	if m.slots.parker.mustWake(a, t) {
		m.wakeParked(a.ID)
		return
	}
	if t.Status == tickets.StatusOpen && len(t.BlockedBy) == 0 {
		if err := m.advanceTo(ctx, ident.AgentPrincipal(a.ID, a.Ticket), t.ID, tickets.StatusInProgress); err != nil {
			m.opts.Logger.Debug("agents: starting a parked agent's ticket's work", "ticket", t.ID, "err", err)
		}
	}
}
