package agentfsm

import (
	"github.com/lowaa/go-statechart"

	"github.com/lowaa/slop-factory/harness"
)

type (
	guard = statechart.Guard[State, Event, *agentCtx]
	view  = statechart.View[State]
)

// when names a guard over any event.
func when(name string, fn func(c *agentCtx, ev Event, in view) bool) guard {
	return guard{Name: name, Fn: fn}
}

// guardOn narrows a guard to one event type: any other event fails it.
func guardOn[E Event](name string, fn func(c *agentCtx, ev E, in view) bool) guard {
	return guard{Name: name, Fn: func(c *agentCtx, ev Event, in view) bool {
		e, ok := ev.(E)
		return ok && fn(c, e, in)
	}}
}

// The facts across regions that guards and actions share.

// quiet is a Lifecycle in which a turn's end starts nothing new, and the
// conversation's exit is expected.
func quiet(in view) bool {
	return in.Is(Attaching) || in.Is(Parking) || in.Is(Parked) || in.Is(Stopping) || in.Is(Ending)
}

// hasEnded is an agent whose activity has ended: only then has its owner
// an end's work to have done.
var hasEnded = when("ended", func(_ *agentCtx, _ Event, in view) bool { return in.Is(Ended) })

// held is a conversation a person has, or is being given: its messages wait
// for the hand-back.
func held(in view) bool { return in.Is(Attached) || in.Is(Attaching) }

// heldBy is held, or a hand-over under way that a daemon stop overtook: the
// person's lease is being taken, so the agent is theirs as much as when
// Attaching.
func heldBy(c *agentCtx, in view) bool { return held(in) || c.HandingOver }

// convUp is a conversation running.
func convUp(c *agentCtx) bool { return c.armed(GenConv) }

// isCurrentConv is an event from the running conversation. One being resumed
// isn't running until its Resumed: until then, its events are dropped.
func isCurrentConv(c *agentCtx, ev Event) bool {
	e, ok := ev.(convEvent)
	return ok && !c.Resuming && c.Gens.Current(GenConv, e.convGen())
}

// active is an agent that holds a slot: in a turn, starting, attached or
// being attached, or carrying one from a hand-back or through a restart. The
// scheduler reads it.
func active(c *agentCtx, in view) bool {
	return in.Is(Turning) || in.Is(Attaching) || in.Is(Starting) || in.Is(Attached) || (c.HoldsSlot && !in.Is(Ended))
}

// parkable is an agent that may be stopped to free a process: between
// turns, waiting on a person or its blockers, with nothing under way. Not
// stalled (it can be set mid-turn), nor a session a person may be in (one
// joined, or a joinable one taken back after a restart), nor one carrying
// a slot or retrying a held delivery.
func parkable(c *agentCtx, in view) bool {
	waiting := in.Is(Idle) || in.Is(WaitingUser) || in.Is(Discussion) || in.Is(WaitingMerge)
	personMayBeIn := c.PersonIn || c.Joined || (c.Adopted && c.Caps.Joinable)
	return waiting && in.Is(NoTurn) && in.Is(LifeLive) && convUp(c) && !c.Resuming &&
		!personMayBeIn && !c.HoldsSlot && !c.armed(GenRedeliver)
}

// pausable is an agent that a drain of its host may stop: between turns,
// whatever it waits on, with nothing under way. Unlike parkable, one a
// person may be in the session of is asked too: only its harness knows, and
// refuses the stop if they are.
func pausable(c *agentCtx, in view) bool {
	return in.Is(Live) && !in.Is(Starting) && !in.Is(Attached) && in.Is(NoTurn) &&
		in.Is(LifeLive) && convUp(c) && !c.Resuming && !c.FinishOwed
}

// cuttable is an agent whose turn a drain's timeout may cut short: in one,
// or starting one, with no person in it.
func cuttable(c *agentCtx, in view) bool {
	return (in.Is(Turning) || in.Is(Starting)) && in.Is(LifeLive) && !heldBy(c, in) && convUp(c) && !c.Resuming && !c.FinishOwed
}

// deliverable is an agent a delivery can start a turn for now. A resume in
// flight has armed the conversation it starts, but drops that conversation's
// delivery outcomes until its Resumed, which delivers itself.
func deliverable(c *agentCtx, in view) bool {
	return in.Is(Live) && in.Is(NoTurn) && convUp(c) && !c.Resuming && !held(in) && !quiet(in)
}

// emptyTurn is a turn under way that nothing was sent into and that has
// shown nothing: the harness reported a turn start for something that
// wasn't one. Not one a person has, nor one held up on the user. A zero
// EmptyTurnAfter turns the check off.
func emptyTurn(c *agentCtx, in view) bool {
	return c.Policy.EmptyTurnAfter > 0 && in.Is(Turning) && !c.TurnShown && !heldBy(c, in) && !in.Is(AwaitingPermission) && convUp(c) && !c.Resuming
}

// betweenLeaf is an Activity leaf a dropped turn goes back to.
func betweenLeaf(s State) bool {
	switch s {
	case Idle, WaitingUser, Discussion, WaitingMerge, Stalled:
		return true
	}
	return false
}

// wasBefore is the Between leaf the agent left as its turn started.
func wasBefore(s State) guard {
	return when("was "+s.String(), func(c *agentCtx, _ Event, _ view) bool { return c.Before == s })
}

var (
	emptyTurnDue = guardOn("its turn showed nothing", func(c *agentCtx, ev EmptyTurnDue, in view) bool {
		return c.Gens.Current(GenEmptyTurn, ev.Gen) && emptyTurn(c, in)
	})
	tellInterruptsEmpty = guardOn("interrupt a turn that showed nothing", func(c *agentCtx, ev Tell, in view) bool {
		return !held(in) && ev.Interrupt && emptyTurn(c, in)
	})
	unshown     = when("current, not shown yet", func(c *agentCtx, ev Event, _ view) bool { return isCurrentConv(c, ev) && !c.TurnShown })
	isQuiet     = when("a stop, park, attach or end under way", func(_ *agentCtx, _ Event, in view) bool { return quiet(in) })
	notAttached = when("not attached", func(_ *agentCtx, _ Event, in view) bool { return !in.Is(Attached) })

	currentConv = when("current conversation", func(c *agentCtx, ev Event, _ view) bool { return isCurrentConv(c, ev) })

	showsAnswer = guardOn("current, its API answered", func(c *agentCtx, ev Progress, _ view) bool {
		return ev.Answered && isCurrentConv(c, ev)
	})

	ticketRefining = when("ticket refining", func(_ *agentCtx, ev Event, _ view) bool {
		t, ok := ev.(ticketFacts)
		return ok && t.refining()
	})

	parkStopped = guardOn("a park's stop", func(c *agentCtx, ev HarnessExited, _ view) bool {
		return c.ParkStopping && isCurrentConv(c, ev)
	})
	canRetry   = when("ready to retry", func(c *agentCtx, _ Event, in view) bool { return deliverable(c, in) })
	isParkable = when("parkable", func(c *agentCtx, _ Event, in view) bool { return parkable(c, in) })
	isPausable = when("pausable", func(c *agentCtx, _ Event, in view) bool { return pausable(c, in) })
	isCuttable = when("in a turn of its own", func(c *agentCtx, _ Event, in view) bool { return cuttable(c, in) })
	// Not while starting: the start's own delivery (a new agent's kick-off,
	// sent outside the machine, or a hand-back's) is under way, and one
	// racing it could take its messages from it. What comes meanwhile goes
	// with the start's outcome: its turn's end, the queue, or its
	// failure's delivery.
	canDeliver = when("deliverable", func(c *agentCtx, _ Event, in view) bool {
		return deliverable(c, in) && !in.Is(Starting) && !in.Is(HarnessWait)
	})
	// A start that found nothing to send: a message that came while it
	// started is delivered now. One that failed is the owner's to retry,
	// after its backoff, not again at once.
	startFoundNothing = guardOn("nothing to send at its start", func(c *agentCtx, ev DeliveryFailed, in view) bool {
		return isCurrentConv(c, ev) && !heldBy(c, in) && ev.Empty
	})
	startSendFailed = guardOn("its start's delivery failed", func(c *agentCtx, ev DeliveryFailed, in view) bool {
		return isCurrentConv(c, ev) && !heldBy(c, in) && !ev.Empty
	})
	inNoTurn = when("no turn", func(_ *agentCtx, _ Event, in view) bool { return in.Is(NoTurn) })
	// A resume under way has no conversation yet: the agent ends now, and
	// what the resume brings up is stopped as it lands.
	hasNoConv = when("no conversation running", func(c *agentCtx, _ Event, _ view) bool { return !convUp(c) || c.Resuming })
	// A delivery decided before an attach can land during it: a person
	// attaching, or attached, holds the agent where it is.
	notHeld = when("current, not held", func(c *agentCtx, ev Event, in view) bool {
		return isCurrentConv(c, ev) && !heldBy(c, in)
	})
	notHeldOrQuit = when("current, not held or stopping", func(c *agentCtx, ev Event, in view) bool {
		return isCurrentConv(c, ev) && !heldBy(c, in) && !in.Is(Stopping) && !in.Is(Parking) && !in.Is(Ending)
	})

	// Not while the user is asked for permission: the harness waits on
	// them, not the other way round.
	stallable = when("stallable", func(c *agentCtx, _ Event, in view) bool {
		return active(c, in) && !in.Is(Stalled) && !in.Is(Attached) && !in.Is(AwaitingPermission)
	})

	// The agent's own turn, in its current conversation: a person's, in a
	// session they are attached to, is theirs to answer or wait on.
	inOwnTurn = when("in the agent's turn", func(c *agentCtx, ev Event, in view) bool {
		return isCurrentConv(c, ev) && in.Is(Turning) && !in.Is(Attached)
	})
	nonePending = guardOn("no request pending", func(c *agentCtx, ev PermissionClosed, _ view) bool {
		return isCurrentConv(c, ev) && ev.Pending == 0
	})

	// A forgotten turn's end closes the driver's bracket for a drop the
	// machine has made already (DropTurn): there is nothing to settle.
	personsTurn = guardOn("person's turn", func(c *agentCtx, ev TurnEnded, in view) bool {
		return isCurrentConv(c, ev) && in.Is(Attached) && ev.Outcome != harness.TurnForgotten
	})
	agentsTurn = guardOn("agent's turn", func(c *agentCtx, ev TurnEnded, in view) bool {
		return isCurrentConv(c, ev) && !in.Is(Attached) && ev.Outcome != harness.TurnForgotten
	})

	settleCurrent = guardOn("settle current", func(c *agentCtx, ev SettleFacts, _ view) bool {
		return c.Gens.Current(GenSettle, ev.Gen)
	})
	redeliverCurrent = guardOn("redelivery current", func(c *agentCtx, ev RedeliverDue, in view) bool {
		return c.Gens.Current(GenRedeliver, ev.Gen) && deliverable(c, in) && !in.Is(HarnessWait)
	})
	redeliverMoot = guardOn("redelivery moot", func(c *agentCtx, ev RedeliverDue, in view) bool {
		return c.Gens.Current(GenRedeliver, ev.Gen) && (!deliverable(c, in) || in.Is(HarnessWait))
	})
	reposCurrent = guardOn("repos current", func(c *agentCtx, ev WorktreesSynced, _ view) bool {
		return c.Gens.Current(GenRepos, ev.Gen)
	})
	// One sync at a time: a second would re-arm its generation and leave the
	// first's notice stale, and itself find nothing new to say.
	reposWanted = when("conversation running, no sync under way", func(c *agentCtx, _ Event, _ view) bool {
		return convUp(c) && !c.armed(GenRepos)
	})
	reposDuringSync = when("conversation running, a sync under way", func(c *agentCtx, _ Event, _ view) bool {
		return convUp(c) && c.armed(GenRepos)
	})

	// A kick-off whose turn has begun already took nothing more: that turn
	// may be over, and counted as begun again it would hold a slot for good.
	deliveredTurn = guardOn("took a turn", func(c *agentCtx, ev Delivered, _ view) bool {
		return ev.Turn && isCurrentConv(c, ev) && !(ev.KickOff && c.Begun)
	})

	canYield = when("steerable background turn", func(c *agentCtx, _ Event, in view) bool {
		return !c.Yielding && !heldBy(c, in) && in.Is(LifeLive) && c.Caps.MidTurnSteer && c.Caps.TurnScopedSteer
	})
	tellInterrupts = guardOn("interrupt", func(c *agentCtx, ev Tell, in view) bool {
		return !held(in) && ev.Interrupt && !emptyTurn(c, in)
	})
	tellSteers = guardOn("steer", func(c *agentCtx, ev Tell, in view) bool {
		return !held(in) && !ev.Interrupt && c.Caps.MidTurnSteer
	})

	abandonable = guardOn("attach stopping", func(c *agentCtx, ev AttachAbandoned, _ view) bool {
		return convUp(c) && ev.Call == c.Pending.Attach
	})

	// Nothing starts once a daemon stop or an end has begun (the next daemon
	// resumes it), nor under a person, a park or a finish. A restart that
	// finds an attach with no lease (the daemon stopped mid hand-back)
	// restores Starting, so Attached is always a person's.
	resumable = when("no conversation, nothing under way", func(c *agentCtx, _ Event, in view) bool {
		return !convUp(c) && !heldBy(c, in) && !in.Is(Stopping) && !in.Is(Ending) &&
			!in.Is(Parking) && !in.Is(Parked) && !in.Is(Finishing)
	})
	// A recovery past the limit gives the agent up rather than resume it.
	recoveredOut = guardOn("resumable, died too often", func(c *agentCtx, ev Resume, in view) bool {
		return resumable.Fn(c, ev, in) && diedTooOften(c, ev)
	})
	resumes = guardOn("resumable, within its recoveries", func(c *agentCtx, ev Resume, in view) bool {
		return resumable.Fn(c, ev, in) && !diedTooOften(c, ev)
	})
	// A parked agent ended or given up meanwhile is not resumed.
	unparkable = when("parked, live, no conversation", func(c *agentCtx, _ Event, in view) bool {
		return in.Is(Live) && !convUp(c) && !in.Is(Stopping) && !in.Is(Ending)
	})
	// A restored agent attached with no lease, and nothing under way, had
	// its hand-back cut short: the lease went, the resume didn't.
	handBackCutShort = guardOn("attached, its lease gone", func(c *agentCtx, ev Restored, in view) bool {
		return !ev.Lease && !c.Lease && !convUp(c) && c.HandBack == nil && c.Pending.HandBack == 0 && in.Is(LifeLive)
	})
	// A restored agent not attached whose record holds a lease had its
	// attach cut short: the lease was taken, the move not made. Nothing
	// runs but a person's joined session that outlived the daemon.
	attachCutShort = guardOn("a lease held, nothing under way", func(c *agentCtx, ev Restored, in view) bool {
		return ev.Lease && !c.Lease && !c.Resuming && (!convUp(c) || c.Joined) && !c.HandingOver && c.HandBack == nil &&
			c.Pending.Attach == 0 && c.Pending.HandBack == 0 && in.Is(LifeLive)
	})

	// A give-up releases an agent with nothing running and nobody holding
	// it: a person's TUI, or a park still stopping, keeps it; a finish under
	// way decides it (its failure recovers it again).
	givable = when("no conversation, not held", func(c *agentCtx, _ Event, in view) bool {
		return !convUp(c) && !heldBy(c, in) && !in.Is(Parking) && !in.Is(Finishing)
	})

	inHandBack = when("in a hand-back", func(c *agentCtx, _ Event, in view) bool {
		return in.Is(Attached) && c.HandBack != nil
	})
	notInHandBack = when("not in a hand-back", func(c *agentCtx, _ Event, in view) bool {
		return !in.Is(Attached) || c.HandBack == nil
	})
)

// The Attach family's verdict: what an attach finds the agent in.

type attachVerdict int

const (
	attachNotLive attachVerdict = iota + 1
	attachPending
	attachAttached
	attachParked
	attachFinishing
	attachStopping
	attachNoPlan
	verdictJoin
	verdictHandOver
)

func classifyAttach(c *agentCtx, ev Attach, in view) attachVerdict {
	switch {
	case !in.Is(Live):
		return attachNotLive
	case in.Is(Attaching):
		return attachPending
	case in.Is(Attached):
		return attachAttached
	case in.Is(Parking) || in.Is(Parked):
		return attachParked
	case in.Is(Finishing):
		return attachFinishing
	case in.Is(Stopping):
		return attachStopping
	// No conversation runs yet if one is being resumed.
	case in.Is(Ending) || !convUp(c) || c.Resuming:
		return attachNotLive
	}
	if ev.Gen != 0 && !c.Gens.Current(GenConv, ev.Gen) {
		return attachNotLive
	}
	return classifyPlan(c, ev)
}

// classifyPlan is how an attach the agent can take goes ahead. A join needs
// a session that outlives the daemon and can be joined, and can't release
// the agent: the person works in slop-bot's session.
func classifyPlan(c *agentCtx, ev Attach) attachVerdict {
	switch {
	case ev.Plan == PlanHandOver:
		return verdictHandOver
	case ev.Plan == PlanJoin && !ev.NoResume && c.Caps.Joinable && c.Caps.OutlivesDaemon:
		return verdictJoin
	}
	return attachNoPlan
}

// attachRefusal is the error a refused attach is answered with.
var attachRefusal = map[attachVerdict]error{
	attachNotLive: ErrNotLive, attachPending: ErrAttachPending, attachAttached: ErrAlreadyAttached,
	attachParked: ErrParked, attachFinishing: ErrFinishing, attachStopping: ErrStopping, attachNoPlan: ErrNoHandOver,
}

func attachIs(name string, verdicts ...attachVerdict) guard {
	return guardOn(name, func(c *agentCtx, ev Attach, in view) bool {
		v := classifyAttach(c, ev, in)
		for _, w := range verdicts {
			if v == w {
				return true
			}
		}
		return false
	})
}

var (
	attachRefused  = attachIs("attach refused", attachNotLive, attachPending, attachAttached, attachParked, attachFinishing, attachStopping, attachNoPlan)
	attachJoins    = attachIs("joins", verdictJoin)
	attachHandsOff = attachIs("hands over", verdictHandOver)
)

// The HandBack family's verdict.

type handBackVerdict int

const (
	handBackNotAttached handBackVerdict = iota + 1
	handBackGone
	handBackNotYours
	handBackStopping
	handBackEnded
	verdictFinish
	handBackRejoinTurn
	handBackRejoin
	handBackResume
)

func classifyHandBack(c *agentCtx, ev HandBack, in view) handBackVerdict {
	if v := refuseHandBack(c, ev, in); v != 0 {
		return v
	}
	switch {
	case c.Decl == DeclDone && !c.FinishOwed:
		return verdictFinish
	case !c.Joined || c.SessionGone || ev.SessionGone || !convUp(c):
		return handBackResume
	case in.Is(Turning):
		return handBackRejoinTurn
	}
	return handBackRejoin
}

// refuseHandBack is why a hand-back is refused, or 0 when it isn't.
func refuseHandBack(c *agentCtx, ev HandBack, in view) handBackVerdict {
	switch {
	case !in.Is(Attached) && c.HandingOver && !ev.Raised:
		// During the hand-over's lease taking: the attach isn't done.
		return handBackNotYours
	case !in.Is(Attached) && in.Is(Live) && !in.Is(Ending):
		return handBackNotAttached
	case !in.Is(Attached):
		return handBackGone
	// Another holder's (a sweep that read a lease since taken by someone
	// else), or a second while the first's resume is under way: neither is
	// the caller's to end, and the second's caller would wait on the
	// first's answer.
	case (!ev.Raised && ev.Holder != c.Holder) || c.Pending.HandBack != 0 || c.Resuming:
		return handBackNotYours
	case in.Is(Stopping):
		return handBackStopping
	case !in.Is(LifeLive):
		return handBackEnded
	}
	return 0
}

func handBackIs(name string, verdicts ...handBackVerdict) guard {
	return guardOn(name, func(c *agentCtx, ev HandBack, in view) bool {
		v := classifyHandBack(c, ev, in)
		for _, w := range verdicts {
			if v == w {
				return true
			}
		}
		return false
	})
}

var (
	handBackRefused = handBackIs("hand-back refused", handBackNotAttached, handBackGone, handBackNotYours, handBackStopping, handBackEnded)
	handBackDone    = handBackIs("declared done", verdictFinish)
	handBackInTurn  = handBackIs("joined, in a turn", handBackRejoinTurn)
	handBackBetween = handBackIs("joined, between turns", handBackRejoin)
	handBackResumes = handBackIs("session gone", handBackResume)
)

// The HarnessExited family's verdict, for the Activity region.

type exitVerdict int

const (
	exitStale exitVerdict = iota + 1
	exitEnding
	exitAbandonedAttach
	exitCutTurn
	exitExpected
	exitJoinedQuit
	exitClean
	exitCrash
)

func classifyExit(c *agentCtx, ev HarnessExited, in view) exitVerdict {
	switch {
	case joinedExitOvertaken(c, ev, in):
		return exitJoinedQuit
	case !isCurrentConv(c, ev):
		return exitStale
	case in.Is(Ending):
		return exitEnding
	case in.Is(Attaching) && c.AttachAbandoned:
		return exitAbandonedAttach
	case stoppedMidTurn(c, in):
		return exitCutTurn
	case quiet(in):
		return exitExpected
	case in.Is(Attached):
		// A conversation runs while attached only in a session a person
		// joined: the person quit the harness. The hand-back resumes it.
		return exitJoinedQuit
	case ev.Code == 0:
		return exitClean
	}
	return exitCrash
}

// stoppedMidTurn is an agent stopped to park with a turn unfinished, which
// it picks up when it next gets a slot: a drain cut the turn short, or
// stopped the agent before it had settled where it waits.
func stoppedMidTurn(c *agentCtx, in view) bool {
	return c.ParkStopping && (in.Is(Busy) || in.Is(Starting) || in.Is(Turning) || in.Is(Settling))
}

// joinedExitOvertaken is the exit of a joined session whose hand-back the
// machine took first: the person's tmux client ends, and the hand-back
// comes, as the session goes, while its exit can still be on its way. The
// hand-back's resume makes it stale, but it is still the joined session's.
func joinedExitOvertaken(c *agentCtx, ev HarnessExited, in view) bool {
	return in.Is(Attached) && c.Resuming && !c.SessionGone && c.JoinedGen != 0 && ev.Gen == c.JoinedGen
}

func exitIs(name string, v exitVerdict) guard {
	return guardOn(name, func(c *agentCtx, ev HarnessExited, in view) bool { return classifyExit(c, ev, in) == v })
}

var (
	exitDuringWait = guardOn("unexpected exit", func(c *agentCtx, ev HarnessExited, in view) bool {
		v := classifyExit(c, ev, in)
		return v == exitClean || v == exitCrash
	})
	exitEnds      = exitIs("ending", exitEnding)
	exitAbandons  = exitIs("attach given up", exitAbandonedAttach)
	exitCuts      = exitIs("stopped mid-turn", exitCutTurn)
	exitJoined    = exitIs("joined session quit", exitJoinedQuit)
	exitIsClean   = exitIs("exit 0", exitClean)
	exitIsCrash   = exitIs("exit non-zero", exitCrash)
	exitForAttach = guardOn("for the attach", func(c *agentCtx, ev HarnessExited, _ view) bool {
		return isCurrentConv(c, ev) && !c.AttachAbandoned
	})
	exitGivesUpAttach = guardOn("attach given up", func(c *agentCtx, ev HarnessExited, _ view) bool {
		return isCurrentConv(c, ev) && c.AttachAbandoned
	})
)

// The Settle family: a turn's end, in priority order. What a person or the
// agent asked for comes first (attached, declared done), then what stops
// new work (quiet, a plan limit, a lost network), then what is waiting to be said, then what
// the agent waits on (asks, a discussion, a merge), then how the turn ended,
// and a nudge last. TestSettleTriesItsBranchesInOrder checks the order.

type settleBranch int

const (
	settleAttached settleBranch = iota + 1
	settleFinish
	settleQuiet
	settleLimit
	settleNetwork
	settleDeliver
	settleAsked
	settleDiscussion
	settleMerge
	settleInterrupted
	settleFailed
	settleBlocked
	settleReviewPrompt
	settleReviewExhausted
	settleNudge
	settleNudgedOut
)

// ReviewPromptLimit bounds the prompts a reviewer gets when it ends a turn
// without recording a verdict for the open review.
const ReviewPromptLimit = 2

func classifySettle(c *agentCtx, ev Settle, in view) settleBranch {
	switch {
	case in.Is(Attached):
		return settleAttached
	// A done already under way decides: a second Finish would race it.
	case in.Is(Finishing) || c.FinishOwed:
		return settleQuiet
	case c.Decl == DeclDone:
		return settleFinish
	// An exit that won the settle's race leaves nothing to deliver to.
	case quiet(in) || !convUp(c):
		return settleQuiet
	case ev.Outcome == harness.TurnFailed && ev.Cause == harness.FailureLimit:
		return settleLimit
	case ev.Outcome == harness.TurnFailed && ev.Cause == harness.FailureNetwork:
		return settleNetwork
	}
	return betweenTurns(c, ev)
}

func betweenTurns(c *agentCtx, ev Settle) settleBranch {
	switch {
	case ev.Pending:
		return settleDeliver
	case ev.OpenAsks:
		return settleAsked
	case ev.Discussion:
		return settleDiscussion
	case c.Decl == DeclMerge:
		return settleMerge
	case ev.Outcome == harness.TurnInterrupted:
		return settleInterrupted
	case ev.Outcome == harness.TurnFailed:
		return settleFailed
	case ev.Blockers:
		return settleBlocked
	}
	return afterTurnPrompts(c, ev)
}

// afterTurnPrompts picks the review-prompt or nudge branch once nothing
// else about the turn's ending takes precedence.
func afterTurnPrompts(c *agentCtx, ev Settle) settleBranch {
	if c.Yielding {
		return settleNudge
	}
	if ev.ReviewPrompt {
		if ev.ReviewPrompts >= ReviewPromptLimit {
			return settleReviewExhausted
		}
		return settleReviewPrompt
	}
	if c.Nudges+1 > c.Policy.Nudges {
		return settleNudgedOut
	}
	return settleNudge
}

// diedTooOften is a recovery that would be one more in a row than the
// policy allows. A draining host gives no agent up: it is paused, its claim
// kept, and its next death once the host is back decides.
func diedTooOften(c *agentCtx, ev Resume) bool {
	return ev.Recovery && !ev.AdoptOnly && c.Recoveries+1 > c.Policy.Recoveries
}

func settleIs(name string, b settleBranch) guard {
	return guardOn(name, func(c *agentCtx, ev Settle, in view) bool { return classifySettle(c, ev, in) == b })
}

// The Resumed and ResumeFailed families.

func resumeOutcomeCurrent(c *agentCtx, ev Event) bool {
	if !c.Resuming {
		return false
	}
	switch e := ev.(type) {
	case Resumed:
		return c.Gens.Current(GenConv, e.Gen)
	case ResumeFailed:
		return c.Gens.Current(GenConv, e.Gen)
	}
	return false
}

// foundNoSession is an AdoptOnly resume with no session to take back.
func foundNoSession(c *agentCtx, ev Event) bool {
	e, ok := ev.(ResumeFailed)
	return ok && e.NoSession && c.AdoptOnly
}

// lostTurn is an agent whose process went with a turn unfinished: it has
// that to pick up, where one that waits on something only goes on waiting.
func lostTurn(in view) bool {
	return in.Is(Dead) || in.Is(Starting) || in.Is(Busy) || in.Is(Stalled)
}

var (
	resumeCurrent = when("resume current", func(c *agentCtx, ev Event, _ view) bool { return resumeOutcomeCurrent(c, ev) })
	resumeRuns    = when("resume current, not stopping", func(c *agentCtx, ev Event, in view) bool {
		return resumeOutcomeCurrent(c, ev) && !in.Is(Stopping) && !in.Is(Ending)
	})
	resumeLandsStopping = when("resume current, stopping", func(c *agentCtx, ev Event, in view) bool {
		_, ok := ev.(Resumed)
		return ok && resumeOutcomeCurrent(c, ev) && (in.Is(Stopping) || in.Is(Ending))
	})
	resumeFailsStopping = guardOn("resume current, stopping", func(c *agentCtx, ev ResumeFailed, in view) bool {
		return resumeOutcomeCurrent(c, ev) && in.Is(Stopping)
	})
	resumeGivesUp = when("resume current, not stopping", func(c *agentCtx, ev Event, in view) bool {
		return resumeOutcomeCurrent(c, ev) && !in.Is(Stopping) && !in.Is(Ending) && !foundNoSession(c, ev)
	})
	resumePauses = when("nothing to take back, draining", func(c *agentCtx, ev Event, in view) bool {
		return resumeOutcomeCurrent(c, ev) && !in.Is(Stopping) && !in.Is(Ending) && foundNoSession(c, ev)
	})
	resumePausesMidTurn = when("nothing to take back, draining, mid-turn", func(c *agentCtx, ev Event, in view) bool {
		return resumePauses.Fn(c, ev, in) && lostTurn(in)
	})
	resumePausesWaiting = when("nothing to take back, draining, waiting", func(c *agentCtx, ev Event, in view) bool {
		return resumePauses.Fn(c, ev, in) && !lostTurn(in)
	})

	handOverCurrent = when("hand-over current", func(c *agentCtx, ev Event, _ view) bool {
		switch e := ev.(type) {
		case HandOverReady:
			return c.Gens.Current(GenAttach, e.Gen)
		case HandOverFailed:
			return c.Gens.Current(GenAttach, e.Gen)
		}
		return false
	})
	handOverFailsLive = when("hand-over current, not stopping", func(c *agentCtx, ev Event, in view) bool {
		return handOverCurrent.Fn(c, ev, in) && !in.Is(Stopping)
	})
	handOverKeeps = when("hand-over current, resuming", func(c *agentCtx, ev Event, in view) bool {
		return handOverCurrent.Fn(c, ev, in) && !c.NoResume
	})
	handOverReleases = when("hand-over current, released", func(c *agentCtx, ev Event, in view) bool {
		return handOverCurrent.Fn(c, ev, in) && c.NoResume
	})
)
