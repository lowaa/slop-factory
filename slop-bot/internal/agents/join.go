package agents

import (
	"context"
	"errors"
	"fmt"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// What an agent whose TUI session outlived a daemon restart is told, when
// the restart caught it mid-work: its slop-bot calls failed meanwhile, and
// a turn that ended then went unseen.
const adoptedNote = "slop-bot restarted while you worked. Any slop-bot command that failed in that time " +
	"(done, ask, status set, ...) didn't reach it: run it again, then carry on."

// adoptSession takes a's session back, if its harness's sessions outlive the
// daemon and a's did: the conversation runs on as it was, and keeps its
// token (the session's environment has it), where a resume starts the
// conversation again. ok is false when there is nothing to adopt. A session
// that is there but can't be adopted is an error: a resume would start a
// second one under the same name.
func (m *Manager) adoptSession(ctx context.Context, a *state.Agent) (s *started, ok bool, err error) {
	h, found := m.opts.Harnesses.Harness(a.Harness)
	if !found || h.Features().Adopt == nil {
		return nil, false, nil
	}
	conv, err := h.Features().Adopt(ctx, a.ID, a.ConversationID)
	switch {
	case errors.Is(err, harness.ErrNoSession):
		return nil, false, nil
	case err != nil:
		return nil, false, fmt.Errorf("adopting its session: %w", err)
	}
	// Still running where it started.
	return &started{conv: conv, caps: h.Capabilities(), dir: a.ConversationDir}, true, nil
}

// joinForAttach is stopForAttach for a conversation a person joins (a TUI
// in tmux): nothing stops, and the agent stays the same session. The kit
// types nothing while the person is attached, and its messages are held
// (deliverPending) until the hand-back.
func (m *Manager) joinForAttach(ctx context.Context, r *runner, a *state.Agent, plan *harness.AttachPlan, req *AttachRequest) (*harness.AttachPlan, error) {
	if req.NoResume || plan.Command == nil {
		r.leave(attaching)
		return nil, fmt.Errorf("%w: %s's session can't be released to you; attach to work in it, then detach to hand it back",
			ErrNoHandOver, a.Harness)
	}
	r.mu.Lock()
	r.joinable, r.joinedExit, r.rejoined = true, false, false
	r.mu.Unlock()
	if req.Now {
		if err := r.conv.Interrupt(ctx); err != nil {
			m.opts.Logger.Warn("agents: interrupting for an attach", "agent", a.ID, "err", err)
		}
	}
	return plan, nil
}

// sessionGoer is a conversation that says when its session has gone (a TUI
// driver's), ahead of its Exited event.
type sessionGoer interface {
	Gone() <-chan struct{}
}

// joined says whether r's conversation is a session a person joined that
// is still running, claiming it for the hand-back: there is then nothing to
// resume. It decides, under r.mu, against the session's exit (exitedWith):
// once claimed, an exit is a crash to recover from; once exited, the
// hand-back resumes the conversation.
func (r *runner) joined() bool {
	if r.conv == nil {
		return false
	}
	select {
	case <-r.exited:
		return false // let go of, or gone
	default:
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// Gone, though the runner hasn't read its exit yet: a person quitting
	// the harness they joined ends their client, and so the hand-back,
	// just as the session goes. Asked in the step that claims it.
	if !r.joinable || r.joinedExit || r.sessionGone() {
		return false
	}
	r.rejoined = true
	return true
}

// sessionGone reports whether r's conversation says its session has gone.
func (r *runner) sessionGone() bool {
	g, ok := r.conv.(sessionGoer)
	if !ok {
		return false
	}
	select {
	case <-g.Gone():
		return true
	default:
		return false
	}
}

// rejoin hands back a joined session that is still running: the agent
// carries on in it, told a person was there, with the messages held
// meanwhile, and keeps its slot into that delivery.
func (m *Manager) rejoin(ctx context.Context, r *runner, decl declared, summary, why string) HandBackOutcome {
	// The lease is already let go of: the rejoin must go through, whatever
	// the request does now, or the agent is left attached with no lease.
	ctx = context.WithoutCancel(ctx)
	// Not taken because its actor has stopped (the joined session ended),
	// nothing else acts on r, so the rejoin runs here. Not taken because r
	// was let go of, a replacement owns the agent now, and r must do nothing.
	if _, ok := r.call(ctx, &agentEvent{kind: evRejoin, decl: decl, summary: summary, why: why}); !ok && !r.goneFor.Load() {
		m.rejoinOnActor(ctx, r, decl, summary, why)
	}
	return Resumed
}

func (m *Manager) rejoinOnActor(ctx context.Context, r *runner, decl declared, summary, why string) {
	r.declare(decl, summary)
	r.mu.Lock()
	inTurn := r.turn == turning
	// Into the delivery of what was held, if it isn't in a turn: a turn
	// that runs on holds the slot by itself, and a slot carried past its
	// end would never be given back (only an idle delivery takes it).
	r.holdsSlot = !inTurn
	r.mu.Unlock()
	m.event(ctx, EventHandedBack, r.id, r.ticket, &api.HandedBackPayload{Why: why, Outcome: string(Resumed)})
	m.enqueueNotice(ctx, r, handBackNote)
	if inTurn {
		r.setState(ctx, r.workingState(ctx), "handed back: "+why)
	} else {
		r.setState(ctx, state.StateIdle, "handed back: "+why)
	}
	m.deliverPending(ctx, r)
}
