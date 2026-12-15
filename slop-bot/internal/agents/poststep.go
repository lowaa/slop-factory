package agents

import (
	"context"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
)

// postStep is what an event's step asks of the agent once the status the
// step left it in is published (agentfsm.AfterPublish says why each waits
// for that). The actor gathers it while it runs the step's effects, and
// afterEvent runs it after the publish, in this order: the deliveries as
// the machine asked for them, then the recovery, then the scheduler's kick,
// then the end.
type postStep struct {
	deliveries []agentfsm.AfterPublish
	recover    bool
	kick       bool
	end        bool
}

// add takes an effect the machine asked to run after the publish.
func (p *postStep) add(f agentfsm.AfterPublish) {
	switch f.(type) {
	case agentfsm.Recover:
		p.recover = true
	case agentfsm.KickScheduler:
		p.kick = true
	case agentfsm.RunEnd:
		p.end = true
	default:
		p.deliveries = append(p.deliveries, f)
	}
}

// runPostStep runs what the step just published asked for, and starts
// the next step's afresh.
func (a *agent) runPostStep(ctx context.Context, w *agentWork) {
	p := a.afterPublish
	a.afterPublish = postStep{}
	if f := a.onPostStep; f != nil {
		a.onPostStep = nil
		f(ctx, w)
	}
	for _, f := range p.deliveries {
		switch e := f.(type) {
		case agentfsm.Deliver:
			a.deliver(ctx, w, e.Gen, false)
		case agentfsm.Steer:
			a.deliver(ctx, w, e.Gen, true)
		case agentfsm.Nudge:
			a.nudge(ctx, w, e)
		}
	}
	if p.recover {
		// Its harness died: it holds no live place until it runs again.
		a.deps.host.forget(a.id)
		a.deps.slots.goRecover(a)
	}
	if p.kick {
		a.deps.host.Kick()
	}
	if p.end {
		a.ending(w)
	}
}
