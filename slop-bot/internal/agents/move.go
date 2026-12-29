package agents

import (
	"context"
	"errors"
	"fmt"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/agentspec"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Move errors.
var (
	// ErrHarnessHeld is a move to a harness at its plan limit: the agent
	// would only wait there.
	ErrHarnessHeld = errors.New("agents: the harness is at its plan limit")
	// ErrNotMovable is a move of an agent in no state to be moved: a
	// person has it, it is finishing, or it is already being moved.
	ErrNotMovable = errors.New("agents: the agent can't be moved now")
	// ErrAgentFinishing is why an agent is not movable while it is on its
	// way out; callers treat that refusal as an expected wait.
	ErrAgentFinishing = errors.New("agents: the agent is finishing")
	// ErrSameSpec is a move to the harness, model and effort the agent
	// already runs.
	ErrSameSpec = errors.New("agents: nothing to move")
)

// moveNotice is what an agent moved mid-turn reads, if its harness takes a
// message during a turn: its worktree is kept, but a commit says what the
// work was, which uncommitted changes don't.
const moveNotice = "slop-bot is moving your ticket to another harness, where a new agent carries on from your " +
	"worktrees. Commit your work in progress to your branch now (a WIP commit; don't push), then end your turn."

// MoveRequest is `slop-bot ticket move`, or an automatic move off a held
// harness.
type MoveRequest struct {
	Ticket ident.TicketID
	// Browser handovers apply only to the run and ticket the user saw.
	IfAgent   ident.AgentID
	IfVersion *string
	// Spec is what the ticket moves to: a harness, and a model and effort
	// that, blank, resolve as any ticket's do on that harness.
	Spec tickets.AgentSpec
	// Why is said in the event: who or what moved it.
	Why string
}

// Moved is a move under way: the agent stopping, and the spec its
// successor starts with.
type Moved struct {
	Agent ident.AgentID
	From  string
	To    tickets.AgentSpec
}

// Move moves a started ticket to another harness, for the user: its agent
// stops (a turn under way gets agents.move_grace to end, told to commit its
// work first where its harness can be told mid-turn), its worktrees are
// kept, and the scheduler starts the next agent on the new harness, briefed
// with a handover (movebrief.go). It returns once the stop is asked for.
func (m *Manager) Move(ctx context.Context, p ident.Principal, req *MoveRequest) (*Moved, error) {
	if !p.IsUser() {
		return nil, ErrUserOnly
	}
	return m.move(ctx, req, "")
}

func (m *Manager) move(ctx context.Context, req *MoveRequest, automatic ident.AgentID) (*Moved, error) {
	a, err := m.agentToMove(ctx, req.Ticket,
		fmt.Sprintf("`slop-bot ticket set %s --harness ...` picks the harness its agent starts on", req.Ticket))
	if err != nil {
		return nil, err
	}
	if req.IfAgent != "" && req.IfAgent != a.ID {
		return nil, ErrNotMovable
	}
	r, ok := m.agentOf(a.ID)
	if !ok || !r.move.TryLock() {
		return nil, fmt.Errorf("%w: agent %s is starting, attaching or moving", ErrNotMovable, a.ID)
	}
	defer r.move.Unlock()
	if m.Leaving(req.Ticket) {
		return nil, fmt.Errorf("%w: %w", ErrNotMovable, ErrLeavingHost)
	}
	t, err := m.opts.Tickets.Get(ctx, req.Ticket)
	if err != nil {
		return nil, err
	}
	if err := m.movable(ctx, r); err != nil {
		return nil, err
	}
	if automatic != "" && (a.ID != automatic || r.status.Load().Turning || !m.moveDue(a.Harness)) {
		return nil, ErrNotMovable
	}
	if m.shouldEnd(t) || a.MovedTo.Harness != "" {
		return nil, fmt.Errorf("%w: ticket %s is ending or moving", ErrNotMovable, t.ID)
	}
	return m.commitMove(ctx, req, r, a, t)
}

// agentToMove is the live agent of ticket, or why there is none to move:
// none says what to do about a ticket that has no agent anywhere.
func (m *Manager) agentToMove(ctx context.Context, ticket ident.TicketID, none string) (*state.Agent, error) {
	a, err := m.opts.State.Agents.LiveForTicket(ctx, ticket)
	if !errors.Is(err, state.ErrNotFound) {
		return a, err
	}
	if err := m.Elsewhere(ctx, ticket); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("%w: nothing to move; %s", ErrNoLiveAgent, none)
}

func (m *Manager) commitMove(ctx context.Context, req *MoveRequest, r *agent, a *state.Agent, t *tickets.Ticket) (*Moved, error) {
	m.spawning.RLock()
	defer m.spawning.RUnlock()
	spec, err := m.moveTarget(a, req.Spec, t.Background)
	if err != nil {
		return nil, err
	}
	// Marked before anything else, so whatever ends the agent from here
	// leaves its successor a handover; cleared if the move goes no further.
	dest := state.MoveTarget{Harness: spec.Harness, Model: req.Spec.Model, Effort: req.Spec.Effort, Turning: r.status.Load().Turning}
	if err := m.opts.State.Agents.SetMovedTo(ctx, a.ID, dest); err != nil {
		return nil, notMovableIfEnded(a.ID, err)
	}
	// The spec as asked, its harness named: a blank model or effort stays
	// the new harness's default, as it would on a ticket filed for it.
	asked := tickets.AgentSpec{Harness: spec.Harness, Model: req.Spec.Model, Effort: req.Spec.Effort}
	if _, err := m.opts.Tickets.Update(ctx, ident.UserPrincipal(), t.ID, &tickets.TicketChange{Agent: &asked, IfAgent: &t.Agent, IfStatus: &t.Status, IfVersion: req.IfVersion}); err != nil {
		if clearErr := m.opts.State.Agents.SetMovedTo(context.WithoutCancel(ctx), a.ID, state.MoveTarget{}); clearErr != nil {
			m.opts.Logger.Warn("agents: clearing a move that didn't go ahead", "agent", a.ID, "err", clearErr)
		}
		return nil, err
	}
	m.stopForMove(ctx, r, spec.Harness)
	m.notify.event(ctx, string(api.EventMoved), a.ID, a.Ticket, &api.MovedPayload{
		From: a.Harness, To: spec.Harness, Model: spec.Model, Effort: spec.Effort, Why: req.Why,
	})
	return &Moved{Agent: a.ID, From: a.Harness, To: spec}, nil
}

// moveTarget is the spec a's ticket moves to, resolved, or why it can't:
// a harness this machine doesn't run, a spec it refuses, one at its plan
// limit, or what a already runs.
func (m *Manager) moveTarget(a *state.Agent, asked tickets.AgentSpec, background bool) (tickets.AgentSpec, error) {
	if asked.Harness == "" {
		return asked, fmt.Errorf("%w: a move names the harness to move to", agentspec.ErrInvalid)
	}
	spec := agentspec.Resolve(asked, m.cfg())
	if err := agentspec.Validate(spec, m.cfg()); err != nil {
		return spec, err
	}
	if _, ok := m.opts.Harnesses.Harness(spec.Harness); !ok {
		return spec, fmt.Errorf("%w: harness %q has no implementation in this build", agentspec.ErrInvalid, spec.Harness)
	}
	if spec.Harness == a.Harness && spec.Model == a.Model && spec.Effort == a.Effort {
		return spec, fmt.Errorf("%w: agent %s already runs %s", ErrSameSpec, a.ID, describeSpec(spec))
	}
	if until, held := m.limits.HeldUntil(spec.Harness); held {
		return spec, fmt.Errorf("%w: %w", ErrHarnessHeld, &errHeld{harness: spec.Harness, until: until})
	}
	if background {
		if until, capped := m.limits.CappedUntil(spec.Harness); capped {
			return spec, fmt.Errorf("%w: background work on %s waits until %s", ErrHarnessHeld, spec.Harness, until)
		}
	}
	return spec, nil
}

// movable checks whether the agent can hand its worktrees over now.
func (m *Manager) movable(ctx context.Context, r *agent) error {
	// Its status as of every event it has been given, so a turn it has
	// begun is seen as under way.
	r.handled(ctx)
	st := r.status.Load()
	switch {
	case st.Held || st.Attaching:
		return fmt.Errorf("%w: a person has agent %s (`slop-bot attach`); move it once it's handed back", ErrNotMovable, r.id)
	case st.Finishing || st.Ending || st.Ended:
		return fmt.Errorf("%w: %w: agent %s", ErrNotMovable, ErrAgentFinishing, r.id)
	case st.Stopping:
		return errStoppingStart
	case m.isStarting(r.ticket) || st.Resuming:
		// An end now would race the kick-off or resume, whose failure
		// cleans up the worktrees the move keeps.
		return fmt.Errorf("%w: agent %s is starting or being resumed; try again in a moment", ErrNotMovable, r.id)
	}
	return ctx.Err()
}

// endMoved ends rec, which a move marked but the daemon stopped before it
// ended: its ticket already names the harness it moves to, so it is ended
// as the move would have, its worktrees kept for its successor. Its
// session may still be working. Take it back and let the ordinary stop
// path wait for its exit before releasing the worktrees.
func (m *Manager) endMoved(ctx context.Context, rec *state.Agent) {
	m.opts.Logger.Info("agents: finishing a move cut short by a restart", "agent", rec.ID, "to", rec.MovedTo.Harness)
	s, joined, err := m.recovery.adoptSession(ctx, rec)
	if err != nil {
		// Without knowing the old writer is gone it isn't safe to start another.
		m.notify.tellUser(ctx, rec.ID, fmt.Sprintf("ticket %s: move paused until restart, could not take back the old session: %v", rec.Ticket, err))
		return
	}
	if !joined {
		m.endRestored(ctx, rec, func(at agentfsm.When) agentfsm.Event {
			return agentfsm.End{When: at, Reason: "moved to " + rec.MovedTo.Harness, Keep: true}
		})
		return
	}
	turn := agentfsm.NoTurn
	if rec.MovedTo.Turning {
		turn = agentfsm.Turning
	}
	a, err := m.restore(rec, s, nil, turn)
	if err != nil {
		m.opts.Logger.Error("agents: restoring a moved agent", "agent", rec.ID, "err", err)
		_ = stopLate(s.conv, m.opts.Clock)
		return
	}
	// Queue the end before the pump can treat an exit as a crash.
	m.stopForMove(ctx, a, rec.MovedTo.Harness)
	if err := m.takeOn(ctx, a, a.session()); err != nil {
		m.opts.Logger.Error("agents: taking back a moved agent", "agent", rec.ID, "err", err)
	}
}

// notMovableIfEnded is SetMovedTo's error, as a move reports it: an agent
// that ended since it was read has nothing left to move.
func notMovableIfEnded(id ident.AgentID, err error) error {
	if errors.Is(err, state.ErrEnded) {
		return fmt.Errorf("%w: agent %s has ended", ErrNoLiveAgent, id)
	}
	return err
}

// stopForMove ends r, keeping its worktrees. A turn under way is told to
// commit its work first, if its harness takes a message mid-turn, and gets
// agents.move_grace to end either way.
func (m *Manager) stopForMove(ctx context.Context, r *agent, to string) {
	if s := r.session(); s != nil && s.caps.MidTurnSteer && r.status.Load().Turning {
		if err := m.deliver.notice(ctx, r.id, moveNotice); err != nil {
			m.opts.Logger.Warn("agents: telling a moved agent to commit its work", "agent", r.id, "err", err)
		} else {
			r.post(agentfsm.Tell{When: r.now()})
		}
	}
	r.post(agentfsm.End{When: r.now(), Reason: "moved to " + to, Keep: true, Grace: m.cfg().Agents.MoveGrace.D()})
	// The scheduler is kicked as the agent ends, before state.db says so:
	// it would find the ticket still taken. The actor stops only once its
	// last record is written, so the scheduler looks again then, and
	// starts the successor.
	go func() {
		select {
		case <-r.actor.Done():
			m.Kick()
		case <-m.base.Done():
		}
	}()
}

func describeSpec(s tickets.AgentSpec) string {
	out := s.Harness
	if s.Model != "" {
		out += " " + s.Model
	}
	if s.Effort != "" {
		out += " (" + s.Effort + ")"
	}
	return out
}
