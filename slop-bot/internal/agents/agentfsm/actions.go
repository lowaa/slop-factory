package agentfsm

import (
	"context"
	"strconv"

	"github.com/lowaa/go-fsm"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

type (
	action = fsm.Action[State, Event, *agentCtx, Effect]
	out    = fsm.Out[State, Event, Effect]
)

// AttachDone is what an attach that went ahead is answered with.
type AttachDone struct {
	Join     bool
	Released bool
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

// reply answers a call, unless there is none: an event the machine raised
// for itself has no caller.
func reply(o out, call CallID, value any, err error) {
	if call != 0 {
		o.Emit(Reply{Call: call, Value: value, Err: err})
	}
}

func record(o out, t api.EventType) { o.Emit(Record{Type: t}) }

// emitDeliver asks for a delivery to the running conversation.
func emitDeliver(c *agentCtx, o out) { o.Emit(Deliver{Gen: genOrNone(c, GenConv)}) }

// genOrNone is name's current generation, or 0, which is never issued.
func genOrNone(c *agentCtx, name GenName) int {
	g, _ := c.Gens.Gen(name)
	return g
}

func consumeDecl(c *agentCtx) { c.Decl, c.Summary = DeclNone, "" }

// endAttach ends an attach under way: answered, given up or overtaken.
func endAttach(c *agentCtx) {
	c.Gens.Disarm(GenAttach)
	c.NoResume, c.AttachAbandoned, c.HandingOver, c.Pending.Attach = false, false, false, 0
}

// releaseLease lets holder's lease go. A hand-back the machine raised for
// itself (an attach given up, or failed) has no lease to let go.
func releaseLease(o out, holder string) {
	if holder != "" {
		o.Emit(ReleaseLease{Holder: holder})
	}
}

// leaf names an Activity leaf's entry and exit, which keep Since: it moves
// only when the leaf does, as setStateIf's did, not on a move back to the
// same leaf. Every Activity move kicks the scheduler.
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
	})
	leaveSettle = do("drop the settle", func(c *agentCtx, _ Event, _ out) { c.Gens.Disarm(GenSettle) })
	noteWaiting = do("note a message", func(c *agentCtx, _ Event, _ out) { c.Waiting = true })
	slotTaken   = do("slot taken", func(c *agentCtx, _ Event, _ out) { c.HoldsSlot = false })
	convGone    = do("conversation gone", func(c *agentCtx, _ Event, o out) {
		c.Gens.Disarm(GenConv)
		c.Waiting, c.HoldsSlot = false, false
		o.Emit(Requeue{})
	})
	interrupt    = emit("interrupt", Interrupt{})
	steer        = emit("steer", Steer{})
	deliver      = do("deliver", func(c *agentCtx, _ Event, o out) { emitDeliver(c, o) })
	queueForSlot = emit("queue for a slot", QueueForSlot{})

	loadFacts = doOn("load the settle facts", func(c *agentCtx, ev TurnEnded, o out) {
		o.Emit(LoadSettleFacts{Gen: c.Gens.Arm(GenSettle), Outcome: ev.Outcome, Text: ev.Text})
		if ev.Outcome == harness.TurnCompleted {
			o.Emit(ResetRecoveries{})
		}
	})

	turnWorked = doOn("reset the recoveries", func(_ *agentCtx, ev TurnEnded, o out) {
		if ev.Outcome == harness.TurnCompleted {
			o.Emit(ResetRecoveries{})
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
		o.Emit(Finish{Summary: c.Summary})
		o.Raise(FinishBegun{When{At: ev.at()}})
	})

	recoverAgain = emit("recover", Recover{})

	consume = do("consume the declaration", func(c *agentCtx, _ Event, _ out) { consumeDecl(c) })

	turnFailed = doOn("tell the user it failed", func(c *agentCtx, ev Settle, o out) {
		consumeDecl(c)
		o.Emit(TellUser{Note: UserTurnFailed, Detail: ev.Text})
	})
	nudge     = do("nudge", func(c *agentCtx, _ Event, o out) { consumeDecl(c); o.Emit(Nudge{Gen: genOrNone(c, GenConv)}) })
	nudgedOut = do("tell the user it's stalled", func(c *agentCtx, _ Event, o out) {
		consumeDecl(c)
		o.Emit(TellUser{Note: UserNudgedOut})
	})
	stallTell = doOn("tell the user it's quiet", func(_ *agentCtx, ev StallDue, o out) {
		o.Emit(TellUser{Note: UserStalled, Detail: ev.After.String()})
	})

	exited = doOn("tell the user, recover", func(_ *agentCtx, ev HarnessExited, o out) {
		detail := strconv.Itoa(ev.Code)
		if ev.Err != "" {
			detail += ": " + ev.Err
		}
		o.Emit(TellUser{Note: UserExited, Detail: detail})
		o.Emit(Recover{})
	})

	joinedQuit = do("joined session gone", func(c *agentCtx, _ Event, o out) {
		c.SessionGone = true
		record(o, api.EventJoinedExit)
	})

	endCleanup = do("clean up", func(c *agentCtx, ev Event, o out) {
		done := c.EndDone
		if e, ok := ev.(End); ok {
			done = e.Done
		}
		o.Emit(Cleanup{})
		if done {
			record(o, api.EventFinished)
		} else {
			record(o, api.EventReleased)
		}
	})

	giveUp = do("give up", func(_ *agentCtx, _ Event, o out) {
		o.Emit(Cleanup{})
		record(o, api.EventReleased)
	})

	resume = doOn("resume the conversation", func(c *agentCtx, ev Resume, o out) {
		c.Resuming = true
		o.Emit(ResumeConv{Gen: c.Gens.Arm(GenConv), Note: ev.Note})
	})

	resumedLive = do("resumed", func(c *agentCtx, ev Event, o out) {
		c.Resuming = false
		if e, ok := ev.(Resumed); ok && e.Adopted {
			c.Adopted = true
		}
		record(o, api.EventResumed)
		emitDeliver(c, o)
	})

	resumedHandBack = do("resumed for the hand-back", func(c *agentCtx, _ Event, o out) {
		c.Resuming = false
		c.HoldsSlot, c.Holder, c.Joined, c.SessionGone = true, "", false, false
		record(o, api.EventHandedBack)
		o.Emit(Notify{Notice: NoticeHandBack})
		emitDeliver(c, o)
		reply(o, c.Pending.HandBack, OutcomeResumed, nil)
		c.Pending.HandBack = 0
	})

	resumeFailedAttached = doOn("tell the user, recover", func(c *agentCtx, ev ResumeFailed, o out) {
		c.Resuming = false
		c.Gens.Disarm(GenConv)
		o.Emit(TellUser{Note: UserResumeFailed, Detail: ev.Err})
		o.Emit(Recover{})
		reply(o, c.Pending.HandBack, nil, ErrResumeFailed)
		c.Pending.HandBack = 0
	})

	// letGo lets go of a conversation that came up as the daemon stops, or
	// stops it for an end.
	letGo = do("let go", func(c *agentCtx, _ Event, o out) {
		c.Resuming = false
		reply(o, c.Pending.HandBack, nil, ErrStopping)
		c.Pending.HandBack = 0
		if o.Is(Ending) {
			o.Emit(StopConv{Force: true})
			return
		}
		o.Emit(Shutdown{})
	})

	resumeEnded = do("drop the resume", func(c *agentCtx, _ Event, o out) {
		c.Gens.Disarm(GenConv)
		c.Resuming = false
		reply(o, c.Pending.HandBack, OutcomeEnded, nil)
		c.Pending.HandBack = 0
	})

	dropConv = do("drop the conversation", func(c *agentCtx, _ Event, _ out) { c.Gens.Disarm(GenConv); c.Resuming = false })

	resumeStopped = do("answer the hand-back", func(c *agentCtx, _ Event, o out) {
		c.Resuming = false
		c.Gens.Disarm(GenConv)
		reply(o, c.Pending.HandBack, nil, ErrStopping)
		c.Pending.HandBack = 0
	})

	resumeFailed = do("give up", func(c *agentCtx, _ Event, o out) {
		c.Resuming = false
		c.Gens.Disarm(GenConv)
		o.Emit(Cleanup{})
		record(o, api.EventReleased)
	})

	finished = do("end done", func(c *agentCtx, ev Event, o out) {
		if c.HandBack != nil {
			o.Emit(Record{Type: api.EventHandedBack, Why: c.HandBack.Why, Outcome: OutcomeFinished})
		}
		reply(o, c.Pending.HandBack, OutcomeFinished, nil)
		c.Pending.HandBack, c.HandBack = 0, nil
		o.Raise(End{When: When{At: ev.at()}, Done: true})
	})

	finishFailed = doOn("tell the agent done failed", func(c *agentCtx, ev FinishFailed, o out) {
		consumeDecl(c)
		o.Emit(Notify{Notice: NoticeDoneFailed, Detail: ev.Err})
		o.Raise(Tell{When: ev.When})
	})

	// A hand-back's finish failed: it carries on as the hand-back it was,
	// with nothing declared.
	finishFailedHandBack = doOn("hand back without done", func(c *agentCtx, ev FinishFailed, o out) {
		consumeDecl(c)
		o.Emit(Notify{Notice: NoticeDoneFailed, Detail: ev.Err})
		hb := *c.HandBack
		hb.When = ev.When
		c.HandBack, c.Pending.HandBack = nil, 0
		o.Raise(hb)
	})

	blockers = doOn("tell the agent", func(_ *agentCtx, ev BlockersChanged, o out) {
		n := NoticeUnblocked
		if ev.Any {
			n = NoticeBlocked
		}
		o.Emit(Notify{Notice: n})
		o.Raise(Tell{When: ev.When})
	})

	syncRepos   = do("make worktrees", func(c *agentCtx, _ Event, o out) { o.Emit(SyncWorktrees{Gen: c.Gens.Arm(GenRepos)}) })
	reposSynced = do("tell the agent", func(c *agentCtx, ev Event, o out) {
		c.Gens.Disarm(GenRepos)
		o.Emit(Notify{Notice: NoticeRepos})
		o.Raise(Tell{When: When{At: ev.at()}})
	})

	redeliver     = do("redeliver", func(c *agentCtx, _ Event, o out) { c.Gens.Disarm(GenRedeliver); emitDeliver(c, o) })
	dropRedeliver = do("drop the redelivery", func(c *agentCtx, _ Event, _ out) { c.Gens.Disarm(GenRedeliver) })

	heldInSession = doOn("retry later", func(c *agentCtx, ev DeliveryHeld, o out) {
		if ev.Unsubmitted || c.armed(GenRedeliver) {
			return
		}
		o.Emit(StartTimer{Name: TimerRedeliver, After: c.Policy.HeldRetry, Gen: c.Gens.Arm(GenRedeliver)})
	})
	unsubmitted = emit("tell the user it didn't take a message", TellUser{Note: UserUnsubmitted})
)

// The attach's actions.
var (
	attachJoin = doOn("join", func(c *agentCtx, ev Attach, o out) {
		c.Holder, c.Joined, c.SessionGone = ev.Holder, true, false
		o.Emit(Dequeue{})
		record(o, api.EventAttaching)
		if ev.Now {
			o.Emit(Interrupt{})
		}
		record(o, api.EventAttached)
		reply(o, ev.Call, AttachDone{Join: true}, nil)
	})

	attachBegin = doOn("stop for the attach", func(c *agentCtx, ev Attach, o out) {
		c.Holder, c.NoResume, c.AttachAbandoned = ev.Holder, ev.NoResume, false
		c.Gens.Arm(GenAttach)
		c.Pending.Attach = ev.Call
		o.Emit(Dequeue{})
		record(o, api.EventAttaching)
		if ev.Now {
			o.Emit(Interrupt{})
		}
		o.Emit(StopConv{})
		if ev.Call != 0 {
			o.Emit(Defer{Call: ev.Call})
		}
	})

	attachRefuse = doOn("refuse", func(c *agentCtx, ev Attach, o out) {
		v := classifyAttach(c, ev, o)
		reply(o, ev.Call, nil, attachRefusal[v])
		if v == attachParked {
			o.Emit(QueueForSlot{})
		}
	})

	attachGivenUp = do("note the attach given up", func(c *agentCtx, _ Event, _ out) {
		c.AttachAbandoned, c.Pending.Attach = true, 0
	})

	handOver = do("take the lease", func(c *agentCtx, _ Event, o out) {
		gen, _ := c.Gens.Gen(GenAttach)
		c.HandingOver = true
		o.Emit(HandOver{Gen: gen, Holder: c.Holder})
	})

	dropAttach = do("drop the attach", func(c *agentCtx, _ Event, _ out) { endAttach(c) })

	handBackAbandoned = do("hand back", func(c *agentCtx, ev Event, o out) {
		o.Raise(HandBack{When: When{At: ev.at()}, Holder: c.Holder, Why: "the attach was given up before its TUI started", SessionGone: true})
	})

	handBackFailed = doOn("hand back", func(c *agentCtx, ev HandOverFailed, o out) {
		o.Raise(HandBack{When: ev.When, Holder: c.Holder, Why: "the attach failed: " + ev.Err, SessionGone: true})
	})

	attachedRecord = do("record", func(_ *agentCtx, _ Event, o out) { record(o, api.EventAttached) })
	released       = do("let go", func(c *agentCtx, _ Event, o out) {
		record(o, api.EventAttached)
		releaseLease(o, c.Holder)
	})

	handedOver = do("answer the attach", func(c *agentCtx, _ Event, o out) {
		reply(o, c.Pending.Attach, AttachDone{Released: c.NoResume}, nil)
		endAttach(c)
	})

	handOverFailed = do("answer the attach", func(c *agentCtx, _ Event, o out) {
		releaseLease(o, c.Holder)
		reply(o, c.Pending.Attach, nil, ErrHandOverFailed)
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
		case handBackNotYours:
			reply(o, ev.Call, nil, ErrNotAttached)
			return
		}
		releaseLease(o, ev.Holder)
		reply(o, ev.Call, OutcomeEnded, nil)
	})

	// askStands is an ask still open from before the attach: the resumed
	// turn ends in waiting_user, not a nudge.
	askStands = func(c *agentCtx, ev HandBack) {
		if c.Decl == DeclNone && ev.OpenAsks {
			c.Decl = DeclAsk
		}
	}

	handBackFinish = doOn("finish", func(c *agentCtx, ev HandBack, o out) {
		hb := ev
		c.HandBack, c.Pending.HandBack = &hb, ev.Call
		releaseLease(o, ev.Holder)
		if ev.Call != 0 {
			o.Emit(Defer{Call: ev.Call})
		}
		o.Emit(Finish{Summary: c.Summary})
		o.Raise(FinishBegun{ev.When})
	})

	rejoin = doOn("rejoin", func(c *agentCtx, ev HandBack, o out) {
		askStands(c, ev)
		// A turn that runs on holds the slot itself: one carried past its
		// end would never be given back.
		inTurn := o.Is(Turning)
		releaseLease(o, ev.Holder)
		c.HoldsSlot, c.Holder = !inTurn, ""
		record(o, api.EventHandedBack)
		o.Emit(Notify{Notice: NoticeHandBack})
		if inTurn {
			o.Emit(Steer{})
		} else {
			emitDeliver(c, o)
		}
		reply(o, ev.Call, OutcomeResumed, nil)
	})

	resumeHandBack = doOn("resume the conversation", func(c *agentCtx, ev HandBack, o out) {
		askStands(c, ev)
		c.Pending.HandBack = ev.Call
		if ev.Call != 0 {
			o.Emit(Defer{Call: ev.Call})
		}
		if convUp(c) {
			o.Emit(Requeue{})
		}
		releaseLease(o, ev.Holder)
		c.Resuming = true
		o.Emit(ResumeConv{Gen: c.Gens.Arm(GenConv)})
	})
)

// The Lifecycle region's actions.
var (
	ending = doOn("stop for good", func(c *agentCtx, ev End, o out) {
		c.EndDone = ev.Done
		o.Emit(RevokeMerge{})
		if c.HandingOver {
			releaseLease(o, c.Holder)
		}
		if convUp(c) {
			o.Emit(StopConv{Force: ev.Forced})
		}
		reply(o, c.Pending.Attach, nil, ErrNotLive)
		reply(o, c.Pending.HandBack, OutcomeEnded, nil)
		endAttach(c)
		c.Pending, c.HandBack, c.HoldsSlot = Calls{}, nil, false
	})

	// A drain gives up an attach still waiting for its conversation to
	// stop. One whose lease is being taken (the conversation has gone) goes
	// on, as today's attach outlives its request: its HandOverReady lands
	// in Draining, and the next daemon adopts the attached agent.
	draining = do("let go", func(c *agentCtx, _ Event, o out) {
		if !c.HandingOver {
			reply(o, c.Pending.Attach, nil, ErrStopping)
			endAttach(c)
		}
		if convUp(c) {
			o.Emit(Shutdown{})
		}
	})

	parking = do("stop to park", func(c *agentCtx, _ Event, o out) {
		o.Emit(MarkParked{Parked: true})
		o.Emit(StopConv{Grace: c.Policy.ParkGrace})
	})

	parkRefused = do("keep live", func(c *agentCtx, _ Event, o out) {
		c.PersonIn = true
		o.Emit(MarkParked{Parked: false})
		record(o, api.EventParkRefused)
	})

	unmarkParked = emit("unmark parked", MarkParked{Parked: false})

	parked = do("record", func(_ *agentCtx, _ Event, o out) { record(o, api.EventParked) })

	unpark = do("resume the conversation", func(c *agentCtx, _ Event, o out) {
		o.Emit(MarkParked{Parked: false})
		c.Resuming = true
		o.Emit(ResumeConv{Gen: c.Gens.Arm(GenConv)})
	})
)
