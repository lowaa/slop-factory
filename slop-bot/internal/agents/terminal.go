package agents

import (
	"context"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

type Terminal struct {
	State  state.AgentState
	Holder string
	Mode   string
	id     ident.AgentID
	// The exit channel identifies a single generation without retaining its driver.
	exited <-chan struct{}
}

func (m *Manager) attachTarget(ctx context.Context, req *AttachRequest) (*state.Agent, error) {
	if req.Terminal == nil {
		return m.resolveAgent(ctx, req.Target)
	}
	a, err := m.opts.State.Agents.Get(ctx, req.Terminal.id)
	if err != nil || a.EndedAt != nil || req.Terminal.exited == nil {
		return nil, ErrNoLiveAgent
	}
	return a, nil
}

// Terminal inspects a worker without waking it or reserving a lease.
// The actor rechecks the generation when it accepts the attach.
func (m *Manager) Terminal(ctx context.Context, id ident.AgentID) (*Terminal, error) {
	a, err := m.opts.State.Agents.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	t := &Terminal{id: id, State: a.State}
	if a.Lease != nil {
		t.Holder = a.Lease.Holder
		return t, nil
	}
	r, ok := m.runner(id)
	if !ok {
		return t, nil
	}
	st := r.status.Load()
	if st.Held {
		t.Holder = st.Holder
		return t, nil
	}
	s := r.session()
	if s == nil {
		return t, nil
	}
	t.exited = s.exited
	plan, err := m.attachPlan(ctx, r, a, &AttachRequest{Terminal: t})
	if err == nil {
		switch plan.kind {
		case agentfsm.PlanJoin:
			t.Mode = "join"
		case agentfsm.PlanHandOver:
			t.Mode = "handover"
		}
	}
	return t, nil
}
