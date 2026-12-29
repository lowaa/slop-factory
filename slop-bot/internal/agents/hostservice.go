package agents

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/ticketfeed"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// The user can take this host out of service. Cordoned, it starts no new
// tickets, and the agents it has carry on. Draining, it starts nothing at
// all: no slot is handed out, so whatever would start a turn waits in the
// slot queue, and each agent is parked ("paused") once it is between turns,
// whatever it waits on. With nothing left running it is drained, and safe
// to switch off.
//
// All of it is the scheduler's: the agents aren't told the host drains, only
// asked to park, so there is one place the state is, and lifting it is one
// step. It is kept in state.db, so a restart comes back to it.

// ErrDrainTimeout is a drain given a timeout that isn't one.
var ErrDrainTimeout = errors.New("agents: a drain's timeout must be more than zero")

// ErrHostDraining refuses what would start a paused agent.
var ErrHostDraining = errors.New("this host is being drained")

// HostReport is the host's state, and who a drain still waits for.
type HostReport struct {
	state.HostService
	// Changed is false for a call that found the host as it asked.
	Changed bool
	// Left are the agents, and the starts, a drain waits for, by ticket;
	// Paused are the agents it doesn't, nothing of theirs running.
	Left   []HostAgent
	Paused []ident.AgentID
}

// Drained reports whether the host is safe to switch off. It stays so while
// a paused agent whose ticket has ended is cleaned up: no process of its
// runs, and a cleanup cut short is done by the next start.
func (r *HostReport) Drained() bool { return !r.DrainedAt.IsZero() }

// HostAgent is one agent a drain waits for.
type HostAgent struct {
	// ID is empty for a ticket whose agent is still being made.
	ID     ident.AgentID
	Ticket ident.TicketID
	Doing  Doing
	// Since is when the turn began, for one in a turn.
	Since time.Time
}

// Doing is what an agent a drain waits for is doing.
type Doing string

// What a drain can wait for.
const (
	DoingStart    Doing = "starting"
	DoingTurn     Doing = "in_turn"
	DoingAttached Doing = "attached"
	DoingEnd      Doing = "ending"
	DoingPause    Doing = "pausing"
	// DoingPersonIn is a person typing in its TUI session, unattached: the
	// session refuses to stop under them.
	DoingPersonIn Doing = "person_in_session"
)

// doing is what a, whose process still runs or may, is doing.
func doing(st *agentStatus) Doing {
	switch {
	case st.Ended || st.Ending || st.Finishing:
		return DoingEnd
	case st.Held:
		return DoingAttached
	case st.Turning:
		return DoingTurn
	case !st.RefusedAt.IsZero():
		return DoingPersonIn
	case st.Resuming || st.State == state.StateStarting:
		return DoingStart
	}
	return DoingPause
}

// Host is the host's state now.
func (m *Manager) Host(ctx context.Context) (*HostReport, error) {
	m.hostMu.Lock()
	defer m.hostMu.Unlock()
	h, err := m.hostService(ctx)
	if err != nil {
		return nil, err
	}
	return m.hostReport(h, false), nil
}

// Cordon has the host start no new tickets. A draining host stays so.
func (m *Manager) Cordon(ctx context.Context, by ident.Principal) (*HostReport, error) {
	return m.changeHost(ctx, by, api.EventHostCordoned, func(h *state.HostService, now time.Time) bool {
		if h.State != state.HostInService {
			return false
		}
		*h = state.HostService{State: state.HostCordoned, Since: now}
		return true
	})
}

// Drain has the host start nothing, and pause each agent at its turn's end;
// turns still running after timeout (none for zero) are cut short. Repeated
// with a timeout, it runs from now.
func (m *Manager) Drain(ctx context.Context, by ident.Principal, timeout time.Duration) (*HostReport, error) {
	if timeout < 0 {
		return nil, ErrDrainTimeout
	}
	return m.changeHost(ctx, by, api.EventHostDraining, func(h *state.HostService, now time.Time) bool {
		draining := h.State == state.HostDraining
		if draining && (timeout == 0 || !h.DrainedAt.IsZero()) {
			return false
		}
		if !draining {
			*h = state.HostService{State: state.HostDraining, Since: now}
		}
		if timeout > 0 {
			h.Deadline = now.Add(timeout)
		}
		return true
	})
}

// Uncordon puts the host back in service. What waited for a paused agent
// queues it for a slot, ahead of new tickets.
func (m *Manager) Uncordon(ctx context.Context, by ident.Principal) (*HostReport, error) {
	r, err := m.changeHost(ctx, by, api.EventHostUncordoned, func(h *state.HostService, _ time.Time) bool {
		was := h.State
		*h = state.HostService{State: state.HostInService}
		return was != state.HostInService
	})
	if err != nil || !r.Changed {
		return r, err
	}
	// Most have a queue place already: a message that came for one, or a turn
	// it was refused, queued it. One whose last delivery a person in its
	// session held up has none.
	for _, id := range m.slots.parkedIDs() {
		m.wakeWaited(ctx, id)
	}
	m.Kick()
	return r, nil
}

// changeHost applies change to the host's state, if it changes anything:
// recorded first, so a restart never forgets what the caller was told, then
// in force from the pool's next step.
func (m *Manager) changeHost(ctx context.Context, by ident.Principal, ev api.EventType, change func(h *state.HostService, now time.Time) bool) (*HostReport, error) {
	if !by.IsUser() {
		return nil, ErrUserOnly
	}
	m.hostMu.Lock()
	defer m.hostMu.Unlock()
	was, err := m.hostService(ctx)
	if err != nil {
		return nil, err
	}
	h := *was
	if !change(&h, m.opts.Clock.Now()) {
		return m.hostReport(was, false), nil
	}
	if err := m.setHost(ctx, &h, ev); err != nil {
		return nil, err
	}
	m.Kick()
	return m.hostReport(&h, true), nil
}

// setHost records h, with its event, and puts it in force. hostMu is held.
func (m *Manager) setHost(ctx context.Context, h *state.HostService, ev api.EventType) error {
	payload, err := json.Marshal(&api.HostPayload{Deadline: h.Deadline})
	if err != nil {
		return err
	}
	if err := m.opts.State.Settings.SetHostService(ctx, h, &state.NewEvent{Type: state.EventType(ev), Payload: payload}); err != nil {
		return err
	}
	m.host = h
	m.slots.setHost(h)
	return nil
}

// loadHost puts the recorded host state in force, before any agent is
// resumed: a drained host resumes none.
func (m *Manager) loadHost(ctx context.Context) error {
	m.hostMu.Lock()
	defer m.hostMu.Unlock()
	h, err := m.hostService(ctx)
	if err != nil {
		return err
	}
	m.host = h
	m.slots.setHost(h)
	return nil
}

// hostService is the host's state: as recorded, until Start has loaded it (a
// call through the socket can come first). hostMu is held.
func (m *Manager) hostService(ctx context.Context) (*state.HostService, error) {
	if m.host != nil {
		return m.host, nil
	}
	return m.opts.State.Settings.HostService(ctx)
}

func (m *Manager) hostReport(h *state.HostService, changed bool) *HostReport {
	r := &HostReport{HostService: *h, Changed: changed}
	if h.State == state.HostDraining {
		r.Left, r.Paused = m.slots.left()
	}
	return r
}

// drainHost is the scheduler's pass while the host drains: agents that can
// be are paused, and once nothing is left the host is drained.
func (m *Manager) drainHost(ctx context.Context) {
	m.wakeAt(m.slots.pauseAgents())
	m.hostMu.Lock()
	defer m.hostMu.Unlock()
	if m.host == nil || m.host.State != state.HostDraining || !m.host.DrainedAt.IsZero() {
		return
	}
	if left, _ := m.slots.left(); len(left) > 0 {
		return
	}
	h := *m.host
	h.DrainedAt = m.opts.Clock.Now()
	if err := m.setHost(ctx, &h, api.EventHostDrained); err != nil && ctx.Err() == nil {
		m.opts.Logger.Warn("agents: recording that the host is drained; tried again later", "err", err)
		m.wakeAt(m.opts.Clock.Now().Add(ticketfeed.RetryFirst))
	}
}

func (s *slotScheduler) setHost(h *state.HostService) { s.do(func(p *pool) { p.host = *h }) }

// hostDraining reports whether the host is being drained, or is drained.
func (s *slotScheduler) hostDraining() (draining bool) {
	s.do(func(p *pool) { draining = p.hostDraining() })
	return draining
}

func (s *slotScheduler) hostCordoned() (cordoned bool) {
	s.do(func(p *pool) { cordoned = p.host.State == state.HostCordoned })
	return cordoned
}

func (p *pool) hostDraining() bool { return p.host.State == state.HostDraining }

// parkedIDs is every parked agent.
func (s *slotScheduler) parkedIDs() (ids []ident.AgentID) {
	s.do(func(p *pool) {
		for id, a := range p.live {
			if p.parked(a) {
				ids = append(ids, id)
			}
		}
	})
	return ids
}

// left is what a drain still waits for: every agent but the parked ones, an
// ended one until its cleanup is over, and every start in flight.
func (s *slotScheduler) left() (left []HostAgent, paused []ident.AgentID) {
	s.do(func(p *pool) {
		counted := map[ident.TicketID]bool{}
		for id, a := range p.agents {
			st := a.status.Load()
			if _, starting := p.starting[a.ticket]; st.Parked && !st.Resuming && !starting {
				paused = append(paused, id)
				continue
			}
			counted[a.ticket] = true
			left = append(left, HostAgent{ID: id, Ticket: a.ticket, Doing: doing(st), Since: st.TurnSince})
		}
		for ticket := range p.starting {
			if !counted[ticket] {
				left = append(left, HostAgent{Ticket: ticket, Doing: DoingStart})
			}
		}
	})
	slices.SortFunc(left, func(a, b HostAgent) int { return strings.Compare(string(a.Ticket), string(b.Ticket)) })
	return left, paused
}

// pauseAgents asks every agent a drain, or its ticket's assignment or move
// off this host, stops and that can be stopped now to park, and reports when to look again
// without being asked to (zero for not at all): at the drain's deadline, or
// to ask again of a session a person was in.
func (s *slotScheduler) pauseAgents() (next time.Time) {
	s.do(func(p *pool) {
		if p.stop != running {
			return
		}
		for _, a := range p.live {
			if !p.paused(a.ticket) {
				continue
			}
			if at := p.pause(a); !at.IsZero() && (next.IsZero() || at.Before(next)) {
				next = at
			}
		}
	})
	return next
}

// pause asks a to park if a drain may stop it now; if it may only later, it
// reports when, and if only once something changes, zero.
func (p *pool) pause(a *agent) (later time.Time) {
	st := a.status.Load()
	_, asked := p.intents[a.id]
	// A start in flight (a resume, still delivering) settles first.
	if asked || p.starting[a.ticket] != nil {
		return time.Time{}
	}
	var from time.Time
	var ev agentfsm.Event = agentfsm.PauseChosen{When: a.now()}
	switch {
	case st.Pausable:
	case st.Cuttable && p.away[a.ticket]:
		// Someone else's work now: it stops at once, not at a turn's end.
		ev = agentfsm.PauseCut{When: a.now()}
	case st.Cuttable && !p.pauseDeadline(a.ticket).IsZero():
		from, ev = p.pauseDeadline(a.ticket), agentfsm.PauseCut{When: a.now()}
	default:
		return time.Time{}
	}
	if again := st.RefusedAt.Add(heldRetry); !st.RefusedAt.IsZero() && again.After(from) {
		from = again
	}
	if p.m.opts.Clock.Now().Before(from) {
		return from
	}
	p.goPark(a, ev)
	return time.Time{}
}

// pauseDeadline is when the turn of ticket's agent is cut short: at the
// drain's deadline or that of its own move, whichever comes first; zero for
// neither.
func (p *pool) pauseDeadline(ticket ident.TicketID) time.Time {
	at := p.host.Deadline
	if d := p.departures[ticket]; d != nil && !d.Deadline.IsZero() && (at.IsZero() || d.Deadline.Before(at)) {
		at = d.Deadline
	}
	return at
}
