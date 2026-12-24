package agentfsm

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/lowaa/go-statechart"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

type (
	action = statechart.Action[State, Event, *agentCtx, Effect]
	out    = statechart.Out[State, Event, Effect]
)

// AttachDone is what an attach that went ahead is answered with.
type AttachDone struct {
	Join     bool
	Released bool
	// Token is the rotated token the TUI's command carries; empty for a
	// join (the session keeps the agent's) and a release.
	Token string
}

// do names an action over any event.
func do(name string, fn func(c *agentCtx, ev Event, o out)) action {
	return action{Name: name, Fn: func(_ context.Context, c *agentCtx, ev Event, o out) { fn(c, ev, o) }}
}

// doOn narrows an action to one event type: for any other it does nothing.
func doOn[E Event](name string, fn func(c *agentCtx, ev E, o out)) action {
	return do(name, func(c *agentCtx, ev Event, o out) {
		if e, ok := ev.(E); ok {
			fn(c, e, o)
		}
	})
}

// emit is an action that only emits.
func emit(name string, fs ...Effect) action {
	return do(name, func(_ *agentCtx, _ Event, o out) {
		for _, f := range fs {
			o.Emit(f)
		}
	})
}

// reply answers a call at once, unless there is none: an event the machine
// raised for itself has no caller.
func reply(o out, call CallID, value any, err error) {
	if call != 0 {
		o.Emit(Reply{Call: call, Value: value, Err: err})
	}
}

// deferCall answers call later: it waits in slot, and in c.Deferred, the
// calls owed an answer.
func deferCall(c *agentCtx, o out, slot *CallID, call CallID) {
	if call == 0 {
		return
	}
	*slot = call
	c.Deferred = append(c.Deferred, call)
	o.Emit(Defer{Call: call})
}

// answer answers the call waiting in slot, if any.
func answer(c *agentCtx, o out, slot *CallID, value any, err error) {
	reply(o, takeCall(c, slot), value, err)
}

// takeCall takes the call waiting in slot off what is owed, unanswered: its
// caller gave up, or the event it is handed on to answers it.
func takeCall(c *agentCtx, slot *CallID) CallID {
	call := *slot
	*slot = 0
	if call != 0 {
		c.Deferred = slices.DeleteFunc(slices.Clone(c.Deferred), func(d CallID) bool { return d == call })
	}
	return call
}

func record(o out, t api.EventType) { o.Emit(Record{Type: t}) }

// note adds detail, if there is any, to the reason state.db records, when
// the action is the Activity region's: MoveOf takes only its notes.
func note(o out, detail string) {
	if detail != "" {
		o.Note(detail)
	}
}

// tellBlockers asks for the notice of the ticket's blockers going from none
// to some or back, unless the agent was told so already or is being told.
// It reports whether it asked.
func tellBlockers(c *agentCtx, ev BlockersChanged, o out) bool {
	if ev.Any == c.BlockedTelling {
		return false
	}
	c.BlockedTelling = ev.Any
	n := NoticeUnblocked
	if ev.Any {
		n = NoticeBlocked
	}
	o.Emit(Notify{Notice: n, Detail: ev.Notice})
	return true
}

// networkOver ends an outage: the harness's API answered.
func networkOver(c *agentCtx) { c.NetworkSince, c.NetworkTries = time.Time{}, 0 }

// networkDown notes an outage from when it was first seen.
func networkDown(c *agentCtx, at time.Time) {
	if c.NetworkSince.IsZero() {
		c.NetworkSince = at
	}
}

// networkDelay is how long the tries-th failure in a row waits: from half of
// a delay that doubles to all of it, by jitter, in whole milliseconds, as
// state.db keeps it.
func (p *Policy) networkDelay(tries int, jitter float64) time.Duration {
	d := p.NetworkFirst
	for ; tries > 1 && d < p.NetworkMax; tries-- {
		d *= 2
	}
	d = min(d, p.NetworkMax)
	return (d/2 + time.Duration(jitter*float64(d/2))).Truncate(time.Millisecond)
}

// turnWorked resets the recovery count on a completed turn. A turn that
// ended any way but for the network shows its outage over.
// turnShown records whether the turn under way is shown to be one, and stops
// its EmptyTurnAfter timer either way: once shown, a turn is watched for
// going quiet (StallDue), not for being none.
func turnShown(c *agentCtx, o out, is bool) {
	c.TurnShown = is
	if c.armed(GenEmptyTurn) {
		c.Gens.Disarm(GenEmptyTurn)
		o.Emit(StopTimer{Name: TimerEmptyTurn})
	}
}

func turnWorked(c *agentCtx, ev TurnEnded) {
	if ev.Cause != harness.FailureNetwork {
		networkOver(c)
	}
	if ev.Outcome == harness.TurnCompleted {
		c.Recoveries = 0
	}
}

// emitRecover asks the owner's recovery for a Resume or a GiveUp, which it
// is then owed.
func emitRecover(c *agentCtx, o out) {
	c.Recovering = true
	o.Emit(Recover{})
}

// emitDeliver asks for a delivery to the running conversation.
func emitDeliver(c *agentCtx, o out) { o.Emit(Deliver{Gen: genOrNone(c, GenConv)}) }

// emitSteer asks for a steer into the running conversation's turn.
func emitSteer(c *agentCtx, o out) { o.Emit(Steer{Gen: genOrNone(c, GenConv)}) }

// genOrNone is name's current generation, or 0, which is never issued.
func genOrNone(c *agentCtx, name GenName) int {
	g, _ := c.Gens.Gen(name)
	return g
}

func consumeDecl(c *agentCtx) { c.Decl, c.Summary = DeclNone, "" }

// emitFinish carries out the agent's done: the Finish takes the
// declaration, so nothing issues a second while its outcome is owed.
func emitFinish(c *agentCtx, o out) {
	o.Emit(Finish{Summary: c.Summary})
	consumeDecl(c)
	c.FinishOwed = true
}

// endAttach ends an attach under way, once it is answered, given up or
// overtaken.
func endAttach(c *agentCtx) {
	c.Gens.Disarm(GenAttach)
	c.NoResume, c.AttachAbandoned, c.HandingOver, c.AttachNow = false, false, false, false
}

// leaseOf is whose lease a hand-back lets go: none for one the machine
// raised for itself.
func leaseOf(ev HandBack) string {
	if ev.Raised {
		return ""
	}
	return ev.Holder
}

// releaseLease lets holder's lease go, if there is one to name.
func releaseLease(c *agentCtx, o out, holder string) {
	c.Lease = false
	if holder != "" {
		o.Emit(ReleaseLease{Holder: holder})
	}
}

// leaf names an Activity leaf's entry and exit, which keep Since: it moves
// only when the leaf does, not on a return to the same leaf, so the
// scheduler's park order goes by how long the agent has waited in it. Every
// Activity move kicks the scheduler.
type leaf struct{ s State }

func (l leaf) entry() action {
	return do("entered "+l.s.String(), func(c *agentCtx, ev Event, o out) {
		if c.left != l.s {
			c.Since = ev.at()
		}
		c.left = 0
		o.Emit(KickScheduler{})
	})
}

func (l leaf) exit() action {
	return do("left "+l.s.String(), func(c *agentCtx, _ Event, _ out) { c.left = l.s })
}

var (
	spawned = do("pump the conversation", func(c *agentCtx, ev Event, o out) {
		c.Since = ev.at()
		o.Emit(PumpConv{Gen: c.Gens.Arm(GenConv)})
	})

	leaveLive = do("stop live timers", func(c *agentCtx, _ Event, o out) {
		if c.armed(GenRedeliver) {
			c.Gens.Disarm(GenRedeliver)
			o.Emit(StopTimer{Name: TimerRedeliver})
		}
		c.Gens.Disarm(GenRepos)
	})

	kick = emit("kick the scheduler", KickScheduler{})

	// The Turn region's actions.

	// A turn holds a slot by itself, so it spends one a hand-back carried:
	// carried past the turn, nothing that ends it would give it back. A
	// message noted while a settle it overtook waited goes at this turn's
	// end, as does one an exit overtook (it is requeued).
	turnBegan = do("turn began", func(c *agentCtx, _ Event, _ out) {
		c.PersonIn, c.HoldsSlot, c.Waiting = false, false, false
		c.Yielding, c.RefusedAt = false, time.Time{}
		c.Begun = true
	})
	turnSince = do("time the turn", func(c *agentCtx, ev Event, _ out) { c.TurnSince = ev.at() })
	// A turn nothing was sent into has EmptyTurnAfter to show it is one.
	armEmptyTurn = do("give the turn time to show itself", func(c *agentCtx, ev Event, o out) {
		if c.TurnShown || c.Policy.EmptyTurnAfter <= 0 {
			return
		}
		o.Emit(StartTimer{Name: TimerEmptyTurn, At: ev.at().Add(c.Policy.EmptyTurnAfter), Gen: c.Gens.Arm(GenEmptyTurn)})
	})
	shown    = do("the turn is one", func(c *agentCtx, _ Event, o out) { turnShown(c, o, true) })
	turnOver = do("the turn is over", func(c *agentCtx, _ Event, o out) { turnShown(c, o, false) })
	// noteBefore keeps the Between leaf a turn's start left, for a dropped
	// turn to go back to. A wait on the harness's API goes back to idle: its
	// retry went as it was left.
	noteBefore = do("note what it was doing", func(c *agentCtx, _ Event, _ out) {
		switch {
		case betweenLeaf(c.left):
			c.Before = c.left
		case c.left == LimitWait || c.left == NetworkWait:
			c.Before = Idle
		}
	})
	dropEmpty = do("drop the turn", func(c *agentCtx, ev Event, o out) {
		o.Raise(DropTurn{When: When{At: ev.at()}, Why: "nothing sent into it and nothing shown in " + c.Policy.EmptyTurnAfter.String()})
	})
	dropInterrupted = do("drop the turn", func(_ *agentCtx, ev Event, o out) {
		o.Raise(DropTurn{When: When{At: ev.at()}, Why: "interrupted, with nothing shown", Interrupt: true})
	})
	noteDrop   = doOn("say why", func(_ *agentCtx, ev DropTurn, o out) { note(o, ev.Why) })
	forgetTurn = doOn("have the conversation forget it", func(c *agentCtx, ev DropTurn, o out) {
		o.Emit(ForgetTurn{Gen: genOrNone(c, GenConv), Interrupt: ev.Interrupt})
	})
	leaveSettle = do("drop the settle", func(c *agentCtx, _ Event, _ out) { c.Gens.Disarm(GenSettle) })
	noteWaiting = do("note a message", func(c *agentCtx, _ Event, _ out) { c.Waiting = true })
	slotTaken   = do("slot taken", func(c *agentCtx, _ Event, o out) { c.HoldsSlot = false; turnShown(c, o, true) })
	// A carried slot given back is free for the queue: the scheduler looks
	// again, as nothing else that frees it would.
	slotGivenBack = do("slot given back", func(c *agentCtx, _ Event, o out) {
		if c.HoldsSlot {
			c.HoldsSlot = false
			o.Emit(KickScheduler{})
		}
	})
	convGone = do("conversation gone", func(c *agentCtx, _ Event, o out) {
		c.Gens.Disarm(GenConv)
		c.Waiting, c.HoldsSlot = false, false
		o.Emit(Requeue{})
	})
	requestYield = do("request a safe stop", func(c *agentCtx, _ Event, o out) {
		c.Yielding = true
		o.Emit(Steer{Gen: genOrNone(c, GenConv), Yield: true})
	})
	interrupt    = emit("interrupt", Interrupt{})
	steer        = do("steer", func(c *agentCtx, _ Event, o out) { emitSteer(c, o) })
	deliver      = do("deliver", func(c *agentCtx, _ Event, o out) { emitDeliver(c, o) })
	queueForSlot = emit("queue for a slot", QueueForSlot{})

	loadFacts = doOn("load the settle facts", func(c *agentCtx, ev TurnEnded, o out) {
		gen := c.Gens.Arm(GenSettle)
		turnWorked(c, ev)
		// A wait takes precedence over mail and ticket facts. Settle it in
		// this step so an immediate harness exit cannot overtake the wait.
		if ev.Outcome == harness.TurnFailed && ev.Cause.Waits() {
			o.Raise(SettleFacts{When: ev.When, Gen: gen, Outcome: ev.Outcome, Cause: ev.Cause, Text: ev.Text, Jitter: ev.Jitter})
			return
		}
		o.Emit(LoadSettleFacts{Gen: gen, Outcome: ev.Outcome, Text: ev.Text})
	})

	// A completed turn shows the harness works again after a recovery; a
	// failed one doesn't (a resume that can't find its session reports one
	// just before it exits, and counting that as working would resume the
	// agent for ever).
	resetRecoveries = doOn("reset the recoveries", func(c *agentCtx, ev TurnEnded, _ out) { turnWorked(c, ev) })

	// delivered ends the run of nudges, unless it was only nudges, or the
	// kick-off: no run came before it, and one may have begun since.
	delivered = doOn("count the delivery", func(c *agentCtx, ev Delivered, _ out) {
		if !ev.Nudges && !ev.KickOff {
			c.Nudges = 0
		}
	})

	settled = doOn("settle", func(c *agentCtx, ev SettleFacts, o out) {
		ev.Pending = ev.Pending || c.Waiting
		c.Waiting = false
		o.Raise(Settle{SettleFacts: ev})
	})

	// The Activity region's actions.

	declare = doOn("declare", func(c *agentCtx, ev Declare, _ out) { c.Decl, c.Summary = ev.Decl, ev.Summary })

	finishBegun = do("finish", func(c *agentCtx, ev Event, o out) {
		emitFinish(c, o)
		o.Raise(FinishBegun{When{At: ev.at()}})
	})

	// nothingOwed is an ended agent: no recovery is owed to it.
	nothingOwed = do("owe nothing", func(c *agentCtx, _ Event, _ out) { c.Recovering = false })

	// runEnd is the agent's end, asked for once: Ended is never left.
	runEnd = emit("run the end", RunEnd{})

	// dropRecovery is a recovery's Resume or GiveUp the agent can't take
	// now: the recovery is spent, and what refused it owes the next one.
	dropRecovery = do("drop the recovery", func(c *agentCtx, _ Event, _ out) { c.Recovering = false })

	finishOver = do("finish over", func(c *agentCtx, _ Event, _ out) { c.FinishOwed = false })

	recoverAgain = do("recover", func(c *agentCtx, _ Event, o out) { emitRecover(c, o) })

	consume = do("consume the declaration", func(c *agentCtx, _ Event, _ out) { consumeDecl(c) })

	limitReset   = emit("notify of the reset", Notify{Notice: NoticeLimitReset})
	networkRetry = emit("notify of the cut turn", Notify{Notice: NoticeNetworkRetry})
	retryLater   = doOn("retry later", func(c *agentCtx, ev Settle, o out) {
		networkDown(c, ev.At)
		c.NetworkTries++
		c.NetworkRetryAt = ev.At.Add(c.Policy.networkDelay(c.NetworkTries, ev.Jitter))
		note(o, ev.Text)
	})
	retryOver   = do("drop the retry", func(c *agentCtx, _ Event, _ out) { c.NetworkRetryAt = time.Time{} })
	networkLost = do("note the outage", func(c *agentCtx, ev Event, _ out) { networkDown(c, ev.at()) })
	answered    = doOn("end an outage", func(c *agentCtx, ev Progress, _ out) {
		if ev.Answered {
			networkOver(c)
		}
	})
	turnFailed = doOn("tell the user it failed", func(c *agentCtx, ev Settle, o out) {
		consumeDecl(c)
		note(o, ev.Text)
		o.Emit(TellUser{Note: UserTurnFailed, Detail: ev.Text})
	})
	reviewPrompt = doOn("prompt the reviewer for a verdict", func(c *agentCtx, ev Settle, o out) {
		consumeDecl(c)
		o.Emit(Nudge{Gen: genOrNone(c, GenConv), Count: ev.ReviewPrompts + 1, Text: ev.ReviewText, ReviewCount: ev.ReviewPrompts + 1})
	})
	reviewExhausted = doOn("end a reviewer that ignored its verdict prompts", func(c *agentCtx, ev Settle, o out) {
		consumeDecl(c)
		o.Raise(End{When: ev.When, Forced: true, Reason: "the reviewer did not record a verdict after its verdict prompts", Keep: true})
	})
	nudge = do("nudge", func(c *agentCtx, _ Event, o out) {
		consumeDecl(c)
		if c.Yielding {
			o.Emit(Notify{Notice: NoticeContinue})
			emitDeliver(c, o)
			return
		}
		c.Nudges++
		o.Emit(Nudge{Gen: genOrNone(c, GenConv), Count: c.Nudges})
	})
	nudgedOut = do("tell the user it's stalled", func(c *agentCtx, _ Event, o out) {
		consumeDecl(c)
		o.Emit(TellUser{Note: UserNudgedOut})
	})
	stallTell = doOn("tell the user it's quiet", func(_ *agentCtx, ev StallDue, o out) {
		note(o, ev.After.String())
		o.Emit(TellUser{Note: UserStalled, Detail: ev.After.String(), Tool: ev.Tool})
	})

	exited = doOn("tell the user, recover", func(c *agentCtx, ev HarnessExited, o out) {
		detail := strconv.Itoa(ev.Code)
		if ev.Err != "" {
			detail += ": " + ev.Err
		}
		// "exit 0" says it all, unless there is an error.
		if ev.Code != 0 || ev.Err != "" {
			o.Note(detail)
		}
		o.Emit(TellUser{Note: UserExited, Detail: detail})
		emitRecover(c, o)
	})

	joinedQuit = doOn("joined session gone", func(c *agentCtx, ev HarnessExited, o out) {
		c.SessionGone, c.JoinedGen = true, 0
		o.Emit(Record{Type: api.EventJoinedExit, Exit: ev.Code})
	})

	endCleanup = do("clean up", func(c *agentCtx, ev Event, o out) {
		why, keep := c.EndReason, c.EndKeeps
		if e, ok := ev.(End); ok {
			why, keep = e.Reason, e.Keep
		}
		note(o, why)
		o.Emit(Cleanup{KeepWorktrees: keep})
		o.Emit(Record{Type: api.EventFinished, Why: why})
	})

	giveUp = doOn("give up", func(c *agentCtx, ev GiveUp, o out) {
		c.Recovering = false
		note(o, ev.Why)
		o.Emit(Cleanup{KeepWorktrees: ev.Keep})
		o.Emit(Record{Type: api.EventReleased, Why: ev.Why, LeaveTicket: ev.LeaveTicket})
	})

	// attachedAtRestart takes on the lease a restored agent's record holds,
	// which the daemon took and stopped before it moved the agent.
	attachedAtRestart = doOn("take the lease on", func(c *agentCtx, ev Restored, o out) {
		c.Holder, c.Lease = ev.Holder, true
		note(o, ev.Holder)
	})

	// giveUpRecovery is a recovery past the limit: counted, and given up.
	giveUpRecovery = doOn("give up", func(c *agentCtx, ev Resume, o out) {
		c.Recoveries++
		o.Raise(GiveUp{When: ev.When, Why: fmt.Sprintf("its harness died %d times in a row", c.Recoveries)})
	})

	resume = doOn("resume the conversation", func(c *agentCtx, ev Resume, o out) {
		if ev.Recovery {
			c.Recoveries++
		}
		c.Resuming, c.Recovering, c.AdoptOnly = true, false, ev.AdoptOnly
		o.Emit(ResumeConv{Gen: c.Gens.Arm(GenConv), Note: ev.Note, Adopt: true, AdoptOnly: ev.AdoptOnly})
	})

	// A conversation that comes up pays for a death before it: the owner's
	// recovery, if still to come, finds the agent running and is dropped.
	resumedLive = do("resumed", func(c *agentCtx, ev Event, o out) {
		c.Resuming, c.AdoptOnly, c.Recovering = false, false, false
		// The new conversation's session is its own: a person may be in it
		// only if it was taken back as it ran, and nobody joined it yet.
		adopted := false
		if e, ok := ev.(Resumed); ok {
			adopted = e.Adopted
			c.Adopted, c.Joined, c.SessionGone = e.Adopted, false, false
		}
		o.Emit(Record{Type: api.EventResumed, Adopted: adopted})
	})

	// deliverResumed delivers to a conversation that has come up. One taken
	// back mid-turn is in that turn from this step on, so nothing takes it
	// for an agent between turns until its own TurnStarted comes: a message
	// is steered into the turn, or waits for its end.
	deliverResumed = doOn("deliver, or go on with its turn", func(c *agentCtx, ev Resumed, o out) {
		if !ev.InTurn {
			emitDeliver(c, o)
			return
		}
		o.Raise(TurnStarted{Conv: Conv{When: ev.When, Gen: ev.Gen}, Refining: ev.Refining})
		o.Raise(Tell{When: ev.When})
	})

	resumedHandBack = do("resumed for the hand-back", func(c *agentCtx, ev Event, o out) {
		c.Resuming, c.AdoptOnly, c.Recovering = false, false, false
		c.HoldsSlot, c.Holder, c.Joined, c.Adopted, c.SessionGone = true, "", false, false, false
		was := ""
		if e, ok := ev.(Resumed); ok {
			was = e.ConversationWas
		}
		note(o, c.HandBackWhy)
		o.Emit(Record{Type: api.EventHandedBack, Why: c.HandBackWhy, Outcome: OutcomeResumed, ConversationWas: was})
		c.HandBackWhy = ""
		o.Emit(Notify{Notice: NoticeHandBack})
		emitDeliver(c, o)
		answer(c, o, &c.Pending.HandBack, OutcomeResumed, nil)
	})

	resumeFailedAttached = doOn("tell the user, recover", func(c *agentCtx, ev ResumeFailed, o out) {
		c.Resuming, c.AdoptOnly = false, false
		c.Gens.Disarm(GenConv)
		note(o, ev.Err)
		o.Emit(TellUser{Note: UserResumeFailed, Detail: ev.Err})
		emitRecover(c, o)
		answer(c, o, &c.Pending.HandBack, nil, fmt.Errorf("%w: %s", ErrResumeFailed, ev.Err))
	})

	// letGo lets go of a conversation that came up as the daemon stops, or
	// stops it for an end.
	letGo = do("let go", func(c *agentCtx, _ Event, o out) {
		c.Resuming, c.AdoptOnly = false, false
		answer(c, o, &c.Pending.HandBack, nil, ErrStopping)
		if o.Is(Ending) {
			o.Emit(StopConv{Force: true})
			return
		}
		o.Emit(Shutdown{})
	})

	// stopLanded stops a conversation whose resume landed once the agent
	// had ended.
	stopLanded = do("stop it", func(c *agentCtx, _ Event, o out) {
		c.Gens.Disarm(GenConv)
		c.Resuming, c.AdoptOnly = false, false
		o.Emit(StopConv{Force: true})
	})

	dropConv = do("drop the conversation", func(c *agentCtx, _ Event, _ out) { c.Gens.Disarm(GenConv); c.Resuming, c.AdoptOnly = false, false })

	resumeStopped = do("answer the hand-back", func(c *agentCtx, _ Event, o out) {
		c.Resuming, c.AdoptOnly = false, false
		c.Gens.Disarm(GenConv)
		answer(c, o, &c.Pending.HandBack, nil, ErrStopping)
	})

	resumeFailed = doOn("give up", func(c *agentCtx, ev ResumeFailed, o out) {
		c.Resuming, c.AdoptOnly = false, false
		c.Gens.Disarm(GenConv)
		note(o, ev.Err)
		o.Emit(Cleanup{KeepWorktrees: ev.Keep})
		o.Emit(Record{Type: api.EventReleased, Why: ev.Err})
	})

	finished = do("end done", func(c *agentCtx, ev Event, o out) {
		c.FinishOwed = false
		if c.HandBack != nil {
			releaseLease(c, o, leaseOf(*c.HandBack))
			o.Emit(Record{Type: api.EventHandedBack, Why: c.HandBack.Why, Outcome: OutcomeFinished})
		}
		answer(c, o, &c.Pending.HandBack, OutcomeFinished, nil)
		c.HandBack = nil
		o.Raise(End{When: When{At: ev.at()}, Reason: EndFinished})
	})

	finishFailed = doOn("tell the agent done failed", func(c *agentCtx, ev FinishFailed, o out) {
		c.FinishOwed = false
		o.Emit(Notify{Notice: NoticeDoneFailed, Detail: ev.Err})
		o.Raise(Tell{When: ev.When})
	})

	// A hand-back's finish failed: it carries on as the hand-back it was,
	// with nothing declared.
	finishFailedHandBack = doOn("hand back without done", func(c *agentCtx, ev FinishFailed, o out) {
		c.FinishOwed = false
		o.Emit(Notify{Notice: NoticeDoneFailed, Detail: ev.Err})
		// Its holder's still: a resume lets the lease go, a refusal keeps it.
		hb := *c.HandBack
		hb.When = ev.When
		// The hand-back raised again answers its call.
		c.HandBack = nil
		takeCall(c, &c.Pending.HandBack)
		o.Raise(hb)
	})

	blockers = doOn("tell the agent", func(c *agentCtx, ev BlockersChanged, o out) {
		if tellBlockers(c, ev, o) {
			o.Raise(Tell{When: ev.When})
		}
	})

	syncRepos  = do("make worktrees", func(c *agentCtx, _ Event, o out) { o.Emit(SyncWorktrees{Gen: c.Gens.Arm(GenRepos)}) })
	reposAgain = do("sync again after", func(c *agentCtx, _ Event, _ out) { c.ReposAgain = true })
	// A hand-over that comes in after the end took a lease nobody will
	// hand back: let go of, as the end let go of the attach's.
	staleHandOver = doOn("let its lease go", func(_ *agentCtx, ev HandOverReady, o out) {
		if ev.Holder != "" {
			o.Emit(ReleaseLease{Holder: ev.Holder})
		}
	})
	reposSynced = doOn("tell the agent", func(c *agentCtx, ev WorktreesSynced, o out) {
		c.Gens.Disarm(GenRepos)
		if c.ReposAgain {
			// Repos added during it are the next sync's, which starts now:
			// this one's notice stays current.
			c.ReposAgain = false
			o.Emit(SyncWorktrees{Gen: c.Gens.Arm(GenRepos)})
		}
		if ev.Notice == "" {
			return // nothing was added
		}
		o.Emit(Notify{Notice: NoticeRepos, Detail: ev.Notice})
		o.Raise(Tell{When: ev.When})
	})

	blockersTold = doOn("record it told", func(c *agentCtx, ev BlockersTold, _ out) { c.BlockedTold = ev.Any })

	// A dead agent's blockers are told of with its resume: the notice waits
	// in its inbox.
	blockersQueued = doOn("queue the notice", func(c *agentCtx, ev BlockersChanged, o out) { tellBlockers(c, ev, o) })

	redeliver     = do("redeliver", func(c *agentCtx, _ Event, o out) { c.Gens.Disarm(GenRedeliver); emitDeliver(c, o) })
	dropRedeliver = do("drop the redelivery", func(c *agentCtx, _ Event, _ out) { c.Gens.Disarm(GenRedeliver) })

	heldInSession = doOn("retry later", func(c *agentCtx, ev DeliveryHeld, o out) {
		if ev.Unsubmitted {
			// Not tried again: no turn spends a slot a hand-back carried.
			c.HoldsSlot = false
			return
		}
		if c.armed(GenRedeliver) {
			return
		}
		// From when the delivery saw it held, not from now.
		o.Emit(StartTimer{Name: TimerRedeliver, At: ev.At.Add(c.Policy.HeldRetry), Gen: c.Gens.Arm(GenRedeliver)})
	})
	unsubmitted = doOn("tell the user it didn't take a message", func(c *agentCtx, ev DeliveryUnsubmitted, o out) {
		// Stalled until someone looks: no turn spends a carried slot.
		c.HoldsSlot = false
		note(o, ev.Err)
		o.Emit(TellUser{Note: UserUnsubmitted, Detail: ev.Err})
	})
)

// The attach's actions.
var (
	attachJoin = doOn("join", func(c *agentCtx, ev Attach, o out) {
		c.Holder, c.Joined, c.SessionGone, c.Lease = ev.Holder, true, false, ev.LeaseTaken
		note(o, ev.Holder)
		o.Emit(Dequeue{})
		o.Emit(Record{Type: api.EventAttaching, Holder: ev.Holder, Now: ev.Now})
		if ev.Now {
			o.Emit(Interrupt{})
		}
		o.Emit(Record{Type: api.EventAttached, Holder: ev.Holder, Now: ev.Now})
		reply(o, ev.Call, AttachDone{Join: true}, nil)
	})

	attachBegin = doOn("stop for the attach", func(c *agentCtx, ev Attach, o out) {
		c.Holder, c.NoResume, c.AttachAbandoned, c.AttachNow = ev.Holder, ev.NoResume, false, ev.Now
		c.Gens.Arm(GenAttach)
		deferCall(c, o, &c.Pending.Attach, ev.Call)
		o.Emit(Dequeue{})
		o.Emit(Record{Type: api.EventAttaching, Holder: ev.Holder, Now: ev.Now})
		if ev.Now {
			o.Emit(Interrupt{})
		}
		o.Emit(StopConv{WaitForTurn: ev.WaitForTurn})
	})

	attachRefuse = doOn("refuse", func(c *agentCtx, ev Attach, o out) {
		v := classifyAttach(c, ev, o)
		if ev.LeaseTaken {
			o.Emit(ReleaseLease{Holder: ev.Holder})
		}
		reply(o, ev.Call, nil, attachRefusal[v])
		if v == attachParked {
			o.Emit(QueueForSlot{})
		}
	})

	attachGivenUp = do("note the attach given up", func(c *agentCtx, _ Event, _ out) {
		// The caller is gone: nothing waits for an answer.
		c.AttachAbandoned = true
		takeCall(c, &c.Pending.Attach)
	})

	handOver = do("take the lease", func(c *agentCtx, _ Event, o out) {
		gen, _ := c.Gens.Gen(GenAttach)
		c.HandingOver, c.Lease = true, true
		o.Emit(HandOver{Gen: gen, Holder: c.Holder, Rotate: !c.NoResume})
	})

	dropAttach = do("drop the attach", func(c *agentCtx, _ Event, _ out) { endAttach(c) })

	handBackAbandoned = do("hand back", func(c *agentCtx, ev Event, o out) {
		o.Raise(HandBack{When: When{At: ev.at()}, Raised: true, Why: "the attach was given up before its TUI started", SessionGone: true})
	})

	handBackFailed = doOn("hand back", func(c *agentCtx, ev HandOverFailed, o out) {
		o.Raise(HandBack{When: ev.When, Raised: true, Why: "the attach failed: " + ev.Err, SessionGone: true})
	})

	attachedRecord = do("record", func(c *agentCtx, _ Event, o out) {
		note(o, c.Holder)
		o.Emit(Record{Type: api.EventAttached, Holder: c.Holder, Now: c.AttachNow})
	})
	released = do("let go", func(c *agentCtx, _ Event, o out) {
		note(o, c.Holder)
		o.Emit(Record{Type: api.EventAttached, Holder: c.Holder, Released: true})
		releaseLease(c, o, c.Holder)
	})

	handedOver = doOn("answer the attach", func(c *agentCtx, ev HandOverReady, o out) {
		answer(c, o, &c.Pending.Attach, AttachDone{Released: c.NoResume, Token: ev.Token}, nil)
		endAttach(c)
	})

	handOverFailed = do("answer the attach", func(c *agentCtx, _ Event, o out) {
		releaseLease(c, o, c.Holder)
		answer(c, o, &c.Pending.Attach, nil, ErrHandOverFailed)
		endAttach(c)
	})
)

// The hand-back's actions.
var (
	handBackRefuse = doOn("refuse", func(c *agentCtx, ev HandBack, o out) {
		switch classifyHandBack(c, ev, o) {
		case handBackStopping:
			reply(o, ev.Call, nil, ErrStopping)
			return
		case handBackNotYours, handBackNotAttached:
			// A live agent nobody attached: the caller's lease is gone, or
			// never was.
			reply(o, ev.Call, nil, ErrNotAttached)
			return
		}
		releaseLease(c, o, leaseOf(ev))
		reply(o, ev.Call, OutcomeEnded, nil)
	})

	handBackFinish = doOn("finish", func(c *agentCtx, ev HandBack, o out) {
		hb := ev
		c.HandBack = &hb
		deferCall(c, o, &c.Pending.HandBack, ev.Call)
		emitFinish(c, o)
		o.Raise(FinishBegun{ev.When})
	})

	rejoin = doOn("rejoin", func(c *agentCtx, ev HandBack, o out) {
		// A turn that runs on holds the slot itself: one carried past its
		// end would never be given back.
		inTurn := o.Is(Turning)
		releaseLease(c, o, leaseOf(ev))
		c.HoldsSlot, c.Holder = !inTurn, ""
		note(o, ev.Why)
		o.Emit(Record{Type: api.EventHandedBack, Why: ev.Why, Outcome: OutcomeResumed})
		o.Emit(Notify{Notice: NoticeHandBack})
		if inTurn {
			emitSteer(c, o)
		} else {
			emitDeliver(c, o)
		}
		reply(o, ev.Call, OutcomeResumed, nil)
	})

	resumeHandBack = doOn("resume the conversation", func(c *agentCtx, ev HandBack, o out) {
		c.HandBackWhy = ev.Why
		deferCall(c, o, &c.Pending.HandBack, ev.Call)
		c.JoinedGen = 0
		if gen, up := c.Gens.Gen(GenConv); up {
			o.Emit(Requeue{})
			if c.Joined && !c.SessionGone {
				c.JoinedGen = gen
			}
		}
		releaseLease(c, o, leaseOf(ev))
		c.Resuming = true
		o.Emit(ResumeConv{Gen: c.Gens.Arm(GenConv)})
	})
)

// The Lifecycle region's actions.
var (
	ending = doOn("stop for good", func(c *agentCtx, ev End, o out) {
		c.EndReason, c.EndKeeps = ev.Reason, ev.Keep
		o.Emit(RevokeMerge{})
		if c.Lease {
			releaseLease(c, o, c.Holder)
		}
		if convUp(c) {
			o.Emit(StopConv{Force: ev.Forced, Grace: ev.Grace, Ending: true})
		}
		answer(c, o, &c.Pending.Attach, nil, ErrNotLive)
		answer(c, o, &c.Pending.HandBack, OutcomeEnded, nil)
		endAttach(c)
		c.HandBack, c.HoldsSlot, c.ParkStopping = nil, false, false
	})

	// A daemon stop gives up an attach still waiting for its conversation to
	// stop. One whose lease is being taken (the conversation has gone) goes
	// on: the conversation is already stopped, so the only way back is
	// through the person's TUI. Its HandOverReady lands in Stopping, and the
	// next daemon adopts the attached agent.
	stopping = do("let go", func(c *agentCtx, _ Event, o out) {
		if !c.HandingOver {
			answer(c, o, &c.Pending.Attach, nil, ErrStopping)
			endAttach(c)
		}
		if convUp(c) {
			o.Emit(Shutdown{})
		}
	})

	parking = do("stop to park", func(c *agentCtx, ev Event, o out) {
		c.ParkStopping, c.ParkedAt = true, ev.at()
		o.Emit(StopConv{Grace: c.Policy.ParkGrace})
	})

	cutTurn = do("interrupt, stop to park", func(c *agentCtx, ev Event, o out) {
		c.ParkStopping, c.ParkedAt = true, ev.at()
		o.Emit(StopConv{Interrupt: true, Grace: c.Policy.ParkGrace})
	})

	// turnCut has the agent told, with its next slot, that its turn is there
	// to pick up.
	turnCut = emit("tell the agent, queue for a slot", Notify{Notice: NoticeTurnCut}, QueueForSlot{})

	// A drain asks again and again while a person is in the session: only
	// the first refusal is news.
	parkRefused = do("keep live", func(c *agentCtx, ev Event, o out) {
		if c.RefusedAt.IsZero() {
			record(o, api.EventParkRefused)
		}
		// Refused in its turn, it may be parked once that has ended.
		c.PersonIn, c.RefusedAt = o.Is(NoTurn), ev.at()
		c.ParkStopping, c.ParkedAt = false, time.Time{}
	})

	// pausedDead parks an agent with no process to stop. The slot it carried
	// from a turn before a restart is given back: it is resumed only once one
	// is free, and would wait for its own.
	pausedDead = do("mark parked", func(c *agentCtx, ev Event, _ out) { c.ParkedAt, c.HoldsSlot = ev.at(), false })

	unparked     = do("unparked", func(c *agentCtx, _ Event, _ out) { c.ParkedAt = time.Time{} })
	unmarkParked = do("unmark parked", func(c *agentCtx, _ Event, _ out) { c.ParkedAt = time.Time{} })
	parkOver     = do("park over", func(c *agentCtx, _ Event, _ out) { c.ParkStopping = false })

	parked = do("record", func(c *agentCtx, _ Event, o out) {
		// The Activity region's move out of an unfinished turn is this same
		// step's, so the configuration doesn't show it yet.
		cut := stoppedMidTurn(c, o)
		c.ParkStopping = false
		leaf := State(0)
		for _, s := range o.Configuration() {
			if _, ok := persisted[s]; ok {
				leaf = s
			}
		}
		if cut {
			leaf = Idle
		}
		o.Emit(Record{Type: api.EventParked, State: persisted[leaf]})
	})

	// unpark leaves the agent marked parked until its resume lands: one
	// that fails, or that a daemon stop overtakes, leaves it parked, for the
	// next try or the next daemon.
	unpark = do("resume the conversation", func(c *agentCtx, _ Event, o out) {
		c.Resuming = true
		o.Emit(ResumeConv{Gen: c.Gens.Arm(GenConv), Adopt: true})
	})
)
