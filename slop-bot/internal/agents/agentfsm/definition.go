package agentfsm

import (
	"sync"

	"github.com/lowaa/go-statechart"
)

type (
	// Definition is the agent machine, ready to make instances from.
	Definition = statechart.Definition[State, Kind, Event, *agentCtx, Effect]

	spec       = statechart.Spec[State, Kind, Event, *agentCtx, Effect]
	stateSpec  = statechart.StateSpec[State, Event, *agentCtx, Effect]
	transition = statechart.TransitionSpec[State, Kind, Event, *agentCtx, Effect]
	branch     = statechart.BranchSpec[State, Event, *agentCtx, Effect]
)

// Spawned starts a new agent's machine. It is never matched against a
// transition: only Start's entry actions see it.
type Spawned struct{ When }

// Kind implements Event.
func (Spawned) Kind() Kind { return KindSpawned }

var definition = sync.OnceValues(func() (*Definition, error) { return statechart.Define(newSpec()) })

// NewDefinition returns the agent machine's definition, or why it is
// invalid, which only a change to this package can cause.
func NewDefinition() (*Definition, error) { return definition() }

func newSpec() *spec {
	return &spec{Root: Agent, States: states(), Transitions: transitions()}
}

// activityLeaf is a leaf of the Activity region, with the entry and exit
// that keep Since and kick the scheduler.
func activityLeaf(id, parent State) stateSpec {
	l := leaf{s: id}
	return stateSpec{ID: id, Parent: parent, Entry: []action{l.entry()}, Exit: []action{l.exit()}}
}

// networkWaitLeaf is an Activity leaf whose retry time goes as it is left.
func networkWaitLeaf() stateSpec {
	s := activityLeaf(NetworkWait, HarnessWait)
	s.Exit = append(s.Exit, retryOver)
	return s
}

func states() []stateSpec {
	return []stateSpec{
		{ID: Agent, Type: statechart.Parallel, Entry: []action{spawned}},

		{ID: Activity, Parent: Agent, Type: statechart.Composite, Initial: Live},
		{ID: Live, Parent: Activity, Type: statechart.Composite, Initial: Starting, Exit: []action{leaveLive}},
		activityLeaf(Starting, Live),
		{ID: Busy, Parent: Live, Type: statechart.Composite, Initial: Working},
		activityLeaf(Refining, Busy),
		activityLeaf(Working, Busy),
		activityLeaf(AwaitingPermission, Busy),
		{ID: BusyChoice, Parent: Live, Type: statechart.Choice, Branches: []branch{
			{When: ticketRefining, To: Refining},
			{To: Working},
		}},
		// BeforeChoice goes back to what the agent was doing before a turn
		// that was dropped (DropTurn).
		{ID: BeforeChoice, Parent: Live, Type: statechart.Choice, Branches: []branch{
			{When: wasBefore(WaitingUser), To: WaitingUser},
			{When: wasBefore(Discussion), To: Discussion},
			{When: wasBefore(WaitingMerge), To: WaitingMerge},
			{When: wasBefore(Stalled), To: Stalled},
			{To: Idle},
		}},
		{ID: Between, Parent: Live, Type: statechart.Composite, Initial: Idle},
		activityLeaf(Idle, Between),
		activityLeaf(WaitingUser, Between),
		activityLeaf(Discussion, Between),
		activityLeaf(WaitingMerge, Between),
		activityLeaf(Stalled, Between),
		{ID: HarnessWait, Parent: Between, Type: statechart.Composite, Initial: LimitWait},
		activityLeaf(LimitWait, HarnessWait),
		networkWaitLeaf(),
		activityLeaf(Attached, Live),
		{ID: Dead, Parent: Activity, Type: statechart.Composite, Initial: Exited},
		activityLeaf(Exited, Dead),
		activityLeaf(Crashed, Dead),
		{ID: Ended, Parent: Activity, Type: statechart.Composite, Initial: Released, Entry: []action{nothingOwed, runEnd}},
		activityLeaf(Released, Ended),
		activityLeaf(Done, Ended),

		{ID: Lifecycle, Parent: Agent, Type: statechart.Composite, Initial: Overridable},
		{ID: Overridable, Parent: Lifecycle, Type: statechart.Composite, Initial: LifeLive},
		{ID: LifeLive, Parent: Overridable},
		{ID: Attaching, Parent: Overridable},
		{ID: Finishing, Parent: Overridable},
		{ID: Parking, Parent: Overridable},
		{ID: Parked, Parent: Overridable},
		{ID: Stopping, Parent: Lifecycle},
		{ID: Ending, Parent: Lifecycle, Type: statechart.Composite, Initial: EndUnderWay},
		{ID: EndUnderWay, Parent: Ending},
		{ID: Over, Parent: Ending},

		{ID: Turn, Parent: Agent, Type: statechart.Composite, Initial: NoTurn},
		{ID: NoTurn, Parent: Turn, Entry: []action{kick}},
		{ID: Turning, Parent: Turn, Entry: []action{turnSince, armEmptyTurn}, Exit: []action{turnOver}},
		{ID: Settling, Parent: Turn, Exit: []action{leaveSettle}},
	}
}

// The names of the transitions MoveOf records as giving the agent up.
const (
	// nameTurnDropped is a turn that was none, gone back from.
	nameTurnDropped = "empty turn dropped"
	nameGivenUp     = "given up"
	nameNotResumed  = "not resumed"
	nameEnded       = "ended"
)

func transitions() []transition {
	var all []transition
	for _, family := range [][]transition{
		activityTurns(), activityPermissions(), activitySettle(), activityExits(), activityAttach(), activityHandBack(),
		activityResume(), activityRestored(), activityDelivery(), activityTicket(), activityEnd(), activityIgnores(),
		lifecycleAttach(), lifecycleMoves(), lifecycleIgnores(),
		turnMoves(), turnTells(), settlingIgnores(),
	} {
		all = append(all, family...)
	}
	return all
}

func acts(a ...action) []action { return a }

// ignore is an Ignore of each kind on from.
func ignore(from State, kinds ...Kind) []transition {
	out := make([]transition, len(kinds))
	for i, k := range kinds {
		out[i] = transition{From: from, On: k, Type: statechart.Ignore}
	}
	return out
}

// activityTurns is the conversation's turns, as the Activity region sees
// them.
func activityTurns() []transition {
	return []transition{
		// A person's turn in a joined session leaves the agent attached.
		{From: Attached, On: KindTurnStarted, Type: statechart.Ignore},
		{Name: "turn started", From: Live, On: KindTurnStarted, When: currentConv, To: BusyChoice, Do: acts(noteBefore)},
		// A turn that was none: the agent goes back to what it was doing.
		{Name: nameTurnDropped, From: Live, On: KindDropTurn, When: notAttached, To: BeforeChoice, Do: acts(noteDrop)},
		{From: Live, On: KindDropTurn, Else: true, Type: statechart.Ignore},
		{From: Live, On: KindTurnStarted, Else: true, Type: statechart.Ignore},
		{Name: "active again", From: Stalled, On: KindProgress, When: currentConv, To: BusyChoice, Do: acts(answered)},
		// Quiet in a turn a drain cuts short, it has that turn to pick up, so
		// it isn't left waiting on the user.
		{Name: "its turn cut short", From: Stalled, On: KindPauseCut, When: isCuttable, To: BusyChoice},
		{From: Stalled, On: KindPauseCut, Else: true, Type: statechart.Ignore},
		// Busy between turns, it is delivering what came in the turn that
		// ended: paused, that waits in its inbox, and no turn was cut short.
		{Name: "paused before its delivery", From: Busy, On: KindPauseChosen, When: isPausable, To: Idle},
		{From: Stalled, On: KindProgress, Else: true, Type: statechart.Ignore},
		{Name: "its API answered", From: Live, On: KindProgress, When: showsAnswer, Type: statechart.Internal, Do: acts(answered)},
		{From: Live, On: KindProgress, Else: true, Type: statechart.Ignore},
		{Name: "network lost in its turn", From: Live, On: KindReconnecting, When: inOwnTurn, Type: statechart.Internal, Do: acts(networkLost)},
		{From: Live, On: KindReconnecting, Else: true, Type: statechart.Ignore},
		{Name: "no activity", From: Live, On: KindStallDue, When: stallable, To: Stalled, Do: acts(stallTell)},
		{From: Live, On: KindStallDue, Else: true, Type: statechart.Ignore},
	}
}

// activityPermissions is the harness asking, mid-turn, whether a tool call
// may run: the agent waits on the user, its turn held up, until the
// request closes. A turn's end, an exit or an attach leaves it as any busy
// state, by Live's transitions; the driver closes every request before a
// turn's end or the exit.
func activityPermissions() []transition {
	return []transition{
		{From: AwaitingPermission, On: KindPermissionAsked, Type: statechart.Ignore},
		{Name: "asked the user for permission", From: Live, On: KindPermissionAsked, When: inOwnTurn, To: AwaitingPermission},
		{From: Live, On: KindPermissionAsked, Else: true, Type: statechart.Ignore},
		{Name: "permission request closed", From: AwaitingPermission, On: KindPermissionClosed, When: nonePending, To: BusyChoice},
		{From: AwaitingPermission, On: KindPermissionClosed, Else: true, Type: statechart.Ignore},
	}
}

// activitySettle is a turn's end settling, on the Settle the Turn region
// raises once the facts are in. classifySettle has the order.
func activitySettle() []transition {
	return []transition{
		// Attached, the person's TUI owns the conversation.
		{From: Attached, On: KindSettle, Type: statechart.Ignore},
		{Name: "declared done", From: Live, On: KindSettle, When: settleIs("done", settleFinish), Type: statechart.Internal, Do: acts(finishBegun)},
		// Quiet, an attach, a park, a daemon stop or an end is under way.
		{From: Live, On: KindSettle, When: settleIs("quiet", settleQuiet), Type: statechart.Ignore},
		{Name: "plan limit reached", From: Live, On: KindSettle, When: settleIs("plan limit", settleLimit), To: LimitWait, Do: acts(consume, slotGivenBack, queueForSlot)},
		{Name: "plan limit cleared", From: LimitWait, On: KindLimitCleared, When: canRetry, To: Idle, Do: acts(limitReset, deliver)},
		{From: LimitWait, On: KindLimitCleared, Else: true, Type: statechart.Ignore},
		{Name: "network lost", From: Live, On: KindSettle, When: settleIs("network lost", settleNetwork), To: NetworkWait, Do: acts(consume, slotGivenBack, retryLater, queueForSlot)},
		{Name: "trying the network again", From: NetworkWait, On: KindNetworkRetry, When: canRetry, To: Idle, Do: acts(networkRetry, deliver)},
		{From: NetworkWait, On: KindNetworkRetry, Else: true, Type: statechart.Ignore},
		{Name: "messages pending", From: Live, On: KindSettle, When: settleIs("pending", settleDeliver), Type: statechart.Internal, Do: acts(deliver)},
		{Name: "asked the user", From: Live, On: KindSettle, When: settleIs("open asks", settleAsked), To: WaitingUser, Do: acts(consume)},
		{Name: "raised a discussion", From: Live, On: KindSettle, When: settleIs("in discussion", settleDiscussion), To: Discussion, Do: acts(consume)},
		{Name: "ready to merge", From: Live, On: KindSettle, When: settleIs("declared merge", settleMerge), To: WaitingMerge, Do: acts(consume)},
		{Name: "interrupted", From: Live, On: KindSettle, When: settleIs("interrupted", settleInterrupted), To: Idle, Do: acts(consume)},
		{Name: "turn failed", From: Live, On: KindSettle, When: settleIs("failed", settleFailed), To: Stalled, Do: acts(turnFailed)},
		{Name: "waiting on its ticket's blockers", From: Live, On: KindSettle, When: settleIs("blocked", settleBlocked), To: Idle, Do: acts(consume)},
		{Name: "prompted for a review verdict", From: Live, On: KindSettle, When: settleIs("review prompt", settleReviewPrompt), To: Idle, Do: acts(reviewPrompt)},
		{Name: "reviewer ignored its verdict prompts", From: Live, On: KindSettle, When: settleIs("review exhausted", settleReviewExhausted), Type: statechart.Internal, Do: acts(reviewExhausted)},
		{Name: "nudged", From: Live, On: KindSettle, When: settleIs("nudge", settleNudge), To: Idle, Do: acts(nudge)},
		{Name: "stopped too many times without saying why", From: Live, On: KindSettle, When: settleIs("nudged out", settleNudgedOut), To: Stalled, Do: acts(nudgedOut)},
	}
}

// activityExits is the conversation's exit. The Turn region requeues what
// it held and retires its generation.
func activityExits() []transition {
	return []transition{
		{Name: nameEnded, From: Live, On: KindHarnessExited, When: exitEnds, To: Done, Do: acts(endCleanup)},
		{Name: "attach abandoned", From: Live, On: KindHarnessExited, When: exitAbandons, To: Attached, Do: acts(handBackAbandoned)},
		{Name: "turn cut short", From: Live, On: KindHarnessExited, When: exitCuts, To: Idle, Do: acts(turnCut)},
		{Name: "joined exit", From: Live, On: KindHarnessExited, When: exitJoined, Type: statechart.Internal, Do: acts(joinedQuit)},
		{Name: "recover during a wait", From: HarnessWait, On: KindHarnessExited, When: exitDuringWait, Type: statechart.Internal, Do: acts(exited)},
		{Name: "exit 0", From: Live, On: KindHarnessExited, When: exitIsClean, To: Exited, Do: acts(exited)},
		{Name: "exit non-zero", From: Live, On: KindHarnessExited, When: exitIsCrash, To: Crashed, Do: acts(exited)},
		// Stale, or expected: an attach, a park, a daemon stop.
		{From: Live, On: KindHarnessExited, Else: true, Type: statechart.Ignore},
	}
}

// activityAttach is an attach as the Activity region sees it: a join
// attaches at once, a hand-over once its lease is taken.
func activityAttach() []transition {
	return []transition{
		{Name: "attached", From: Live, On: KindAttach, When: attachJoins, To: Attached, Do: acts(attachJoin)},
		{Name: "attached", From: Live, On: KindHandOverReady, When: handOverKeeps, To: Attached, Do: acts(attachedRecord)},
		{Name: "released", From: Live, On: KindHandOverReady, When: handOverReleases, To: Released, Do: acts(released)},
		{From: Live, On: KindHandOverReady, Else: true, Type: statechart.Ignore},
		{Name: "attach abandoned", From: Live, On: KindHandOverFailed, When: handOverFailsLive, To: Attached, Do: acts(handBackFailed)},
		{From: Live, On: KindHandOverFailed, Else: true, Type: statechart.Ignore},
	}
}

// activityHandBack is an attach ending.
func activityHandBack() []transition {
	return []transition{
		{Name: "hand-back refused", From: Activity, On: KindHandBack, When: handBackRefused, Type: statechart.Internal, Do: acts(handBackRefuse)},
		{Name: "declared done", From: Attached, On: KindHandBack, When: handBackDone, Type: statechart.Internal, Do: acts(handBackFinish)},
		{Name: "handed back", From: Attached, On: KindHandBack, When: handBackInTurn, To: BusyChoice, Do: acts(rejoin)},
		{Name: "handed back", From: Attached, On: KindHandBack, When: handBackBetween, To: Idle, Do: acts(rejoin)},
		{Name: "resuming", From: Attached, On: KindHandBack, When: handBackResumes, Type: statechart.Internal, Do: acts(resumeHandBack)},
	}
}

// activityResume is a conversation resumed: after a hand-back, a recovery,
// an unpark or a restart.
func activityResume() []transition {
	return []transition{
		{Name: "died too often", From: Dead, On: KindResume, When: recoveredOut, Type: statechart.Internal, Do: acts(giveUpRecovery)},
		{Name: "resuming", From: Dead, On: KindResume, When: resumes, Type: statechart.Internal, Do: acts(resume)},
		{Name: "resume dropped", From: Dead, On: KindResume, Else: true, Type: statechart.Internal, Do: acts(dropRecovery)},
		{Name: "died too often", From: Live, On: KindResume, When: recoveredOut, Type: statechart.Internal, Do: acts(giveUpRecovery)},
		{Name: "resuming", From: Live, On: KindResume, When: resumes, Type: statechart.Internal, Do: acts(resume)},
		{Name: "resume dropped", From: Live, On: KindResume, Else: true, Type: statechart.Internal, Do: acts(dropRecovery)},

		// A resume that lands once a daemon stop or an end has begun is let go of
		// (or stopped) at once: nothing runs on into the stop. (An end that
		// comes during a resume ends the agent at once, so its resume lands
		// in Ended, which stops it too.)
		{Name: "resumed", From: Dead, On: KindResumed, When: resumeRuns, To: Idle, Do: acts(resumedLive, deliverResumed)},
		{Name: "resumed while stopping", From: Dead, On: KindResumed, When: resumeLandsStopping, Type: statechart.Internal, Do: acts(letGo)},
		{From: Dead, On: KindResumed, Else: true, Type: statechart.Ignore},
		{Name: "handed back", From: Attached, On: KindResumed, When: resumeRuns, To: Starting, Do: acts(resumedHandBack)},
		{Name: "resumed while stopping", From: Attached, On: KindResumed, When: resumeLandsStopping, Type: statechart.Internal, Do: acts(letGo)},
		{From: Attached, On: KindResumed, Else: true, Type: statechart.Ignore},
		{Name: "resumed during a wait", From: HarnessWait, On: KindResumed, When: resumeRuns, Type: statechart.Internal, Do: acts(resumedLive, queueForSlot)},
		{Name: "resumed while stopping", From: Live, On: KindResumed, When: resumeLandsStopping, Type: statechart.Internal, Do: acts(letGo)},
		{Name: "resumed", From: Live, On: KindResumed, When: resumeRuns, Type: statechart.Internal, Do: acts(resumedLive, deliverResumed)},
		{From: Live, On: KindResumed, Else: true, Type: statechart.Ignore},

		{Name: "couldn't resume after an attach", From: Attached, On: KindResumeFailed, When: resumeGivesUp, To: Crashed, Do: acts(resumeFailedAttached)},
		// A daemon stopping refuses the hand-back's caller; the agent waits,
		// attached (the lease went with the hand-back), for the next daemon
		// to resume it.
		{Name: "not resumed: stopping", From: Attached, On: KindResumeFailed, When: resumeFailsStopping, Type: statechart.Internal, Do: acts(resumeStopped)},
		{From: Attached, On: KindResumeFailed, Else: true, Type: statechart.Ignore},
		// Its host is draining, and no session of its outlived its harness or
		// the daemon: it is paused as it is, to be resumed later.
		{Name: "paused, its turn to pick up", From: Activity, On: KindResumeFailed, When: resumePausesMidTurn, To: Idle, Do: acts(dropConv, queueForSlot)},
		{Name: "paused", From: Activity, On: KindResumeFailed, When: resumePausesWaiting, Type: statechart.Internal, Do: acts(dropConv)},
		{Name: nameNotResumed, From: Activity, On: KindResumeFailed, When: resumeGivesUp, To: Released, Do: acts(resumeFailed)},
		{Name: "not resumed: stopping", From: Activity, On: KindResumeFailed, When: resumeFailsStopping, Type: statechart.Internal, Do: acts(dropConv)},
		{From: Activity, On: KindResumeFailed, Else: true, Type: statechart.Ignore},
		{From: Ended, On: KindResumeFailed, Else: true, Type: statechart.Ignore},

		{Name: nameGivenUp, From: Live, On: KindGiveUp, When: givable, To: Released, Do: acts(giveUp)},
		{Name: "give-up dropped", From: Live, On: KindGiveUp, Else: true, Type: statechart.Internal, Do: acts(dropRecovery)},
		{Name: nameGivenUp, From: Dead, On: KindGiveUp, When: givable, To: Released, Do: acts(giveUp)},
		{Name: "give-up dropped", From: Dead, On: KindGiveUp, Else: true, Type: statechart.Internal, Do: acts(dropRecovery)},
	}
}

// activityRestored is a restored agent's record made whole, where the
// daemon stopped between moving an attach's lease and its state. A dead
// agent isn't attached (an attach is refused it), so has nothing to make
// whole: Activity's ignore drops it there.
func activityRestored() []transition {
	return []transition{
		// It resumes like any agent cut off mid-work.
		{Name: "an interrupted hand-back", From: Attached, On: KindRestored, When: handBackCutShort, To: Starting},
		{From: Attached, On: KindRestored, Else: true, Type: statechart.Ignore},
		{Name: "attached at restart", From: Live, On: KindRestored, When: attachCutShort, To: Attached, Do: acts(attachedAtRestart)},
		{From: Live, On: KindRestored, Else: true, Type: statechart.Ignore},
	}
}

// activityDelivery is what a delivery came to, and its retry.
func activityDelivery() []transition {
	return []transition{
		{Name: "a message waits for a slot", From: Live, On: KindDeliveryWaiting, When: notHeldOrQuit, To: Idle, Do: acts(slotGivenBack)},
		{From: Live, On: KindDeliveryWaiting, Else: true, Type: statechart.Ignore},
		{Name: "a person is in its session", From: Live, On: KindDeliveryHeld, When: notHeld, To: Idle, Do: acts(heldInSession)},
		{From: Live, On: KindDeliveryHeld, Else: true, Type: statechart.Ignore},
		{Name: "its harness didn't take a message", From: Live, On: KindDeliveryUnsubmitted, When: notHeld, To: Stalled, Do: acts(unsubmitted)},
		{From: Live, On: KindDeliveryUnsubmitted, Else: true, Type: statechart.Ignore},
		// Nothing went: a slot a hand-back carried for it is given back, as
		// no turn will spend it. A start (a new agent's, a hand-back's) whose
		// first delivery sent nothing is idle: starting, it would hold its
		// slot with no turn to spend it. What came while it started, which
		// waited for it, is delivered then if there was nothing to send; a
		// failed send's retry, the owner's, delivers it otherwise.
		{Name: "nothing to send at its start", From: Starting, On: KindDeliveryFailed, When: startFoundNothing, To: Idle, Do: acts(slotGivenBack, deliver)},
		{Name: "nothing went at its start", From: Starting, On: KindDeliveryFailed, When: startSendFailed, To: Idle, Do: acts(slotGivenBack)},
		{Name: "delivery failed", From: Live, On: KindDeliveryFailed, When: currentConv, Type: statechart.Internal, Do: acts(slotGivenBack)},
		{From: Live, On: KindDeliveryFailed, Else: true, Type: statechart.Ignore},
		{Name: "delivered", From: Activity, On: KindDelivered, Type: statechart.Internal, Do: acts(delivered)},
		{Name: "redeliver", From: Live, On: KindRedeliverDue, When: redeliverCurrent, Type: statechart.Internal, Do: acts(redeliver)},
		{Name: "redelivery moot", From: Live, On: KindRedeliverDue, When: redeliverMoot, Type: statechart.Internal, Do: acts(dropRedeliver)},
	}
}

// activityTicket is what the agent declares, and changes to its ticket.
func activityTicket() []transition {
	return []transition{
		{Name: "declared", From: Live, On: KindDeclare, Type: statechart.Internal, Do: acts(declare)},
		{Name: "blockers changed", From: Live, On: KindBlockersChanged, Type: statechart.Internal, Do: acts(blockers)},
		{Name: "blockers changed", From: Dead, On: KindBlockersChanged, Type: statechart.Internal, Do: acts(blockersQueued)},
		{Name: "blockers told", From: Live, On: KindBlockersTold, Type: statechart.Internal, Do: acts(blockersTold)},
		{Name: "blockers told", From: Dead, On: KindBlockersTold, Type: statechart.Internal, Do: acts(blockersTold)},
		{Name: "repos added", From: Live, On: KindReposAdded, When: reposWanted, Type: statechart.Internal, Do: acts(syncRepos)},
		{Name: "repos added during a sync", From: Live, On: KindReposAdded, When: reposDuringSync, Type: statechart.Internal, Do: acts(reposAgain)},
		{Name: "worktrees made", From: Live, On: KindWorktreesSynced, When: reposCurrent, Type: statechart.Internal, Do: acts(reposSynced)},
	}
}

// activityEnd is the agent ending, and its own done.
func activityEnd() []transition {
	return []transition{
		{Name: nameEnded, From: Live, On: KindEnd, When: hasNoConv, To: Done, Do: acts(endCleanup)},
		// The conversation is stopped, and its exit ends the agent.
		{From: Live, On: KindEnd, Else: true, Type: statechart.Ignore},
		{Name: nameEnded, From: Dead, On: KindEnd, When: hasNoConv, To: Done, Do: acts(endCleanup)},
		// A resume is under way: it is stopped as it lands, and its exit
		// ends the agent.
		{From: Dead, On: KindEnd, Else: true, Type: statechart.Ignore},
		{Name: nameEnded, From: Dead, On: KindHarnessExited, When: exitEnds, To: Done, Do: acts(endCleanup)},
		{Name: "resumed after its end", From: Ended, On: KindResumed, When: resumeCurrent, Type: statechart.Internal, Do: acts(stopLanded)},
		{Name: "resume over", From: Ended, On: KindResumeFailed, When: resumeCurrent, Type: statechart.Internal, Do: acts(dropConv)},
		{Name: "finished", From: Live, On: KindFinished, Type: statechart.Internal, Do: acts(finished)},
		{Name: "finished", From: Dead, On: KindFinished, Type: statechart.Internal, Do: acts(finished)},
		{Name: "done didn't go through", From: Live, On: KindFinishFailed, When: inHandBack, Type: statechart.Internal, Do: acts(finishFailedHandBack)},
		{Name: "done didn't go through", From: Live, On: KindFinishFailed, When: notInHandBack, Type: statechart.Internal, Do: acts(finishFailed)},
		{Name: "done didn't go through", From: Dead, On: KindFinishFailed, Type: statechart.Internal, Do: acts(finishOver, recoverAgain)},
	}
}

// activityIgnores is what the Activity region drops wherever the states
// above don't take it: in Dead and Ended above all, which react to little.
func activityIgnores() []transition {
	return ignore(Activity,
		KindLimitCleared, KindNetworkRetry, KindReady, KindTurnStarted, KindProgress, KindReconnecting, KindTurnEnded, KindLimitReport, KindUsageReport, KindWarning,
		KindHarnessExited, KindEventsClosed, KindPermissionAsked, KindPermissionClosed, KindStallDue, KindRedeliverDue, KindDeclare, KindBlockersChanged, KindBlockersTold,
		KindReposAdded, KindWorktreesSynced, KindDeliveryWaiting, KindDeliveryHeld, KindDeliveryUnsubmitted,
		KindDeliveryFailed, KindHandOverReady, KindHandOverFailed, KindResume, KindResumed, KindGiveUp, KindFinished, KindFinishFailed,
		KindSettle, KindEnd, KindEndWorkDone, KindRestored, KindPauseCut, KindEmptyTurnDue, KindDropTurn,
	)
}

// lifecycleAttach is an attach as the Lifecycle region sees it: a
// hand-over stops the conversation, takes the lease and rotates the token.
func lifecycleAttach() []transition {
	return []transition{
		{Name: "attach refused", From: Lifecycle, On: KindAttach, When: attachRefused, Type: statechart.Internal, Do: acts(attachRefuse)},
		{Name: "attaching", From: LifeLive, On: KindAttach, When: attachHandsOff, To: Attaching, Do: acts(attachBegin)},
		{Name: "attach given up", From: Attaching, On: KindAttachAbandoned, When: abandonable, Type: statechart.Internal, Do: acts(attachGivenUp)},
		{From: Attaching, On: KindAttachAbandoned, Else: true, Type: statechart.Ignore},
		{Name: "stopped for the attach", From: Attaching, On: KindHarnessExited, When: exitForAttach, Type: statechart.Internal, Do: acts(handOver)},
		{Name: "attach given up", From: Attaching, On: KindHarnessExited, When: exitGivesUpAttach, To: LifeLive, Do: acts(dropAttach)},
		{From: Attaching, On: KindHarnessExited, Else: true, Type: statechart.Ignore},
		{Name: "handed over", From: Attaching, On: KindHandOverReady, When: handOverKeeps, To: LifeLive, Do: acts(handedOver)},
		{Name: "released", From: Attaching, On: KindHandOverReady, When: handOverReleases, To: Ending, Do: acts(handedOver)},
		{From: Attaching, On: KindHandOverReady, Else: true, Type: statechart.Ignore},
		{Name: "attach failed", From: Attaching, On: KindHandOverFailed, When: handOverCurrent, To: LifeLive, Do: acts(handOverFailed)},
		{From: Attaching, On: KindHandOverFailed, Else: true, Type: statechart.Ignore},
		// The attach outlives a done in the turn it waited for: if the
		// finish goes through, the end refuses it; if not, it goes on.
		{From: Attaching, On: KindFinishBegun, Type: statechart.Ignore},
	}
}

// lifecycleMoves is finishing, parking, stopping with the daemon and ending.
func lifecycleMoves() []transition {
	return []transition{
		{Name: "finishing", From: LifeLive, On: KindFinishBegun, To: Finishing},
		{Name: "done didn't go through", From: Finishing, On: KindFinishFailed, To: LifeLive},

		{Name: "parking", From: LifeLive, On: KindParkChosen, When: isParkable, To: Parking, Do: acts(parking)},
		// The host is draining: the agent is stopped wherever it waits, or,
		// past the drain's timeout, in its turn.
		{Name: "pausing", From: LifeLive, On: KindPauseChosen, When: isPausable, To: Parking, Do: acts(parking)},
		{Name: "cutting its turn short", From: LifeLive, On: KindPauseCut, When: isCuttable, To: Parking, Do: acts(cutTurn)},
		{Name: "paused", From: LifeLive, On: KindResumeFailed, When: resumePauses, To: Parked, Do: acts(pausedDead)},
		{Name: "park refused", From: Parking, On: KindParkRefused, To: LifeLive, Do: acts(parkRefused)},
		// A daemon stop overtook the park: the agent stays live for the next
		// daemon, so it mustn't be left marked parked.
		{Name: "park refused", From: Stopping, On: KindParkRefused, Type: statechart.Internal, Do: acts(unmarkParked, parkOver)},
		{Name: "parked", From: Stopping, On: KindHarnessExited, When: parkStopped, Type: statechart.Internal, Do: acts(parked)},
		{Name: "parked", From: Parking, On: KindHarnessExited, When: currentConv, To: Parked, Do: acts(parked)},
		{From: Parking, On: KindHarnessExited, Else: true, Type: statechart.Ignore},
		// Something for a parked agent wakes it: it is queued for a slot,
		// and resumed when it gets one.
		{Name: "wake", From: Parking, On: KindTell, Type: statechart.Internal, Do: acts(queueForSlot)},
		{Name: "wake", From: Parked, On: KindTell, Type: statechart.Internal, Do: acts(queueForSlot)},
		{Name: "wake", From: Parking, On: KindWake, Type: statechart.Internal, Do: acts(queueForSlot)},
		{Name: "wake", From: Parked, On: KindWake, Type: statechart.Internal, Do: acts(queueForSlot)},
		{Name: "wake", From: Parking, On: KindReposAdded, Type: statechart.Internal, Do: acts(queueForSlot)},
		{Name: "wake", From: Parked, On: KindReposAdded, Type: statechart.Internal, Do: acts(queueForSlot)},
		{Name: "unparking", From: Parked, On: KindSlotServed, When: unparkable, Type: statechart.Internal, Do: acts(unpark)},
		{From: Parked, On: KindSlotServed, Else: true, Type: statechart.Ignore},
		{Name: "unparked", From: Parked, On: KindResumed, When: resumeCurrent, To: LifeLive, Do: acts(unparked)},
		{Name: "not unparked", From: Parked, On: KindResumeFailed, When: resumeGivesUp, To: Ending},
		{From: Parked, On: KindResumeFailed, Else: true, Type: statechart.Ignore},
		{Name: "given up", From: Parked, On: KindGiveUp, To: Ending},
		{From: Parked, On: KindResumed, Else: true, Type: statechart.Ignore},

		{Name: "handed over", From: Stopping, On: KindHandOverReady, When: handOverCurrent, Type: statechart.Internal, Do: acts(handedOver)},
		{Name: "attach failed", From: Stopping, On: KindHandOverFailed, When: handOverCurrent, Type: statechart.Internal, Do: acts(handOverFailed)},

		// A daemon stop keeps its queue place, in state.db, for the next.
		{Name: "queued for the next start", From: Stopping, On: KindTell, When: inNoTurn, Type: statechart.Internal, Do: acts(queueForSlot)},
		{From: Stopping, On: KindTell, Else: true, Type: statechart.Ignore},

		// A daemon stop overtakes anything but an end, and an end overtakes
		// anything.
		{Name: "stopping", From: Overridable, On: KindStopBegun, To: Stopping, Do: acts(stopping)},
		{Name: "ending", From: Lifecycle, On: KindEnd, To: Ending, Do: acts(ending)},
		{From: Ending, On: KindEnd, Type: statechart.Ignore},
		// The owner's end work is done only once the agent has ended, so
		// this is the agent's last move.
		{From: Over, On: KindEndWorkDone, Type: statechart.Ignore},
		{Name: "over", From: Lifecycle, On: KindEndWorkDone, When: hasEnded, To: Over},
		{From: Lifecycle, On: KindEndWorkDone, Else: true, Type: statechart.Ignore},
		{Name: "a hand-over after the end", From: Ending, On: KindHandOverReady, Type: statechart.Internal, Do: acts(staleHandOver)},
	}
}

// lifecycleIgnores is what the Lifecycle region drops wherever the states
// above don't take it.
func lifecycleIgnores() []transition {
	return ignore(Lifecycle,
		KindAttachAbandoned, KindParkChosen, KindPauseChosen, KindPauseCut, KindParkRefused, KindStopBegun, KindFinishBegun, KindWake,
		KindTell, KindSlotServed, KindReposAdded, KindRestored, KindEmptyTurnDue, KindDropTurn,
	)
}

// turnMoves is the Turn region: a turn starting, ending and settling.
func turnMoves() []transition {
	return []transition{
		{Name: "turn started", From: NoTurn, On: KindTurnStarted, When: currentConv, To: Turning, Do: acts(turnBegan)},
		{Name: "turn started", From: Turning, On: KindTurnStarted, When: currentConv, Type: statechart.Internal, Do: acts(turnBegan)},
		{Name: "turn started", From: Settling, On: KindTurnStarted, When: currentConv, To: Turning, Do: acts(turnBegan)},
		{Name: "slot taken", From: NoTurn, On: KindDelivered, When: deliveredTurn, To: Turning, Do: acts(slotTaken)},

		{Name: "person's turn ended", From: Turning, On: KindTurnEnded, When: personsTurn, To: NoTurn, Do: acts(resetRecoveries)},
		{Name: "turn ended", From: Turning, On: KindTurnEnded, When: agentsTurn, To: Settling, Do: acts(loadFacts)},
		{Name: "turn ended", From: NoTurn, On: KindTurnEnded, When: agentsTurn, To: Settling, Do: acts(loadFacts)},
		{Name: "settled", From: Settling, On: KindSettleFacts, When: settleCurrent, To: NoTurn, Do: acts(settled)},

		{Name: "conversation gone", From: Turning, On: KindHarnessExited, When: currentConv, To: NoTurn, Do: acts(convGone)},
		{Name: "conversation gone", From: Settling, On: KindHarnessExited, When: currentConv, To: NoTurn, Do: acts(convGone)},
		{Name: "conversation gone", From: NoTurn, On: KindHarnessExited, When: currentConv, Type: statechart.Internal, Do: acts(convGone)},

		{Name: "slot served", From: NoTurn, On: KindSlotServed, When: canDeliver, Type: statechart.Internal, Do: acts(deliver)},

		// Anything a turn shows makes it one. What comes once it has is
		// watched for going quiet (StallDue), not for being none.
		{Name: "turn shown", From: Turning, On: KindProgress, When: unshown, Type: statechart.Internal, Do: acts(shown)},
		{From: Turning, On: KindProgress, Else: true, Type: statechart.Ignore},
		{Name: "turn shown", From: Turning, On: KindPermissionAsked, When: unshown, Type: statechart.Internal, Do: acts(shown)},
		{From: Turning, On: KindPermissionAsked, Else: true, Type: statechart.Ignore},
		// Only while the turn runs: a delivery reported after its turn ended
		// (a kick-off's) says nothing of the next one.
		{Name: "turn shown", From: Turning, On: KindDelivered, When: unshown, Type: statechart.Internal, Do: acts(shown)},
		{From: Turning, On: KindDelivered, Else: true, Type: statechart.Ignore},
		{Name: nameTurnDropped, From: Turning, On: KindEmptyTurnDue, When: emptyTurnDue, Type: statechart.Internal, Do: acts(dropEmpty)},
		// What was sent while it ran, which would have waited for its end,
		// goes now; unless a stop, park, attach or end is under way, which
		// starts nothing new.
		{Name: nameTurnDropped, From: Turning, On: KindDropTurn, When: isQuiet, To: NoTurn, Do: acts(forgetTurn)},
		{Name: nameTurnDropped, From: Turning, On: KindDropTurn, Else: true, To: NoTurn, Do: acts(forgetTurn, deliver)},
		{From: Turning, On: KindEmptyTurnDue, Else: true, Type: statechart.Ignore},
		// A joined session that went mid-turn is replaced by the resume: its
		// turn went with it.
		{Name: "turn gone with the session", From: Turning, On: KindHandBack, When: handBackResumes, To: NoTurn},
	}
}

// turnTells is a message for the agent: delivered now, steered into the
// running turn, or left for the turn's end.
func turnTells() []transition {
	return []transition{
		{Name: "yield", From: Turning, On: KindYieldRequested, When: canYield, Type: statechart.Internal, Do: acts(requestYield)},
		ignore(Turn, KindYieldRequested)[0],
		// A turn that showed nothing has nothing to interrupt (the harness
		// may not be running one): it is dropped, and the message goes.
		{Name: "interrupt a turn that showed nothing", From: Turning, On: KindTell, When: tellInterruptsEmpty, Type: statechart.Internal, Do: acts(dropInterrupted)},
		{Name: "interrupt", From: Turning, On: KindTell, When: tellInterrupts, Type: statechart.Internal, Do: acts(interrupt)},
		{Name: "steer", From: Turning, On: KindTell, When: tellSteers, Type: statechart.Internal, Do: acts(steer)},
		{Name: "deliver", From: NoTurn, On: KindTell, When: canDeliver, Type: statechart.Internal, Do: acts(deliver)},
		ignore(Turn, KindTell)[0],
		// Stale or person's events, and those the other regions take.
		ignore(Turn, KindTurnStarted)[0],
		ignore(Turn, KindTurnEnded)[0],
		ignore(Turn, KindHarnessExited)[0],
		ignore(Turn, KindDelivered)[0],
		ignore(Turn, KindSettleFacts)[0],
		ignore(Turn, KindSlotServed)[0],
		ignore(Turn, KindRestored)[0],
		ignore(Turn, KindPermissionAsked)[0],
		ignore(Turn, KindPermissionClosed)[0],
		ignore(Turn, KindProgress)[0],
		ignore(Turn, KindEmptyTurnDue)[0],
		ignore(Turn, KindDropTurn)[0],
	}
}

// settlingIgnores is every other event a turn's end can meet while its facts
// are fetched, dropped by the Turn region explicitly: each was decided, not
// missed. The other regions still take them; the Settle that follows reads
// the configuration they leave.
func settlingIgnores() []transition {
	return append(ignore(Settling,
		KindLimitCleared, KindNetworkRetry, KindReady, KindProgress, KindReconnecting, KindTurnEnded, KindLimitReport, KindUsageReport, KindWarning, KindEventsClosed,
		KindPermissionAsked, KindPermissionClosed, KindStallDue, KindRedeliverDue, KindDeclare, KindAttach, KindAttachAbandoned, KindHandBack,
		KindBlockersChanged, KindBlockersTold, KindReposAdded, KindWake, KindSlotServed, KindYieldRequested, KindParkChosen, KindPauseChosen, KindPauseCut, KindStopBegun, KindEnd,
		KindDelivered, KindDeliveryWaiting, KindDeliveryHeld, KindDeliveryUnsubmitted, KindDeliveryFailed, KindParkRefused,
		KindHandOverReady, KindHandOverFailed, KindWorktreesSynced, KindResume, KindResumed, KindResumeFailed,
		KindGiveUp, KindFinished, KindFinishFailed, KindSettle, KindFinishBegun, KindEndWorkDone, KindRestored,
		KindEmptyTurnDue, KindDropTurn,
	),
		transition{From: Settling, On: KindTurnStarted, Else: true, Type: statechart.Ignore},
		transition{From: Settling, On: KindSettleFacts, Else: true, Type: statechart.Ignore},
		transition{From: Settling, On: KindHarnessExited, Else: true, Type: statechart.Ignore},
		// A message that comes now may have missed the facts' read: the
		// settle delivers it.
		transition{Name: "message while settling", From: Settling, On: KindTell, Type: statechart.Internal, Do: acts(noteWaiting)},
	)
}
