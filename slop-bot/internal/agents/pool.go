package agents

import (
	"context"
	"sync"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// slotScheduler is the single owner of the pool: the agents, the slot
// queue, the claims and parks the machines haven't answered yet, the starts
// in flight and the recoveries waiting on them, the attached CLIs' streams,
// and whether the manager is stopping.
// They live on its goroutine, and every caller (the scheduler, an agent, a
// start, an API call) asks it to check and act in one request, so no check
// can go stale before its act: two takers can't both claim the last slot,
// and nothing starts once the stop has begun.
//
// A request's work must be quick and must not ask the slotScheduler for
// anything itself: it runs on the one goroutine every other request waits
// on. Starts, parks and deliveries run off it.
type slotScheduler struct {
	reqs chan func(*pool)
	// quit ends the loop; done is closed once it has, and a request made
	// after that is refused (do reports false).
	quit chan struct{}
	done chan struct{}
	// The loop starts with Manager.Start, so a Manager that is made but
	// never started (an earlier component failed) leaves no goroutine.
	pool    *pool
	startMu sync.Mutex
	started bool
	closed  bool
	// parker is the park policy. It holds nothing that changes, so it is
	// asked off the loop too.
	parker *parker
}

// pool is the slotScheduler's state. Only its goroutine touches it.
type pool struct {
	m *Manager
	// agents are every agent whose actor runs, live, parked, dead or ended
	// and still settling; live those that hold a live place, or are parked:
	// running, stopped only for the moment (attached, being recovered or
	// resumed), or stopped to free a process (see parked). A parked one
	// holds no place: the running are the live that aren't parked.
	agents map[ident.AgentID]*agent
	live   map[ident.AgentID]*agent
	// queue are idle agents with a message to deliver and no free slot,
	// live or parked, in the order they started waiting: an answered agent
	// goes ahead of new work. state.db's queue keeps the same order, so a
	// restart serves it unchanged (slotqueue.go).
	queue []slotWait
	// A park without a replacement start still occupies a live place
	// until the process has actually exited or refused the park.
	parking int
	// intents are what the pool has asked of an agent that its machine
	// hasn't published yet: a slot a delivery took (claim), or a park
	// chosen (park). Each is dropped once the agent publishes what
	// answers it, so between them the intent and the published status
	// always say where the agent is. The machine decides; an intent only
	// covers the round trip a pool step can't wait for (intents.go).
	intents map[ident.AgentID]intent
	// starting are tickets whose agent is being started or resumed off the
	// scheduler goroutine: each holds a slot and a live place in its pool
	// until its start settles, so starts in flight can't overfill a pool.
	starting map[ident.TicketID]*startPlace
	// recoverAfter are agents whose harness died while a start for their
	// ticket was still in flight (a resume, still delivering): each is
	// recovered once that start settles, rather than lost.
	recoverAfter map[ident.TicketID]*agent
	// streams counts the attached CLIs' open streams per agent.
	streams map[ident.AgentID]int
	// guardTold is when the user was last told the loop guard stopped a
	// pair, so a refused retry doesn't tell them again within the window.
	guardTold map[string]time.Time
	stop      stopPhase
	// host is whether the user has cordoned or drained the host
	// (hostservice.go).
	host state.HostService
	// away are the tickets no longer assigned to slop-bot's user, whose
	// agents are stopped as a drain stops them (unassigned.go).
	away map[ident.TicketID]bool
	// departures are the tickets leaving this host for another, whose agents
	// are stopped as a drain stops them, and those that have (departure.go).
	departures map[ident.TicketID]*departure
	// writer records the queue's changes in state.db; pending are those
	// the request being run has made, which it waits for (do).
	writer  *queueWriter
	pending []<-chan struct{}
	// parker is the park policy the pool's choices follow.
	parker *parker
}

// startPlace is one ticket's start in flight.
type startPlace struct {
	pool state.Pool
	// settled is closed when the start settles: a start on the caller's
	// goroutine waits on it for its turn.
	settled chan struct{}
}

// stopPhase is how far the manager's Stop has got.
type stopPhase int

const (
	// running: nothing is being stopped.
	running stopPhase = iota
	// stopping: Stop has begun. No start or turn begins; a turn's end
	// starts nothing new, and an agent wanting a slot keeps its queue place
	// for the next start.
	stopping
	// fenced: the stop has taken its final look at the agents, so a
	// start still in flight may not adopt one (see adopt).
	fenced
)

func newSlotScheduler(m *Manager) *slotScheduler {
	pk := &parker{maxLive: func() int { return m.concurrency().MaxLive }}
	s := &slotScheduler{reqs: make(chan func(*pool)), quit: make(chan struct{}), done: make(chan struct{}), parker: pk}
	p := &pool{
		m:            m,
		agents:       map[ident.AgentID]*agent{},
		live:         map[ident.AgentID]*agent{},
		intents:      map[ident.AgentID]intent{},
		starting:     map[ident.TicketID]*startPlace{},
		recoverAfter: map[ident.TicketID]*agent{},
		streams:      map[ident.AgentID]int{},
		guardTold:    map[string]time.Time{},
		away:         map[ident.TicketID]bool{},
		departures:   map[ident.TicketID]*departure{},
		parker:       pk,
	}
	s.pool = p
	return s
}

// start runs the loop, once (Manager.Start does), unless the
// slotScheduler has been closed.
func (s *slotScheduler) start() {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	if s.closed || s.started {
		return
	}
	s.started = true
	s.pool.writer = newQueueWriter(s.pool.m.opts.Clock)
	go s.run(s.pool)
}

// running reports whether the loop has started and not been closed: a
// request before Start (the daemon's status route can come first) or after
// close is refused.
func (s *slotScheduler) running() bool {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	return s.started && !s.closed
}

func (s *slotScheduler) run(p *pool) {
	defer close(s.done)
	for {
		select {
		case f := <-s.reqs:
			f(p)
		case <-s.quit:
			return
		}
	}
}

// close ends the loop. Requests made after it are refused.
func (s *slotScheduler) close() {
	s.startMu.Lock()
	started := s.started
	if !s.closed {
		s.closed = true
		if started {
			close(s.quit)
		} else {
			close(s.done)
		}
	}
	s.startMu.Unlock()
	<-s.done
	if started {
		// What the last requests queued is written before close returns.
		s.pool.writer.close()
	}
}

// do runs f on the slotScheduler's goroutine and waits for it, reporting
// false, without running it, once the loop has ended.
func (s *slotScheduler) do(f func(p *pool)) bool {
	if !s.running() {
		return false
	}
	ran := make(chan []<-chan struct{}, 1)
	select {
	case s.reqs <- func(p *pool) {
		f(p)
		writes := p.pending
		p.pending = nil
		ran <- writes
	}:
	case <-s.done:
		return false
	}
	// Its state.db writes, off the loop: the caller sees state.db as the
	// request left it, and no other request waits on them.
	for _, written := range <-ran {
		<-written
	}
	return true
}

// RetentionHolds includes workers whose final state has already committed.
// Their actors can still be archiving transcripts and flushing events.
func (m *Manager) RetentionHolds() (ids []string) {
	m.slots.do(func(p *pool) {
		for _, a := range p.agents {
			ids = append(ids, string(a.ticket))
		}
		for id := range p.starting {
			ids = append(ids, string(id))
		}
	})
	return ids
}

// runner is the running agent id: live and not parked.
func (s *slotScheduler) runner(id ident.AgentID) (a *agent, ok bool) {
	s.do(func(p *pool) { a, ok = p.running(id) })
	return a, ok
}

// agentOf is agent id, whatever it is doing, while its actor runs.
func (s *slotScheduler) agentOf(id ident.AgentID) (a *agent, ok bool) {
	s.do(func(p *pool) { a, ok = p.agents[id] })
	return a, ok
}

// adopt takes a on as live, with a conversation, and starts its actor if
// it isn't running, unless the stop is fenced (see launch).
func (s *slotScheduler) adopt(a *agent) (adopted bool) {
	s.do(func(p *pool) {
		// An agent that has ended takes no live place: a resume that lands
		// after its end has what it brought up stopped.
		if a.status.Load().Ended {
			return
		}
		adopted = p.launch(a)
	})
	return adopted
}

// keep takes a on with no conversation (an agent attached, parked or dead
// when the daemon started, or restored to be recovered) and starts its
// actor, unless the stop is fenced (see launch). A live one is among the
// live, a parked one too: its machine's Parked says it holds no place.
func (s *slotScheduler) keep(a *agent, live bool) (kept bool) {
	s.do(func(p *pool) {
		if live {
			kept = p.launch(a)
		} else {
			kept = p.launchDead(a)
		}
	})
	return kept
}

// launch takes a on and starts its actor, in one step of the pool: every
// actor starts here, so the stop's fence, which takes its final look at
// the agents in a step of its own, sees each one started before it (and
// shuts it down), and none starts after it: launch refuses once it is up,
// starting nothing. One taken on while the stop is under way is told so,
// as the others were.
func (p *pool) launch(a *agent) bool {
	if !p.launchDead(a) {
		return false
	}
	p.live[a.id] = a
	return true
}

// launchDead is launch for an agent that holds no live place: one whose
// harness died, to be recovered.
func (p *pool) launchDead(a *agent) bool {
	if p.stop == fenced {
		return false
	}
	if p.stop == stopping {
		a.post(agentfsm.StopBegun{When: a.now()})
	}
	p.agents[a.id] = a
	a.run()
	return true
}

// forget drops a gone agent's live place, what the pool asked of it, and
// its queue place, so it can't hold up its pool.
func (s *slotScheduler) forget(id ident.AgentID) {
	s.do(func(p *pool) {
		delete(p.live, id)
		delete(p.intents, id)
		p.dequeue(id)
	})
}

// drop forgets a, whose actor has gone.
func (s *slotScheduler) drop(a *agent) {
	s.do(func(p *pool) {
		if p.agents[a.id] == a {
			delete(p.agents, a.id)
		}
		if p.live[a.id] == a {
			delete(p.live, a.id)
			delete(p.intents, a.id)
		}
	})
}

// beginStop moves the manager to stopping and tells every agent, so a turn
// that ends from here on starts nothing new. It reports false when a stop
// had already begun.
func (s *slotScheduler) beginStop() (began bool) {
	s.do(func(p *pool) {
		if p.stop != running {
			return
		}
		p.stop, began = stopping, true
		for _, a := range p.agents {
			a.post(agentfsm.StopBegun{When: a.now()})
		}
	})
	return began
}

// fence is the stop's final look at the agents: from here on, adopt
// refuses.
func (s *slotScheduler) fence() (agents []*agent) {
	s.do(func(p *pool) {
		p.stop = fenced
		for _, a := range p.agents {
			agents = append(agents, a)
		}
	})
	return agents
}

// stopping reports whether Stop has begun. A loop that has ended is.
func (s *slotScheduler) stopping() bool {
	d := true
	s.do(func(p *pool) { d = p.stop != running })
	return d
}

// goStart runs start on its own goroutine, holding a place for ticket's
// agent in pool until it returns (see pool.goStart).
func (s *slotScheduler) goStart(ticket ident.TicketID, pl state.Pool, admit admission, start func(context.Context)) (ok bool) {
	s.do(func(p *pool) { ok = p.goStart(ticket, pl, admit, start) })
	return ok
}

// goRecover recovers a, whose harness died, on its own goroutine: now, or
// once a start in flight for its ticket settles. A daemon stopping leaves
// it to the next start.
func (s *slotScheduler) goRecover(a *agent) {
	s.do(func(p *pool) {
		m := p.m
		if p.goStart(a.ticket, a.pool, admitHeld, func(ctx context.Context) { m.recover(ctx, a.id) }) || p.stop != running {
			return
		}
		p.recoverAfter[a.ticket] = a
	})
}

// settled gives back ticket's start place, and starts the recovery that
// waited for it.
func (s *slotScheduler) settled(ticket ident.TicketID) {
	s.do(func(p *pool) {
		if place, ok := p.starting[ticket]; ok {
			delete(p.starting, ticket)
			close(place.settled)
		}
		if r, ok := p.recoverAfter[ticket]; ok {
			m := p.m
			delete(p.recoverAfter, ticket)
			p.goStart(ticket, r.pool, admitHeld, func(ctx context.Context) { m.recover(ctx, r.id) })
		}
	})
}

// claim takes ticket's start place for a start on the caller's goroutine,
// counting it among the starts Stop waits for. When the place is taken it
// returns the channel closed when that start settles; a stop under way
// refuses it.
func (s *slotScheduler) claim(ticket ident.TicketID, pl state.Pool) (inFlight <-chan struct{}, err error) {
	err = errStoppingStart
	s.do(func(p *pool) {
		if p.stop != running {
			return
		}
		err = nil
		if place, busy := p.starting[ticket]; busy {
			inFlight = place.settled
			return
		}
		p.holdStart(ticket, pl)
		p.m.starts.Add(1)
	})
	return inFlight, err
}

func (s *slotScheduler) isStarting(ticket ident.TicketID) (ok bool) {
	s.do(func(p *pool) { _, ok = p.starting[ticket] })
	return ok
}

// admits reports whether new work for ticket ("" for any normal ticket)
// may start in pl now (see admit).
func (s *slotScheduler) admits(pl state.Pool, ticket ident.TicketID) (ok bool) {
	s.do(func(p *pool) { ok, _ = p.admit(pl, ticket) })
	return ok
}

// waiting is the slot queue's agents, in order; none while stopping.
func (s *slotScheduler) waiting() (ids []ident.AgentID) {
	s.do(func(p *pool) {
		if p.stop != running {
			return
		}
		for _, w := range p.queue {
			ids = append(ids, w.agent)
		}
	})
	return ids
}

// liveIDs is every live agent, running or parked.
func (s *slotScheduler) liveIDs() (ids []ident.AgentID) {
	s.do(func(p *pool) {
		for id := range p.live {
			ids = append(ids, id)
		}
	})
	return ids
}

// takeSlot claims a slot for an idle agent about to take a turn, in one
// step, so two takers can't both claim the last slot. Agents queued for a
// slot are served in order, ahead of new work: one that isn't at the front
// waits even when a slot is free, and joins the queue. So does one being
// parked, which is resumed for its turn.
//
// A stop under way starts no turn: the stop would wait for it, and past
// its deadline kill it with its messages marked delivered. During a daemon
// stop the agent keeps a queue place (state.db's), for the next start.
//
// It also reports whether the slot is one the agent carried from a
// hand-back. A carried slot is spent only by a take: one being parked
// keeps it.
func (s *slotScheduler) takeSlot(a *agent) (took, carried bool) {
	s.do(func(p *pool) {
		w := slotWait{agent: a.id, ticket: a.ticket, pool: a.pool}
		st := a.status.Load()
		// One being parked is stopping too, but is queued below: its queue
		// place is what resumes it for the message.
		if p.stop != running || st.Stopping || st.Ending {
			if p.stop != running {
				p.enqueue(w)
			}
			return
		}
		// Nor does a host being drained, or a ticket that isn't the user's or
		// is leaving: the turn waits until none of that is so.
		if p.paused(a.ticket) {
			p.enqueue(w)
			return
		}
		// An agent handed back from an attach brings the slot it held. One the
		// pool has chosen to park is queued, whatever its machine has heard
		// yet: its queue place is what resumes it for the message.
		held := st.HoldsSlot
		if p.parked(a) || !p.deliveryReady(a, held) {
			p.enqueue(w)
			return
		}
		// Counted as active from now, so a second taker sees the slot gone
		// before the machine has the delivery's outcome.
		p.intents[a.id] = intentClaim
		p.dequeue(a.id)
		took, carried = true, held
	})
	return took, carried
}

// enqueue queues a for a slot, in state.db too, to be served (or resumed)
// in its turn.
func (s *slotScheduler) enqueue(a *agent) {
	s.do(func(p *pool) { p.enqueue(slotWait{agent: a.id, ticket: a.ticket, pool: a.pool}) })
}

// dequeue takes an agent out of the slot queue: one with nothing left to
// deliver, or being attached, mustn't hold up its pool.
func (s *slotScheduler) dequeue(id ident.AgentID) { s.do(func(p *pool) { p.dequeue(id) }) }

// loadQueue sets the slot queue a restart serves, in order.
func (s *slotScheduler) loadQueue(ws []slotWait) {
	s.do(func(p *pool) { p.queue = append(p.queue, ws...) })
}

// streamOpen counts an attached CLI's stream as open until the returned
// func is called.
func (s *slotScheduler) streamOpen(id ident.AgentID) func() {
	s.do(func(p *pool) { p.streams[id]++ })
	return func() {
		s.do(func(p *pool) {
			if p.streams[id]--; p.streams[id] <= 0 {
				delete(p.streams, id)
			}
		})
	}
}

func (s *slotScheduler) streaming(id ident.AgentID) (open bool) {
	s.do(func(p *pool) { open = p.streams[id] > 0 })
	return open
}

// toldOfGuard reports whether the user should hear that the loop guard
// stopped key's pair now, at most once per window, and notes it if so.
func (s *slotScheduler) toldOfGuard(key string, now time.Time, window time.Duration) (notify bool) {
	s.do(func(p *pool) {
		last, told := p.guardTold[key]
		if notify = !told || now.Sub(last) >= window; notify {
			p.guardTold[key] = now
		}
	})
	return notify
}

// usage is every pool's agents in a turn, counted as slotFree counts them.
func (s *slotScheduler) usage(out []PoolUsage) {
	s.do(func(p *pool) {
		for _, a := range p.live {
			if !p.active(a) {
				continue
			}
			for i := range out {
				if out[i].Pool == p.m.slotPool(a.pool) {
					out[i].Active++
				}
			}
		}
	})
}

// goStart runs start on its own goroutine, holding a place for ticket's
// agent in pl until it returns, with a context Stop cancels and
// startTimeout bounds. For new work it first checks the pool has room
// (see admit), and reports false, starting nothing, when it hasn't, or
// when the manager is stopping.
func (p *pool) goStart(ticket ident.TicketID, pl state.Pool, admit admission, start func(context.Context)) bool {
	m := p.m
	if p.stop != running || !p.hostAdmits(admit) {
		return false
	}
	if _, busy := p.starting[ticket]; busy {
		return false
	}
	if admit != admitHeld {
		ok, victim := p.admit(pl, ticket)
		if !ok {
			return false
		}
		if victim != nil {
			// Parked first, on this start's goroutine, so the live
			// processes never exceed max_live.
			if !p.park(victim) {
				return false // it stopped being parkable: the next pass looks again
			}
			then := start
			start = func(ctx context.Context) {
				// No room after all: the ticket is still eligible, and the
				// next pass tries again.
				if m.park(ctx, victim) {
					then(ctx)
				}
			}
		}
	}
	p.holdStart(ticket, pl)
	m.starts.Go(func() {
		defer m.settled(ticket)
		ctx, cancel := m.startContext()
		defer cancel()
		start(ctx)
	})
	return true
}

// admission is what a start is of, which decides what may refuse it.
type admission int

const (
	// admitHeld is a start of an agent the host has already: a recovery, a
	// restart's resume, an unpark. Its place isn't the pool's to refuse.
	admitHeld admission = iota
	// admitNew is a ticket's first agent.
	admitNew
	// admitSuccessor is the next agent of a ticket moved to another harness:
	// new work to the pool, but work the host already had, so a cordon lets
	// it start.
	admitSuccessor
)

// hostAdmits reports whether the host, cordoned or draining, lets such a
// start go ahead. Checked in the step that takes the start's place, so
// nothing starts once the user has been told nothing will.
func (p *pool) hostAdmits(admit admission) bool {
	switch p.host.State {
	case state.HostCordoned:
		return admit != admitNew
	case state.HostDraining:
		return admit == admitHeld
	}
	return true
}

// holdStart takes ticket's start place, in pl; settled gives it back.
func (p *pool) holdStart(ticket ident.TicketID, pl state.Pool) {
	p.starting[ticket] = &startPlace{pool: pl, settled: make(chan struct{})}
}

// slotFree reports whether pl has room for one more agent in a turn, not
// counting except (an agent asking for a slot for itself), nor the start
// of exceptTicket (that agent's own resume, which holds a slot until it
// settles). An agent being started holds a slot, one with its start: it can
// be in its turn before that settles.
func (p *pool) slotFree(pl state.Pool, except ident.AgentID, exceptTicket ident.TicketID) bool {
	m := p.m
	pl = m.slotPool(pl)
	limit := m.poolLimit(pl)
	holders := map[ident.TicketID]bool{}
	for ticket, place := range p.starting {
		if m.slotPool(place.pool) == pl && (exceptTicket == "" || ticket != exceptTicket) {
			holders[ticket] = true
		}
	}
	for id, a := range p.live {
		if id != except && m.slotPool(a.pool) == pl && p.active(a) {
			holders[a.ticket] = true
		}
	}
	return len(holders) < limit
}

func (p *pool) hasRunner(ticket ident.TicketID) bool {
	for _, a := range p.live {
		if a.ticket == ticket && !p.parked(a) {
			return true
		}
	}
	return false
}

// startSettled is closed once ticket's start in flight settles; nil when
// none is.
func (s *slotScheduler) startSettled(ticket ident.TicketID) (settled <-chan struct{}) {
	s.do(func(p *pool) {
		if place, ok := p.starting[ticket]; ok {
			settled = place.settled
		}
	})
	return settled
}
