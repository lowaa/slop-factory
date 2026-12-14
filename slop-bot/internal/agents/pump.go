package agents

import (
	"context"
	"fmt"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// pump reads s's events until they end, on work the actor tracks, and posts
// each to the machine stamped with gen, so one from a conversation since
// replaced is stale. It runs the stall timer too, on the injected clock,
// re-armed by every event: the machine sees no move in most of them, so
// the timer is the pump's, not the machine's. A stall_after of 0 turns it
// off. It runs on the actor (Run, AfterEvent).
func (a *agent) pump(w *agentWork, s *session, gen int) {
	a.pumping = gen
	w.Go(func(ctx context.Context) (agentfsm.Event, bool) {
		stallAfter := a.m.opts.Config.Agents.StallAfter.D()
		arm := func() <-chan time.Time {
			if stallAfter == 0 {
				return nil
			}
			return a.m.opts.Clock.After(stallAfter)
		}
		stall := arm()
		events := s.conv.Events()
		warned := map[string]bool{}
		for {
			select {
			case ev, ok := <-events:
				if !ok {
					// Exited first: the EventsClosed after it is what has an
					// ended agent's actor look again (maybeStop).
					close(s.exited)
					a.post(agentfsm.EventsClosed{Conv: agentfsm.Conv{When: a.now(), Gen: gen}})
					return nil, false
				}
				stall = arm()
				a.warnUser(ctx, warned, &ev)
				// Held from the read to the machine having it: see caughtUp.
				a.pumpMu.Lock()
				if e := a.harnessEvent(ctx, gen, &ev); e != nil {
					a.handle(ctx, e)
				}
				a.pumpMu.Unlock()
			case <-stall:
				stall = arm()
				if _, current := a.currentSession(gen); current {
					a.handle(ctx, agentfsm.StallDue{When: a.now(), After: stallAfter})
				}
			case <-ctx.Done():
				return nil, false
			}
		}
	})
}

// caughtUp waits until an event the pump has read has reached the machine,
// so what the caller posts next comes after it: a hand-back just after a
// turn has started must find the agent in that turn.
func (a *agent) caughtUp() {
	if a.catchingUp != nil {
		a.catchingUp()
	}
	a.pumpMu.Lock()
	defer a.pumpMu.Unlock()
}

// handle gives the machine a conversation event and waits for it to be
// handled, so the next is read (and logged) only after the moves this one
// made: the log says a turn ended before the state it leads to, and never
// a later event before an earlier one's move.
func (a *agent) handle(ctx context.Context, e agentfsm.Event) {
	if err := a.fire(ctx, e); err != nil && ctx.Err() == nil {
		a.m.opts.Logger.Debug("agents: a conversation event the machine didn't take", "agent", a.id, "event", e.Kind(), "err", err)
	}
}

// harnessEvent is ev as the machine's event, after what is recorded of it
// before the machine sees it: a limit, so whoever sees the event finds it in
// effect; a completed turn's reset of the recovery count, which shows the
// harness works again after a recovery (a failed one doesn't: a resume that
// can't find its session reports one, as Claude Code does, just before it
// exits, and counting that as working would resume the agent for ever);
// and the conversation's own events in the log, so `slop-bot watch` shows
// a turn ending before the state it leads to. Ready and Exited aren't the
// conversation: the states say them.
func (a *agent) harnessEvent(ctx context.Context, gen int, ev *harness.Event) agentfsm.Event {
	m := a.m
	if ev.Kind == harness.LimitReport && ev.Limit != nil {
		m.reportLimit(ctx, a.harness, ev.Limit)
	}
	if _, current := a.currentSession(gen); current && ev.Kind == harness.TurnEnded && ev.Outcome == harness.TurnCompleted {
		if err := m.opts.State.Agents.ResetRecoveries(ctx, a.id); err != nil {
			m.opts.Logger.Debug("agents: resetting recoveries", "agent", a.id, "err", err)
		}
	}
	if ev.Kind != harness.Ready && ev.Kind != harness.Exited {
		m.event(ctx, string(api.HarnessEvent(string(ev.Kind))), a.id, a.ticket, eventPayload(ev))
	}
	return a.machineEvent(ctx, agentfsm.Conv{When: a.now(), Gen: gen}, ev)
}

// machineEvent is ev as the machine's event, stamped cv.
func (a *agent) machineEvent(ctx context.Context, cv agentfsm.Conv, ev *harness.Event) agentfsm.Event {
	switch ev.Kind {
	case harness.Ready:
		return agentfsm.Ready{Conv: cv}
	case harness.TurnStarted:
		return agentfsm.TurnStarted{Conv: cv, Refining: a.refining(ctx)}
	case harness.ToolStarted, harness.ToolEnded, harness.Text:
		// Only a stalled agent moves on it, to refining or working: the
		// ticket is read only then.
		return agentfsm.Progress{Conv: cv, Refining: a.status.Load().State == state.StateStalled && a.refining(ctx)}
	case harness.TurnEnded:
		return agentfsm.TurnEnded{Conv: cv, Outcome: ev.Outcome, Text: ev.Text}
	case harness.LimitReport:
		return agentfsm.LimitReport{Conv: cv}
	case harness.UsageReport:
		return agentfsm.UsageReport{Conv: cv}
	case harness.Warning:
		return agentfsm.Warning{Conv: cv}
	case harness.Exited:
		e := agentfsm.HarnessExited{Conv: cv, Code: ev.ExitCode}
		if ev.Err != nil {
			e.Err = ev.Err.Error()
		}
		return e
	}
	return nil
}

// refining reports whether the agent's ticket is still being prepared, so a
// turn refines it rather than works it.
func (a *agent) refining(ctx context.Context) bool {
	t, err := a.m.opts.Tickets.Get(ctx, a.ticket)
	return err == nil && (t.Status == tickets.StatusPreparing || t.Status == tickets.StatusDiscussion)
}

// requeue queues again the messages an ended or let-go conversation held,
// which were marked delivered when it took them, so the next session
// delivers them.
func (m *Manager) requeue(ctx context.Context, id ident.AgentID, held []*harness.Message) {
	if err := m.requeueHeld(ctx, held); err != nil {
		m.opts.Logger.Warn("agents: queueing held messages again", "agent", id, "err", err)
	}
}

// requeueHeld is requeue, giving back a failure.
func (m *Manager) requeueHeld(ctx context.Context, held []*harness.Message) error {
	if len(held) == 0 {
		return nil
	}
	var ids []int64
	for _, msg := range held {
		ids = append(ids, msg.IDs...)
	}
	return m.opts.State.Messages.Requeue(context.WithoutCancel(ctx), ids)
}

func eventPayload(ev *harness.Event) *api.HarnessPayload {
	p := &api.HarnessPayload{Tool: ev.Tool, Outcome: string(ev.Outcome)}
	if ev.Usage != nil {
		p.InputTokens, p.OutputTokens = ev.Usage.InputTokens, ev.Usage.OutputTokens
	}
	if ev.Text != "" {
		// The log is for following what an agent does, not its full
		// output: that is the transcript's.
		p.Text, p.Truncated = transcript.Cut(ev.Text, eventTextLimit)
	}
	if ev.Limit != nil {
		p.UsedPercent, p.Window, p.ResetsAt = ev.Limit.UsedPercent, ev.Limit.Window, ev.Limit.ResetsAt
	}
	return p
}

// eventTextLimit bounds the text an event carries.
const eventTextLimit = 2000

// warnUser puts ev in the user's inbox if it is a Warning, once per text a
// session (warned): a warning says the harness may have changed under its
// driver (driverkit.Drift), which only the user can act on, and the event
// log it also goes to is read only once something has gone wrong. One that
// couldn't be queued isn't marked told: the next like it tries again.
func (a *agent) warnUser(ctx context.Context, warned map[string]bool, ev *harness.Event) {
	if ev.Kind != harness.Warning || warned[ev.Text] {
		return
	}
	if err := a.m.queueUserNote(ctx, a.id, fmt.Sprintf("agent %s's %s session warns: %s", a.id, a.harness, ev.Text)); err != nil {
		a.m.opts.Logger.Warn("agents: telling the user a harness's warning", "agent", a.id, "err", err)
		return
	}
	warned[ev.Text] = true
}
