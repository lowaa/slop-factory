package agents

import "github.com/lowaa/slop-factory/ticketing/ident"

// intent is what the pool has asked of an agent, decided in a step of the
// pool, that the agent's machine hasn't answered yet. The pool can't ask
// the machine from inside its step: the machine runs behind an actor whose
// effects step the pool, so the wait could deadlock. The intent covers the
// round trip instead, and is dropped once the agent publishes the status
// that answers it. Until then, the pool's choices count it as if answered.
type intent int

const (
	// intentClaim is a slot takeSlot took for a delivery: the agent is
	// active until it publishes what came of the delivery, a turn (Active)
	// or the slot given back.
	intentClaim intent = iota + 1
	// intentPark is a park chosen: the agent is parked until its machine
	// has had ParkChosen, and has published Parking or Parked, or refused.
	intentPark
)

// active reports whether a holds a slot: its machine says so, or a
// delivery has just claimed one.
func (p *pool) active(a *agent) bool {
	return a.status.Load().Active || p.intents[a.id] == intentClaim
}

// parkable reports whether a may be parked: its machine says so, and the
// pool has asked nothing of it that its machine hasn't answered. One whose
// delivery has taken a slot is about to begin a turn.
func (p *pool) parkable(a *agent) bool {
	_, asked := p.intents[a.id]
	return a.status.Load().Parkable && !asked
}

// parked reports whether a is parked, or being parked: chosen by the pool,
// or stopping, or stopped, by its machine. It holds no live place, and a
// message for it queues it for a slot, to be resumed. One being resumed
// (Resuming) is no longer parked: it holds its start's place, and a sync
// as it comes up must find it running, though its machine is Parked until
// its Resumed.
func (p *pool) parked(a *agent) bool {
	st := a.status.Load()
	return p.intents[a.id] == intentPark || st.Parking || (st.Parked && !st.Resuming)
}

// running is the live agent id, unless it is parked.
func (p *pool) running(id ident.AgentID) (*agent, bool) {
	a, ok := p.live[id]
	if !ok || p.parked(a) {
		return nil, false
	}
	return a, true
}

// answered drops the intent want for a, once its machine has published the
// status that answers it, reporting whether there was one. Called after the
// publish, in a step of the pool, so no choice sees neither the intent nor
// the answer.
func (p *pool) answered(a *agent, want intent) bool {
	if p.intents[a.id] != want {
		return false
	}
	delete(p.intents, a.id)
	return true
}

// claimed reports whether a delivery has taken a slot for id whose outcome
// its machine hasn't published yet.
func (s *slotScheduler) claimed(id ident.AgentID) (ok bool) {
	s.do(func(p *pool) { ok = p.intents[id] == intentClaim })
	return ok
}

// answer drops a's intent want: its machine has published the answer. It
// reports whether there was one.
func (s *slotScheduler) answer(a *agent, want intent) (had bool) {
	s.do(func(p *pool) { had = p.answered(a, want) })
	return had
}
