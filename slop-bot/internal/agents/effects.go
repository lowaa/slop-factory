package agents

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Run runs one of the machine's effects (chartactor.Runner), on the actor. A
// quick one runs here; slow work goes through the Step's Work, so the actor
// tracks it, and its outcome comes back as an event.
//
// A delivery runs here, not on a goroutine: nothing else the agent does can
// come between reading its pending messages, taking a slot and sending
// them, so an attach can't slip in and find the slot queue holding an agent
// that is being attached, nor a second delivery find the first's turn not
// yet begun.
func (a *agent) Run(ctx context.Context, f agentfsm.Effect, s *agentStep) {
	w := s.Work
	if f, ok := f.(agentfsm.AfterPublish); ok {
		a.afterPublish.add(f)
		return
	}
	if a.runConv(ctx, f, w) || a.runStop(ctx, f, w) || a.runLife(ctx, f, w) || a.runBooks(ctx, f, w) {
		return
	}
	a.deps.logger.Error("agents: an effect the agent doesn't run", "agent", a.id, "kind", fmt.Sprintf("%T", f))
}

// runConv runs the effects on the conversation and its turns.
func (a *agent) runConv(ctx context.Context, f agentfsm.Effect, w *agentWork) bool {
	switch e := f.(type) {
	case agentfsm.PumpConv:
		if s, ok := a.currentSession(e.Gen); ok {
			a.pumping = e.Gen
			a.pump(w, s, e.Gen)
		}
	case agentfsm.StartTimer:
		a.startTimer(w, e)
	case agentfsm.StopTimer:
		// The generation the machine disarmed makes the timer's event stale.
	case agentfsm.LoadSettleFacts:
		w.Go(func(ctx context.Context) (agentfsm.Event, bool) { return a.settleFacts(ctx, e) })
	default:
		return false
	}
	return true
}

// runStop runs the effects that interrupt, stop or let go of the
// conversation, and requeue what it held.
func (a *agent) runStop(ctx context.Context, f agentfsm.Effect, w *agentWork) bool {
	switch e := f.(type) {
	case agentfsm.Interrupt:
		if s := a.session(); s != nil {
			if err := s.conv.Interrupt(ctx); err != nil {
				a.deps.logger.Warn("agents: interrupting", "agent", a.id, "err", err)
			}
		}
	case agentfsm.ForgetTurn:
		a.forgetTurn(ctx, e)
	case agentfsm.StopConv:
		a.stopConv(w, e)
	case agentfsm.Shutdown:
		a.letGo(w)
	case agentfsm.Requeue:
		a.oweAll(ctx, w, a.owedBy(e)...)
	default:
		return false
	}
	return true
}

// runLife runs the effects of an attach, a resume, a finish and an end.
func (a *agent) runLife(ctx context.Context, f agentfsm.Effect, w *agentWork) bool {
	switch e := f.(type) {
	case agentfsm.SyncWorktrees:
		// Scoped to the agent's root, which no move leaves, so its end isn't
		// what cancels it: the end's cleanup waits for it (ending).
		w.GoScoped(agentfsm.Agent, func(ctx context.Context) (agentfsm.Event, bool) { return a.syncWorktrees(ctx, e.Gen) })
	case agentfsm.Cleanup:
		a.endWork().cleanup = &e
	case agentfsm.RevokeMerge:
		a.oweAll(ctx, w, a.owedBy(e)...)
	case agentfsm.HandOver:
		w.Go(func(ctx context.Context) (agentfsm.Event, bool) { return a.handOver(ctx, e), true })
	case agentfsm.ReleaseLease:
		a.oweAll(ctx, w, a.owedBy(e)...)
	case agentfsm.ResumeConv:
		// As the sync: an end during it lets it land (and stops what it
		// brought up), and cleans up only once it has.
		w.GoScoped(agentfsm.Agent, func(ctx context.Context) (agentfsm.Event, bool) { return a.resume(ctx, w, e) })
	case agentfsm.Finish:
		w.Go(func(ctx context.Context) (agentfsm.Event, bool) { return a.finish(ctx, e.Summary), true })
	default:
		return false
	}
	return true
}

// runBooks runs the effects that tell someone, or keep a record or the
// slot queue. What they write is owed (owe): one that fails is tried again
// until it lands, never dropped.
func (a *agent) runBooks(ctx context.Context, f agentfsm.Effect, w *agentWork) bool {
	d := a.deps
	switch e := f.(type) {
	case agentfsm.Notify:
		a.oweAll(ctx, w, a.owedBy(e)...)
	case agentfsm.TellUser:
		a.oweAll(ctx, w, a.owedBy(e)...)
	case agentfsm.Record:
		if a.end != nil {
			// The end's record says it is over: after the cleanup.
			a.end.records = append(a.end.records, e)
			break
		}
		a.oweAll(ctx, w, a.owedBy(e)...)
	case agentfsm.QueueForSlot:
		d.slots.enqueue(a)
		a.afterPublish.add(agentfsm.KickScheduler{})
	case agentfsm.Dequeue:
		d.slots.dequeue(a.id)
	default:
		return false
	}
	return true
}

// forgetTurn has the conversation forget the turn the machine dropped. An
// interrupt's drop interrupts it first: the harness may have been in a turn
// after all (one taken back from before a restart), and the interrupt then
// stops it; with none, it has nothing to stop. Interrupted first, as the
// driver takes an interrupt only in a turn it knows of.
func (a *agent) forgetTurn(ctx context.Context, e agentfsm.ForgetTurn) {
	s, ok := a.currentSession(e.Gen)
	if !ok {
		return
	}
	if e.Interrupt {
		if err := s.conv.Interrupt(ctx); err != nil {
			a.deps.logger.Warn("agents: interrupting a turn that showed nothing", "agent", a.id, "err", err)
		}
	}
	f, ok := s.conv.(harness.TurnForgetter)
	forgot := ok && f.ForgetTurn()
	a.deps.logger.Warn("agents: dropped a turn that showed nothing", "agent", a.id, "harness", a.harness, "forgotten", forgot)
}

// startTimer arms the named timer for the time the machine set it to,
// however late the actor gets to it.
func (a *agent) startTimer(w *agentWork, e agentfsm.StartTimer) {
	due := a.timerDue(e)
	w.Go(func(ctx context.Context) (agentfsm.Event, bool) {
		select {
		case <-due:
			if e.Name == agentfsm.TimerEmptyTurn {
				return agentfsm.EmptyTurnDue{When: a.now(), Gen: e.Gen}, true
			}
			return agentfsm.RedeliverDue{When: a.now(), Gen: e.Gen}, true
		case <-ctx.Done():
			return nil, false
		}
	})
}

// timerDue fires at e's time on the injected clock: at once, if the clock
// is past it already.
func (a *agent) timerDue(e agentfsm.StartTimer) <-chan time.Time {
	return a.deps.clock.After(e.At.Sub(a.deps.clock.Now()))
}

// settleFacts reads what a turn's end settles on, trying again, with a
// backoff, until every read answers: a read that failed taken as nothing
// there would settle a turn wrongly (nudge an agent waiting on the user,
// idle one in discussion). A ticket gone is an answer: nothing to say. While
// the ticketing system is away the turn waits to settle, unless a question
// asked or a message come meanwhile settles it whatever the ticket says.
func (a *agent) settleFacts(ctx context.Context, e agentfsm.LoadSettleFacts) (agentfsm.Event, bool) {
	var wait time.Duration
	for {
		f, err := a.readSettleFacts(ctx, e)
		if err == nil {
			return f, true
		}
		a.deps.logger.Warn("agents: reading what a turn's end settles on; tried again later", "agent", a.id, "err", err)
		wait = a.outbox.step(wait)
		select {
		case <-a.deps.clock.After(wait):
		case <-ctx.Done():
			return nil, false
		}
	}
}

func (a *agent) readSettleFacts(ctx context.Context, e agentfsm.LoadSettleFacts) (agentfsm.SettleFacts, error) {
	f := agentfsm.SettleFacts{When: a.now(), Gen: e.Gen, Outcome: e.Outcome, Text: e.Text}
	asks, err := a.deps.stores.messages.OpenAsksFrom(ctx, a.id)
	if err != nil {
		return f, err
	}
	f.OpenAsks = len(asks) > 0
	t, err := a.deps.stores.tickets.Get(ctx, a.ticket)
	switch {
	case err == nil:
		f.Discussion, f.Blockers = t.Status == tickets.StatusDiscussion, len(t.BlockedBy) > 0
	case !errors.Is(err, tickets.ErrNotFound) && !errors.Is(err, tickets.ErrUnreachable):
		return f, err
	}
	if a.deps.host.shared() {
		// Resolved already, on another host, and the agent not told yet:
		// that is still what it waits for. Read before what is pending,
		// which is where the resolution goes.
		rec, err := a.deps.stores.records.Get(ctx, a.id)
		if err != nil {
			return f, err
		}
		f.Discussion = f.Discussion || rec.Discussing
	}
	pending, pendErr := a.deps.stores.messages.Pending(ctx, state.AgentParty(a.id))
	if pendErr != nil {
		return f, pendErr
	}
	f.Pending = len(pending) > 0
	if errors.Is(err, tickets.ErrUnreachable) && !f.OpenAsks && !f.Pending {
		return f, err
	}
	if err == nil {
		if pErr := a.addReviewPrompt(ctx, &f); pErr != nil {
			return f, pErr
		}
	}
	return f, nil
}

// addReviewPrompt fills in the missing-verdict prompt facts for a reviewer
// with no open question, pending message or discussion.
func (a *agent) addReviewPrompt(ctx context.Context, f *agentfsm.SettleFacts) error {
	if a.pool != state.PoolReview || f.OpenAsks || f.Pending || f.Discussion {
		return nil
	}
	text, count, err := a.deps.host.reviewPrompt(ctx, a.id, a.ticket)
	if err != nil {
		return err
	}
	if text != "" {
		f.ReviewPrompt, f.ReviewPrompts, f.ReviewText = true, count, text
	}
	return nil
}

// deliver sends the pending messages to conversation gen: into its running
// turn (steer), or as a new turn on a slot. A delivery whose slot the
// machine hasn't yet seen taken waits: what is pending goes at that turn's
// end. One with nothing to send says so, so a slot carried for it is given
// back; one whose read failed tries the read again (owed), and delivers
// once it has.
func (a *agent) deliver(ctx context.Context, w *agentWork, gen int, steer bool) {
	s, ok := a.currentSession(gen)
	if !ok {
		return
	}
	if !steer && a.deps.slots.claimed(a.id) {
		// A turn its last delivery took, as the machine doesn't know yet:
		// steered into it where the harness can, else left for its end.
		if !s.caps.MidTurnSteer {
			return
		}
		steer = true
	}
	d := a.deps.deliver
	msgs, err := d.pending(ctx, a)
	if err != nil || len(msgs) == 0 {
		a.post(agentfsm.DeliveryFailed{Conv: agentfsm.Conv{When: a.now(), Gen: s.gen}, Empty: err == nil})
	}
	if err != nil {
		a.owe(ctx, w, a.pendingOp())
		return
	}
	if len(msgs) == 0 {
		return
	}
	// A turn a drain waits for, or one being cut for its ticket's
	// assignment, isn't given more to do: they go once it may carry on.
	if steer && a.deps.slots.paused(a.ticket) {
		return
	}
	var out *delivery
	if steer {
		out = d.steer(ctx, a, s, msgs)
	} else {
		out = d.deliver(ctx, a, s, msgs)
	}
	a.delivered(s, out)
}

// delivered is what came of the actor's delivery to s: a failed one goes
// on with the run of retries its log keeps, any other ends it, and the
// machine hears of it.
func (a *agent) delivered(s *session, out *delivery) {
	if out.kind == deliveryNone && out.err != nil {
		a.deliveryRetry.fail(a.deps.logger, a.deps.clock.Now(), "delivering", a.id, out.err)
	} else {
		a.deliveryRetry.done()
	}
	a.reportDelivery(s, out)
}

// reportDelivery posts what came of a delivery to s, for the machine to act
// on. It touches nothing that is the actor's alone: the spawn's kick-off,
// which runs off the actor, reports through it.
func (a *agent) reportDelivery(s *session, out *delivery) {
	cv, claim := agentfsm.Conv{When: a.now(), Gen: s.gen}, agentfsm.SlotClaim{Claimed: out.claimed}
	switch out.kind {
	case deliverySent:
		a.post(agentfsm.Delivered{Conv: cv, SlotClaim: claim, Turn: out.turn, Nudges: out.nudges, KickOff: out.kickOff})
		return
	case deliveryWaiting:
		a.post(agentfsm.DeliveryWaiting{Conv: cv})
		return
	case deliveryHeld:
		a.deps.logger.Info("agents: holding messages: a person is in the session", "agent", a.id, "err", out.err)
		a.post(agentfsm.DeliveryHeld{Conv: cv, SlotClaim: claim, Unsubmitted: out.unsubmitted})
		return
	case deliveryUnsubmitted:
		a.deps.logger.Warn("agents: the harness didn't take a message's pointer", "agent", a.id, "err", out.err)
		a.post(agentfsm.DeliveryUnsubmitted{Conv: cv, SlotClaim: claim, Err: out.err.Error()})
		return
	}
	// Nothing went: a slot taken for it, or carried for it from a
	// hand-back, is given back. One that failed is tried again: what it
	// would have sent is pending still.
	a.post(agentfsm.DeliveryFailed{Conv: cv, SlotClaim: claim})
	if out.err != nil {
		a.hand(a.pendingOp())
	}
}

// nudge prods an agent that stopped without saying why: counted, and the
// nudge goes through the inbox like any message, so it waits its turn for
// a slot rather than jumping an agent with an answer to act on.
func (a *agent) nudge(ctx context.Context, w *agentWork, e agentfsm.Nudge) {
	if a.oweAll(ctx, w, a.owedBy(e)...) {
		a.deliver(ctx, w, e.Gen, false)
	}
}

// owedBy is what effect f writes, as owed writes: none for an effect that
// writes nothing, or whose outcome comes back to the machine as its own
// event (a hand-over's, a resume's, a delivery's).
func (a *agent) owedBy(f agentfsm.Effect) []*owed {
	d := a.deps
	switch e := f.(type) {
	case agentfsm.Notify:
		op := a.noticeOp(noticeText(e))
		if e.Notice == agentfsm.NoticeBlocked || e.Notice == agentfsm.NoticeUnblocked {
			blocked := e.Notice == agentfsm.NoticeBlocked
			op.landed = func() agentfsm.Event { return agentfsm.BlockersTold{When: a.now(), Any: blocked} }
		}
		return []*owed{op}
	case agentfsm.TellUser:
		ops := []*owed{a.userNoteOp(a.userText(e), mayRepeat(e.Note))}
		if e.Note == agentfsm.UserStalled {
			id, tk := a.id, a.ticket
			ops = append(ops, &owed{what: "telling the ticket's lead it stalled", do: func(ctx context.Context) error {
				return d.host.notifyStall(ctx, id, tk, e.Detail, e.Tool)
			}})
		}
		return ops
	case agentfsm.Record:
		return []*owed{a.recordOp(e)}
	case agentfsm.Requeue:
		s := a.session()
		if s == nil {
			return nil
		}
		held := s.conv.Undelivered()
		// Queued again late, they are delivered by a Tell: a conversation
		// that replaced this one has read its inbox already.
		return []*owed{{what: "queueing held messages again", do: func(ctx context.Context) error {
			return d.host.requeueHeld(ctx, held)
		}, then: a.tellNow}}
	case agentfsm.RevokeMerge:
		return []*owed{{what: "clearing a merge authorisation", do: func(ctx context.Context) error {
			return a.deps.stores.grants.Revoke(ctx, a.ticket)
		}}}
	case agentfsm.ReleaseLease:
		return []*owed{{what: "releasing an attach lease", do: func(ctx context.Context) error {
			return d.handOver.releaseOwn(ctx, a.id, e.Holder)
		}}}
	case agentfsm.Nudge:
		return a.nudgeOps(e)
	}
	return nil
}

// nudgeOps queues a nudge (or reviewer verdict prompt), recording a reviewer
// prompt in the shared workflow first so it is capped across hosts/restarts.
func (a *agent) nudgeOps(e agentfsm.Nudge) []*owed {
	body := nudgeText
	if e.Text != "" {
		body = e.Text
	}
	return []*owed{{what: "nudging", do: func(ctx context.Context) error {
		if e.ReviewCount > 0 {
			keep, err := a.deps.host.recordReviewPrompt(ctx, a.id, a.ticket, e.ReviewCount)
			if err != nil || !keep {
				return err
			}
		}
		_, err := a.deps.stores.messages.Enqueue(ctx, &state.NewMessage{
			From: state.UserParty, To: state.AgentParty(a.id), Kind: state.KindNudge, Body: body,
		})
		if err == nil {
			a.deps.notes.event(ctx, EventNudged, a.id, a.ticket, &api.NudgedPayload{Nudge: e.Count})
		}
		return err
	}, then: a.tellNow}}
}

// tellNow is the event that delivers what an owed write queued late.
func (a *agent) tellNow() agentfsm.Event { return agentfsm.Tell{When: a.now()} }

// noticeOp queues a notice from slop-bot for the agent: delivered with the
// step that asked for it, or, queued late, by a Tell.
func (a *agent) noticeOp(text string) *owed {
	return &owed{what: "queueing a notice", do: func(ctx context.Context) error {
		return a.deps.deliver.notice(ctx, a.id, text)
	}, then: a.tellNow}
}

// userNoteOp tells the user of the agent: with once, not again while the
// same note stands (state.Messages.EnqueueOnce).
func (a *agent) userNoteOp(body string, once bool) *owed {
	queue := a.deps.notes.queueUserNote
	if once {
		queue = a.deps.notes.queueUserNoteOnce
	}
	return &owed{what: "telling the user", do: func(ctx context.Context) error {
		return queue(ctx, a.id, body)
	}}
}

// mayRepeat is a note the agent can bring about again without having
// recovered: a harness's background tasks wake a stalled agent for turns
// that end as the last one did. The others each follow a recovery: an
// agent goes quiet in a turn that was going, and exits once resumed.
func mayRepeat(n agentfsm.UserNote) bool {
	switch n {
	case agentfsm.UserNudgedOut, agentfsm.UserTurnFailed, agentfsm.UserUnsubmitted:
		return true
	}
	return false
}

// recordOp logs one of the machine's records.
func (a *agent) recordOp(r agentfsm.Record) *owed {
	return &owed{what: "recording an event", do: func(ctx context.Context) error {
		return a.recordEvent(ctx, r)
	}}
}

// pendingOp reads the agent's pending messages again, after the backoff,
// once a delivery has failed: once it can, a Tell delivers them.
func (a *agent) pendingOp() *owed {
	return &owed{what: "reading pending messages", later: true, do: func(ctx context.Context) error {
		_, err := a.deps.stores.messages.Pending(ctx, state.AgentParty(a.id))
		return err
	}, then: a.tellNow}
}

// stopConv stops the conversation. A park's (a grace) stops it cleanly
// within the grace, or kills it, and a person in its TUI session refuses
// it; any other stop kills a session a person is in, as the agent is ending
// or being attached regardless. Its exit comes as the conversation's.
func (a *agent) stopConv(w *agentWork, e agentfsm.StopConv) {
	s := a.session()
	if s == nil || s.hasExited() {
		return
	}
	w.Go(func(ctx context.Context) (agentfsm.Event, bool) {
		switch {
		case e.Grace <= 0 || e.Force:
			untracked(ctx, func() {
				if e.WaitForTurn {
					if !s.conv.(turnWaiter).WaitForTurn(ctx) {
						return
					}
				}
				a.stopSession(ctx, s, e.Force)
			})
			return nil, false
		case e.Ending:
			untracked(ctx, func() { a.endStop(ctx, s, e.Grace) })
			return nil, false
		}
		return a.parkStop(ctx, s, e)
	})
}

// parkStop stops s cleanly within e's grace, or kills it; a person in its TUI
// session refuses the park.
func (a *agent) parkStop(ctx context.Context, s *session, e agentfsm.StopConv) (agentfsm.Event, bool) {
	clean, cancel := withTimeout(ctx, a.deps.clock, e.Grace)
	defer cancel()
	var err error
	if e.Interrupt {
		err = s.conv.Interrupt(clean)
	}
	// Not after a person refused the interrupt: the stop would wait for their
	// turn, and kill it at the end of its grace.
	if !errors.Is(err, harness.ErrAttached) {
		err = s.conv.Stop(clean, false)
	}
	if errors.Is(err, harness.ErrAttached) {
		a.deps.logger.Info("agents: not parking an agent a person is in the session of", "agent", a.id)
		return agentfsm.ParkRefused{When: a.now()}, true
	}
	select {
	case <-s.exited:
	case <-clean.Done():
		a.stopSession(ctx, s, true)
	}
	return nil, false
}

// endStop stops s for good, letting its turn end within grace: past that,
// or when a person is in its TUI session, it is killed.
func (a *agent) endStop(ctx context.Context, s *session, grace time.Duration) {
	clean, cancel := withTimeout(ctx, a.deps.clock, grace)
	defer cancel()
	if err := s.conv.Stop(clean, false); err == nil || s.hasExited() {
		return
	}
	a.stopSession(ctx, s, true)
}

// stopSession stops s for good. A TUI driver won't type its quit while a
// person is in the session; the session is killed instead, or the stop
// would wait for the person for ever.
func (a *agent) stopSession(ctx context.Context, s *session, force bool) {
	if err := s.conv.Stop(ctx, force); errors.Is(err, harness.ErrAttached) {
		a.deps.logger.Info("agents: ending a session a person is in", "agent", a.id)
		_ = s.conv.Stop(ctx, true)
	}
}

// letGo lets go of the conversation for a daemon stop. One whose session
// outlives the daemon (a TUI's) is let go of as it is, mid-turn or with a
// person in it, for the next daemon to adopt, and what it held queued
// again (no exit comes to requeue it); any other finishes its turn and
// stops, resumable by id. The stop waits for it (shutdown).
func (a *agent) letGo(w *agentWork) {
	s := a.session()
	if s == nil || s.hasExited() {
		return
	}
	w.Go(func(ctx context.Context) (agentfsm.Event, bool) {
		// Untracked, the let-go too: a lasting session's Close may hang,
		// and the actor's close is bounded.
		untracked(ctx, func() {
			if !a.letGoLasting(ctx, s) {
				a.stopSession(ctx, s, false)
			}
		})
		return nil, false
	})
}

// untracked runs a harness's stop, which may not honour its ctx, on a
// goroutine of its own, and returns once it has or ctx is done: the actor's
// close is bounded, and the daemon's stop forces one that hangs (awaitExit).
func untracked(ctx context.Context, stop func()) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		stop()
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// handOver takes the attach's lease and, unless the agent is released to
// the person, rotates its token for the TUI.
func (a *agent) handOver(ctx context.Context, e agentfsm.HandOver) agentfsm.Event {
	h := a.deps.handOver
	if err := h.take(ctx, a.id, e.Holder); err != nil {
		return agentfsm.HandOverFailed{When: a.now(), Gen: e.Gen, Err: "the attach couldn't take its lease: " + err.Error()}
	}
	if !e.Rotate {
		return agentfsm.HandOverReady{When: a.now(), Gen: e.Gen, Holder: e.Holder}
	}
	token, err := h.rotate(ctx, a.id)
	if err != nil {
		return agentfsm.HandOverFailed{When: a.now(), Gen: e.Gen, Err: err.Error()}
	}
	return agentfsm.HandOverReady{When: a.now(), Gen: e.Gen, Holder: e.Holder, Token: token}
}

// finish carries out the agent's own done: its ticket walked on to done,
// with the summary on it. The machine then ends the agent.
func (a *agent) finish(ctx context.Context, summary string) agentfsm.Event {
	d := a.deps
	by := ident.AgentPrincipal(a.id, a.ticket)
	body, with := "", ""
	if summary != "" {
		body = "**Done.** " + summary
		if !d.host.commentsApart() {
			with = body
		}
	}
	var said bool
	var err error
	for wait := time.Duration(0); ; {
		if said, err = d.host.advanceTo(ctx, by, a.ticket, tickets.StatusDone, with); err == nil {
			break
		}
		// Done was accepted: the agent isn't told otherwise for an outage.
		if !errors.Is(err, tickets.ErrUnreachable) || !a.whenReachable(ctx, &wait) {
			return agentfsm.FinishFailed{When: a.now(), Err: err.Error()}
		}
	}
	if body != "" && !said {
		op := &owed{what: "posting the summary", do: func(ctx context.Context) error {
			_, err := a.deps.stores.tickets.Comment(ctx, by, a.ticket, body)
			return err
		}}
		if !a.pay(ctx, op) {
			a.hand(op)
		}
	}
	return agentfsm.Finished{When: a.now()}
}

// recordEvent logs one of the machine's records for `slop-bot events`.
func (a *agent) recordEvent(ctx context.Context, r agentfsm.Record) error {
	var payload any
	switch r.Type {
	case api.EventFinished, api.EventReleased:
		payload = &api.EndedPayload{Reason: r.Why}
	case api.EventAttaching:
		payload = &api.AttachPayload{Holder: r.Holder, Now: r.Now}
	case api.EventAttached:
		payload = &api.AttachPayload{Holder: r.Holder, Now: r.Now}
		if r.Released {
			payload = &api.AttachReleasedPayload{Holder: r.Holder, Released: true}
		}
	case api.EventHandedBack:
		payload = &api.HandedBackPayload{Why: r.Why, Outcome: string(r.Outcome), ConversationWas: r.ConversationWas}
	case api.EventJoinedExit:
		payload = &api.JoinedExitPayload{Exit: r.Exit}
	case api.EventParked:
		payload = &api.ParkedPayload{State: string(r.State)}
	case api.EventResumed:
		payload = &api.ResumedPayload{Adopted: r.Adopted}
	}
	return a.deps.notes.appendEvent(ctx, string(r.Type), a.id, a.ticket, payload)
}

func (a *agent) steer(ctx context.Context, w *agentWork, e agentfsm.Steer) {
	if !e.Yield {
		a.deliver(ctx, w, e.Gen, true)
		return
	}
	// A yield is useful only to a turn still running. It must never sit
	// in the inbox and start another turn after this one has ended.
	if s, ok := a.currentSession(e.Gen); ok {
		msg := &harness.Message{From: ident.UserPrincipal(), MidTurnOnly: true,
			Text: "[slop-bot] Background capacity is needed. Stop at the next safe point and end this turn. Leave the ticket open. Slop-bot will resume you automatically."}
		if err := s.conv.Send(ctx, msg); err != nil {
			a.deps.logger.Debug("agents: requesting a background turn to yield", "agent", a.id, "err", err)
		}
	}
}

// noticeText is what a notice from slop-bot says.
func noticeText(n agentfsm.Notify) string {
	switch n.Notice {
	case agentfsm.NoticeContinue:
		return "Background capacity is available again. Continue where you left off."
	case agentfsm.NoticeTurnCut:
		return "Your last turn was cut short: this host was being taken out of service. It is back. Check where you got to, then carry on."
	case agentfsm.NoticeLimitReset:
		return "The plan limit interrupted your last turn. The hold has cleared. Continue where you left off."
	case agentfsm.NoticeNetworkRetry:
		return "Your last turn was cut off: the connection to the model was lost. Check where you got to, then carry on."
	case agentfsm.NoticeHandBack:
		return handBackNote
	case agentfsm.NoticeDoneFailed:
		return fmt.Sprintf("`done` didn't go through: %s. The ticket isn't finished: carry on, "+
			"or say what you're waiting for.", n.Detail)
	}
	return n.Detail
}

// The notices that go with an agent's move to stalled, after its
// noticeHead. IsStallNotice knows them by these, so they are written once.
const (
	quietNotice       = " has gone quiet for "
	failedNotice      = ": its turn failed: "
	nudgedOutNotice   = " keeps stopping without saying why"
	unsubmittedNotice = " didn't take the pointer to its inbox"
)

func noticeHead(id ident.AgentID, ticket ident.TicketID) string {
	return fmt.Sprintf("agent %s (ticket %s)", id, ticket)
}

// IsStallNotice reports whether body is the notice slop-bot told the user
// as agent id, on ticket, stalled: what needs the user counts the stall,
// not each notice of it.
func IsStallNotice(id ident.AgentID, ticket ident.TicketID, body string) bool {
	rest, ok := strings.CutPrefix(body, noticeHead(id, ticket))
	if !ok {
		return false
	}
	for _, n := range []string{quietNotice, failedNotice, nudgedOutNotice, unsubmittedNotice} {
		if strings.HasPrefix(rest, n) {
			return true
		}
	}
	return false
}

// userText is what the user is told of the agent.
func (a *agent) userText(t agentfsm.TellUser) string {
	id, tk := a.id, a.ticket
	switch t.Note {
	case agentfsm.UserStalled:
		last := ""
		if t.Tool != "" {
			last = fmt.Sprintf(" (last tool: %s)", t.Tool)
		}
		return fmt.Sprintf("%s%s%s mid-turn%s: `slop-bot events` shows its last activity, "+
			"and `slop-bot tell --interrupt %s ...` stops the turn and steers it.", noticeHead(id, tk), quietNotice, t.Detail, last, id)
	case agentfsm.UserTurnFailed:
		return fmt.Sprintf("%s%s%s", noticeHead(id, tk), failedNotice, t.Detail)
	case agentfsm.UserNudgedOut:
		return fmt.Sprintf("%s%s: it's stalled. "+
			"`slop-bot tell %s ...` to steer it.", noticeHead(id, tk), nudgedOutNotice, id)
	case agentfsm.UserUnsubmitted:
		return fmt.Sprintf("%s%s (%s): "+
			"`slop-bot attach %s` to look, and submit it or type what it should do.", noticeHead(id, tk), unsubmittedNotice, t.Detail, id)
	case agentfsm.UserExited:
		return fmt.Sprintf("agent %s (ticket %s) exited with status %s; slop-bot is resuming it", id, tk, t.Detail)
	case agentfsm.UserResumeFailed:
		return fmt.Sprintf("agent %s (ticket %s) couldn't be resumed after its attach: %s; slop-bot is retrying", id, tk, t.Detail)
	}
	return fmt.Sprintf("agent %s (ticket %s): %s", id, tk, t.Detail)
}

// ending is what the step that ended the agent left for after it: its
// worktrees cleaned up, then its records.
type ending struct {
	cleanup *agentfsm.Cleanup
	records []agentfsm.Record
}

func (a *agent) endWork() *ending {
	if a.end == nil {
		a.end = &ending{}
	}
	return a.end
}

// endOps are what an end's records write, in order: each record, and the
// ticket of an agent given up on parked after its record.
func (a *agent) endOps(records []agentfsm.Record) []*owed {
	d := a.deps
	var ops []*owed
	for _, r := range records {
		ops = append(ops, a.recordOp(r))
		if r.Type == api.EventReleased && !r.LeaveTicket {
			why := r.Why
			ops = append(ops, &owed{what: "parking the ticket of an agent given up on", do: func(ctx context.Context) error {
				return d.host.afterGiveUp(ctx, a.id, a.ticket, why)
			}})
		}
	}
	return ops
}

// writeEnd writes an end's records, and the ticket park of an agent given
// up on, in order, on one of the agent's goroutines: once one fails, it and
// those after it are handed to the outbox.
func (a *agent) writeEnd(ctx context.Context, end []agentfsm.Record) {
	ops := a.endOps(end)
	for i, op := range ops {
		if !a.pay(ctx, op) {
			for _, op := range ops[i:] {
				a.hand(op)
			}
			return
		}
	}
}

// ending runs an ended agent's end, once its scoped work (a worktree sync)
// has stopped: its worktrees cleaned up, its transcript kept, then its
// records, and the ticket of one given up on parked. The agent then leaves
// the pool, and its actor stops once its last record is written.
func (a *agent) ending(w *agentWork) {
	end := a.endWork()
	a.end = nil
	d := a.deps
	d.slots.forget(a.id)
	d.host.Kick()
	go func() {
		<-a.actor.Done()
		d.slots.drop(a)
		d.host.Kick() // a drain waited for it
	}()
	// An end during a resume says so at once (its records), and cleans up
	// once the resume has landed and what it brought up has exited: the
	// worktrees are that conversation's until then. Any other cleans up
	// first, so whoever sees the end sees the worktrees gone.
	resuming := a.status.Load().Resuming
	said := make(chan struct{})
	// The records, and the ticket of an agent given up on parked, are
	// written here at once, in order: the agent no longer holds its ticket,
	// and the scheduler would start a new agent into the same failure
	// meanwhile. Once one fails, it and those after it are handed to the
	// outbox, and said once handed: the actor takes them up (this Later, or
	// the end's last), or, closed before it could, flushes them. Waiting on
	// the Later would wait for ever on an actor a stop closes meanwhile.
	tell := func(ctx context.Context) {
		defer close(said)
		d.host.retain(ctx, a.id)
		a.writeEnd(ctx, end.records)
		w.Later(0, func(ctx context.Context, _ fsmView, _ *agentfsm.Ctx, w *agentWork) { a.takeHanded(ctx, w) })
	}
	if resuming {
		w.AfterScope([]agentfsm.State{agentfsm.Live}, func(ctx context.Context) (agentfsm.Event, bool) { tell(ctx); return nil, false })
	}
	w.AfterScope([]agentfsm.State{agentfsm.Agent}, func(ctx context.Context) (agentfsm.Event, bool) {
		if s := a.session(); s != nil {
			select {
			case <-s.exited:
			case <-ctx.Done():
			}
		}
		if end.cleanup != nil {
			d.host.cleanup(ctx, a.id, a.ticket, end.cleanup.KeepWorktrees)
		}
		if !resuming {
			tell(ctx)
		}
		select {
		case <-said:
		case <-ctx.Done():
		}
		d.deliver.files.Copies.Release(string(a.id))
		close(a.endDone)
		// Its step takes up what the end handed the outbox (afterEvent),
		// and the actor stops once the last of it is written (maybeStop).
		return agentfsm.EndWorkDone{When: a.now()}, true
	})
}
