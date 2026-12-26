package agents

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/transcript"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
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
		stallAfter := a.deps.stallAfter
		arm := func() <-chan time.Time {
			if stallAfter == 0 {
				return nil
			}
			return a.deps.clock.After(stallAfter)
		}
		stall := arm()
		events := s.conv.Events()
		run := &pumpRun{a: a, ctx: ctx, s: s, gen: gen, warned: map[string]bool{}}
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
				// Pending from the read to the machine having it: see caughtUp.
				n := a.inPump.read()
				stall = arm()
				run.handle(&ev)
				a.inPump.done(n)
			case <-stall:
				stall = arm()
				if _, current := a.currentSession(gen); current {
					a.handle(ctx, agentfsm.StallDue{When: a.now(), After: stallAfter, Tool: run.lastTool})
				}
			case <-ctx.Done():
				return nil, false
			}
		}
	})
}

// pumpRun is one pump's state across its events: the warned set, the tool
// still running and when its progress was last logged.
type pumpRun struct {
	a               *agent
	ctx             context.Context
	s               *session
	gen             int
	warned          map[string]bool
	lastTool        string
	lastProgressLog time.Time
}

// handle applies one conversation event: track the running tool, log a
// throttled liveness beat for tool progress, and hand the rest to the machine.
func (r *pumpRun) handle(ev *harness.Event) {
	r.lastTool = trackRunningTool(r.lastTool, ev)
	switch ev.Kind {
	case harness.ToolStarted:
		r.lastProgressLog = r.a.now().At
	case harness.Thinking:
		// Streamed as the model thinks: life, too often to log.
		if e := r.a.machineEvent(r.ctx, agentfsm.Conv{When: r.a.now(), Gen: r.gen}, ev); e != nil {
			r.a.handle(r.ctx, e)
		}
		return
	case harness.ToolProgress:
		when := r.a.now()
		if when.At.Sub(r.lastProgressLog) >= toolProgressLogEvery {
			r.lastProgressLog = when.At
			r.a.harnessEvent(r.ctx, r.gen, ev)
		} else if e := r.a.machineEvent(r.ctx, agentfsm.Conv{When: when, Gen: r.gen}, ev); e != nil {
			r.a.handle(r.ctx, e)
		}
		return
	}
	r.a.warnUser(r.ctx, r.warned, ev)
	r.a.permissionEvent(r.ctx, r.s, ev)
	if e := r.a.harnessEvent(r.ctx, r.gen, ev); e != nil {
		r.a.handle(r.ctx, e)
	}
}

// caughtUp waits until the events the pumps have read have reached the
// machine, so what the caller posts next comes after them: a hand-back
// just after a turn has started must find the agent in that turn. It gives
// up with ctx.
func (a *agent) caughtUp(ctx context.Context) error {
	if a.catchingUp != nil {
		a.catchingUp()
	}
	return a.inPump.wait(ctx)
}

// handle gives the machine a conversation event and waits for it to be
// handled, so the next is read (and logged) only after the moves this one
// made: the log says a turn ended before the state it leads to, and never
// a later event before an earlier one's move.
func (a *agent) handle(ctx context.Context, e agentfsm.Event) {
	if err := a.fire(ctx, e); err != nil && ctx.Err() == nil {
		a.deps.logger.Debug("agents: a conversation event the machine didn't take", "agent", a.id, "event", e.Kind(), "err", err)
	}
}

// harnessEvent is ev as the machine's event, after what is recorded of it
// before the machine sees it: a limit, so whoever sees the event finds it in
// effect; and the conversation's own events in the log, so `slop-bot watch` shows
// a turn ending before the state it leads to. Ready and Exited aren't the
// conversation: the states say them.
func (a *agent) harnessEvent(ctx context.Context, gen int, ev *harness.Event) agentfsm.Event {
	d := a.deps
	if ev.Kind == harness.TurnEnded && ev.Outcome == harness.TurnFailed && ev.Cause == harness.FailureLimit {
		l := harness.Limit{Window: "turn"}
		if ev.Limit != nil {
			l = *ev.Limit
		}
		l.UsedPercent = 100
		if !l.ResetsAt.After(a.now().At) {
			l.ResetsAt = time.Time{}
		}
		d.host.reportLimit(ctx, a.harness, &l)
	}
	if ev.Kind == harness.LimitReport && ev.Limit != nil {
		d.host.reportLimit(ctx, a.harness, ev.Limit)
	}
	if ev.Kind != harness.Ready && ev.Kind != harness.Exited {
		d.notes.event(ctx, string(api.HarnessEvent(string(ev.Kind))), a.id, a.ticket, eventPayload(ev))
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
	case harness.ToolStarted, harness.ToolProgress, harness.ToolEnded, harness.Text, harness.Thinking:
		// Only a stalled agent moves on it, to refining or working: the
		// ticket is read only then.
		return agentfsm.Progress{Conv: cv, Refining: a.status.Load().State == state.StateStalled && a.refining(ctx), Answered: ev.Kind == harness.ToolStarted}
	case harness.TurnEnded:
		return agentfsm.TurnEnded{Conv: cv, Outcome: ev.Outcome, Cause: ev.Cause, Text: ev.Text, Jitter: a.deps.jitter()}
	case harness.Reconnecting:
		return agentfsm.Reconnecting{Conv: cv}
	case harness.LimitReport:
		return agentfsm.LimitReport{Conv: cv}
	case harness.UsageReport:
		return agentfsm.UsageReport{Conv: cv}
	case harness.Warning:
		return agentfsm.Warning{Conv: cv}
	case harness.PermissionAsked:
		return agentfsm.PermissionAsked{Conv: cv}
	case harness.PermissionClosed:
		return agentfsm.PermissionClosed{Conv: cv, Pending: ev.Pending, Refining: ev.Pending == 0 && a.refining(ctx)}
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
	t, err := a.deps.stores.tickets.Get(ctx, a.ticket)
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
// toolProgressLogEvery bounds how often a running tool's output is written
// to the event log; it still resets the stall timer on every update.
const toolProgressLogEvery = 30 * time.Second

// trackRunningTool remembers the tool that started and hasn't ended yet, so
// a stall report can name it and what it is running; a turn's edges clear it.
func trackRunningTool(last string, ev *harness.Event) string {
	switch ev.Kind {
	case harness.ToolStarted:
		return toolLabel(ev.Tool, ev.Text)
	case harness.ToolEnded, harness.TurnStarted, harness.TurnEnded:
		return ""
	}
	return last
}

func toolLabel(tool, detail string) string {
	detail = strings.Join(strings.Fields(detail), " ")
	if detail == "" {
		return tool
	}
	if r := []rune(detail); len(r) > 120 {
		detail = string(r[:117]) + "..."
	}
	return tool + ": " + detail
}

func (a *agent) warnUser(ctx context.Context, warned map[string]bool, ev *harness.Event) {
	if ev.Kind != harness.Warning || warned[ev.Text] {
		return
	}
	if err := a.deps.notes.queueUserNoteOnce(ctx, a.id, fmt.Sprintf("agent %s's %s session warns: %s", a.id, a.harness, ev.Text)); err != nil {
		a.deps.logger.Warn("agents: telling the user a harness's warning", "agent", a.id, "err", err)
		return
	}
	warned[ev.Text] = true
}
