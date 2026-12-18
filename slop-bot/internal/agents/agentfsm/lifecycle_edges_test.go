package agentfsm

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

// A turn spends a slot a hand-back carried, whether or not its delivery's
// outcome has come yet: carried past the turn, nothing would give it back.
func TestATurnSpendsACarriedSlot(t *testing.T) {
	t.Parallel()
	r := joined(t)
	r.fire(HandBack{When: now(), Call: 4, Holder: "h"})
	assert.True(t, r.m.Context().HoldsSlot)
	r.fire(TurnStarted{Conv: r.conv()})
	assert.False(t, r.m.Context().HoldsSlot)
	r.endTurn(harness.TurnCompleted, SettleFacts{OpenAsks: true})
	assert.False(t, active(r.m.Context(), r.m))
}

// A hand-back's delivery that sends nothing gives back the slot it carried:
// no turn will spend it. One for a conversation since replaced is stale.
func TestAFailedDeliveryGivesBackACarriedSlot(t *testing.T) {
	t.Parallel()
	r := joined(t)
	r.fire(HandBack{When: now(), Call: 4, Holder: "h"})
	require.True(t, r.m.Context().HoldsSlot)
	r.fire(DeliveryFailed{Conv: Conv{When: now(), Gen: r.gen(GenConv) + 1}})
	assert.True(t, r.m.Context().HoldsSlot, "stale")
	effects := r.fire(DeliveryFailed{Conv: r.conv()})
	assert.False(t, r.m.Context().HoldsSlot)
	assert.False(t, active(r.m.Context(), r.m), "it holds no slot now")
	assert.True(t, has[KickScheduler](effects), "the queue is served the slot")
	assert.False(t, has[KickScheduler](r.fire(DeliveryFailed{Conv: r.conv()})), "none to give back")
}

// A dead agent's blocker notice waits in its inbox for its resume, rather
// than being dropped; there is nobody to deliver it to yet.
func TestADeadAgentsBlockerNoticeWaitsForItsResume(t *testing.T) {
	t.Parallel()
	r := restored(t, newCtx(), Crashed)
	effects := r.fire(BlockersChanged{When: now(), Any: true, Notice: "blocked by 2"})
	assert.Equal(t, []Effect{Notify{Notice: NoticeBlocked, Detail: "blocked by 2"}}, effects)
	assert.Equal(t, Crashed, r.leaf())
}

// One worktree sync runs at a time: repos added during it are the next
// sync's, which its end starts, so its notice stays current and nothing
// added meanwhile is dropped. A sync that added nothing is over, saying
// nothing.
func TestOneWorktreeSyncAtATime(t *testing.T) {
	t.Parallel()
	r := restored(t, withConv(newCtx()), Idle)
	require.Len(t, effectsOf[SyncWorktrees](r.fire(ReposAdded{When: now()})), 1)
	gen := r.gen(GenRepos)
	assert.Empty(t, r.fire(WorktreesSynced{When: now(), Gen: gen}), "nothing added: nothing to tell")
	assert.False(t, r.m.Context().armed(GenRepos))
	assert.Len(t, effectsOf[SyncWorktrees](r.fire(ReposAdded{When: now()})), 1, "the next is taken")
}

// Repos added while a sync runs start the next sync as it ends, alongside
// the first's notice: the sync that ran may have read the ticket before
// them.
func TestReposAddedDuringASyncAreSyncedAfterIt(t *testing.T) {
	t.Parallel()
	r := restored(t, withConv(newCtx()), Idle)
	require.Len(t, effectsOf[SyncWorktrees](r.fire(ReposAdded{When: now()})), 1)
	gen := r.gen(GenRepos)
	require.Empty(t, r.fire(ReposAdded{When: now()}), "one under way")

	effects := r.fire(WorktreesSynced{When: now(), Gen: gen, Notice: "app"})
	next := effectsOf[SyncWorktrees](effects)
	require.Len(t, next, 1, "the next sync starts")
	assert.Equal(t, r.gen(GenRepos), next[0].Gen)
	assert.Len(t, effectsOf[Notify](effects), 1, "the first's notice")
	assert.False(t, r.m.Context().ReposAgain)
	assert.Empty(t, effectsOf[SyncWorktrees](r.fire(WorktreesSynced{When: now(), Gen: next[0].Gen})), "then over")
}

// A hand-back's delivery that won't be tried again (a pointer the harness
// never took, or one typed under a person who can see it) gives back the
// slot it carried. One held for a retry keeps it for the retry.
func TestADeliveryNotTriedAgainGivesBackACarriedSlot(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		outcome func(r *harnessRun) Event
		keeps   bool
	}{
		"not taken":        {outcome: func(r *harnessRun) Event { return DeliveryUnsubmitted{Conv: r.conv(), Err: "no echo"} }},
		"seen by a person": {outcome: func(r *harnessRun) Event { return DeliveryHeld{Conv: r.conv(), Unsubmitted: true} }},
		"held for a retry": {outcome: func(r *harnessRun) Event { return DeliveryHeld{Conv: r.conv()} }, keeps: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := joined(t)
			r.fire(HandBack{When: now(), Call: 4, Holder: "h"})
			require.True(t, r.m.Context().HoldsSlot)
			r.fire(c.outcome(r))
			assert.Equal(t, c.keeps, r.m.Context().HoldsSlot)
		})
	}
}

// A hand-back that replaces a joined session before its exit is seen
// queues again what the session held: its exit, when it comes, is recorded
// as the joined session's and queues nothing again. Only an accepted
// hand-back lets the lease go.
func TestAHandBackReplacingASessionRequeues(t *testing.T) {
	t.Parallel()
	r := joined(t)
	old := r.gen(GenConv)
	effects := r.fire(HandBack{When: now(), Call: 4, Holder: "h", SessionGone: true})
	assert.Contains(t, effects, Effect(Requeue{}))
	assert.Contains(t, effects, Effect(ReleaseLease{Holder: "h"}))
	assert.Equal(t, []Effect{Record{Type: api.EventJoinedExit}}, r.fire(HarnessExited{Conv: Conv{When: now(), Gen: old}}), "the old exit records the joined session's exit, and requeues nothing again")

	r = handedOverRun(t)
	r.fire(DrainBegun{When: now()})
	assert.NotContains(t, r.fire(HandBack{When: now(), Call: 4}), Effect(ReleaseLease{}))
}

// A hand-over that fails as the daemon stops leaves the agent where it was
// for the next daemon to resume, and lets go of any lease taken.
func TestAHandOverFailingWhileDrainingLeavesTheAgent(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.fire(Attach{When: now(), Call: 7, Holder: "cli", Plan: PlanHandOver})
	r.fire(HarnessExited{Conv: r.conv()})
	r.fire(DrainBegun{When: now()})
	effects := r.fire(HandOverFailed{When: now(), Gen: r.gen(GenAttach), Err: "token"})
	assert.Equal(t, Working, r.leaf())
	assert.Contains(t, effects, Effect(Reply{Call: 7, Err: ErrHandOverFailed}))
	assert.Contains(t, effects, Effect(ReleaseLease{Holder: "cli"}))
}

// An end during a hand-back's resume ends the agent at once, rather than
// waiting on a resume nothing wants: what the resume brings up is stopped
// as it lands, and a resume that fails is over.
func TestAnEndDuringAResumeEndsTheAgentAtOnce(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		outcome func(r *harnessRun) Event
		stops   bool
	}{
		"it lands":  {outcome: func(r *harnessRun) Event { return Resumed{When: now(), Gen: r.gen(GenConv)} }, stops: true},
		"it failed": {outcome: func(r *harnessRun) Event { return ResumeFailed{When: now(), Gen: r.gen(GenConv)} }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := handedOverRun(t)
			r.fire(HandBack{When: now(), Call: 4})
			effects := r.fire(End{When: now(), Reason: EndMarkedDone})
			assert.Equal(t, Done, r.leaf())
			assert.Contains(t, effects, Effect(Cleanup{}))
			effects = r.fire(c.outcome(r))
			assert.Equal(t, c.stops, has[StopConv](effects))
			assert.False(t, convUp(r.m.Context()) || r.m.Context().Resuming, "nothing runs, nor is owed")
		})
	}
}

// A parked agent whose resume is given up on is no longer parked: nothing
// queues a slot for it after.
func TestAParkedAgentGivenUpIsNoLongerParked(t *testing.T) {
	t.Parallel()
	r := parkedRun(t)
	r.fire(SlotServed{When: now()})
	r.fire(ResumeFailed{When: now(), Gen: r.gen(GenConv)})
	assert.Equal(t, Released, r.leaf())
	assert.True(t, r.m.Is(Ending))
	assert.Empty(t, r.fire(Tell{When: now()}))
}

// A redelivery armed for a person's held session dies with the conversation:
// a timer firing into a dead agent would deliver nothing, and a stale one
// must not outlive a resume.
func TestLeavingLiveStopsAnArmedRedelivery(t *testing.T) {
	t.Parallel()
	r := restored(t, withConv(newCtx()), Idle)
	r.fire(DeliveryHeld{Conv: r.conv()})
	require.True(t, r.m.Context().armed(GenRedeliver))
	effects := r.fire(HarnessExited{Conv: r.conv(), Code: 1})
	assert.Equal(t, Crashed, r.leaf())
	assert.False(t, r.m.Context().armed(GenRedeliver))
	assert.Contains(t, effects, Effect(StopTimer{Name: TimerRedeliver}))
}

// A redelivery that falls due while it can't be delivered is dropped, not
// retried: whatever ended the wait delivers or re-arms it.
func TestAMootRedeliveryIsDropped(t *testing.T) {
	t.Parallel()
	r := restored(t, withConv(newCtx()), Idle)
	timer := effectsOf[StartTimer](r.fire(DeliveryHeld{Conv: r.conv()}))[0]
	r.m.Context().Resuming = true
	assert.Empty(t, r.fire(RedeliverDue{When: now(), Gen: timer.Gen}))
	assert.False(t, r.m.Context().armed(GenRedeliver))
}

// A resume that lands once an end has begun is stopped, not run on.
func TestAResumeLandingDuringAnEndIsStopped(t *testing.T) {
	t.Parallel()
	c := withConv(newCtx())
	c.Resuming = true
	r := restored(t, c, Crashed, EndUnderWay)
	effects := r.fire(Resumed{When: now(), Gen: r.gen(GenConv)})
	assert.False(t, r.m.Context().Resuming)
	assert.Contains(t, effects, Effect(StopConv{Force: true}))
	assert.NotContains(t, effects, Effect(Shutdown{}))
}

// An agent with no conversation has nothing to stop: its end is final.
func TestAnEndWithNoConversationEndsAtOnce(t *testing.T) {
	t.Parallel()
	for name, leaf := range map[string]State{"live": Idle, "dead": Crashed} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := restored(t, newCtx(), leaf)
			effects := r.fire(End{When: now(), Reason: EndMarkedDone})
			assert.Equal(t, Done, r.leaf())
			assert.Contains(t, effects, Effect(Cleanup{}))
			assert.NotContains(t, effects, Effect(StopConv{Force: true}))
		})
	}
}

// A resume outcome with no resume in flight is stale, however current its
// generation.
func TestAResumeOutcomeWithNoResumeInFlightIsIgnored(t *testing.T) {
	t.Parallel()
	for name, ev := range map[string]func(r *harnessRun) Event{
		"resumed": func(r *harnessRun) Event { return Resumed{When: now(), Gen: r.gen(GenConv)} },
		"failed":  func(r *harnessRun) Event { return ResumeFailed{When: now(), Gen: r.gen(GenConv)} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := restored(t, withConv(newCtx()), Crashed)
			assert.Empty(t, r.fire(ev(r)))
			assert.Equal(t, Crashed, r.leaf())
		})
	}
}

// A message that comes while the agent starts waits for the start's own
// delivery (a new agent's kick-off goes outside the machine): one taken
// then could take the kick-off from it. A start that sent nothing delivers
// it as it goes idle.
func TestAMessageWhileStartingWaitsForTheStartsDelivery(t *testing.T) {
	t.Parallel()
	r, _ := started(t)
	require.Equal(t, Starting, r.leaf())
	assert.Empty(t, effectsOf[Deliver](r.fire(Tell{When: now()})), "not while starting")
	assert.Empty(t, effectsOf[Deliver](r.fire(SlotServed{When: now()})), "nor for a slot")

	effects := r.fire(DeliveryFailed{Conv: r.conv(), Empty: true})
	assert.Equal(t, Idle, r.leaf())
	assert.Len(t, effectsOf[Deliver](effects), 1, "what came meanwhile")
}

// A start whose delivery failed goes idle without delivering again at
// once: a send that failed may have reached the harness, and the owner
// retries after its backoff.
func TestAStartWhoseDeliveryFailedLeavesTheRetryToTheOwner(t *testing.T) {
	t.Parallel()
	r, _ := started(t)
	effects := r.fire(DeliveryFailed{Conv: r.conv()})
	assert.Equal(t, Idle, r.leaf())
	assert.Empty(t, effectsOf[Deliver](effects))
}

// A hand-over whose outcome comes in after the end took a lease that
// nobody will hand back: the machine lets it go.
func TestAHandOverAfterTheEndLetsItsLeaseGo(t *testing.T) {
	t.Parallel()
	r := restored(t, withConv(newCtx()), Idle, EndUnderWay)
	effects := r.fire(HandOverReady{When: now(), Gen: 7, Holder: "cli"})
	assert.Equal(t, []ReleaseLease{{Holder: "cli"}}, effectsOf[ReleaseLease](effects))
}

// An agent's end asks its owner for the end's work once, after what the
// ending step emitted (the cleanup and the end's records), and only the
// work done makes it over.
func TestAnEndAsksForItsWorkOnceAndIsOverWhenItIsDone(t *testing.T) {
	t.Parallel()
	r := restored(t, newCtx(), Idle)
	require.Empty(t, effectsOf[RunEnd](r.fire(EndWorkDone{When: now()})), "nothing to do before the end")
	assert.False(t, r.m.Is(Over), "a live agent isn't over")

	effects := r.fire(End{When: now(), Reason: EndMarkedDone})
	require.Equal(t, Done, r.leaf())
	run := slices.Index(effects, Effect(RunEnd{}))
	require.GreaterOrEqual(t, run, 0)
	for i, f := range effects {
		switch f.(type) {
		case Cleanup, Record:
			assert.Less(t, i, run, "%T before the end's work is asked for", f)
		}
	}
	assert.Len(t, effectsOf[RunEnd](effects), 1)
	assert.False(t, StatusOf(r.m, r.m.Context()).Over, "its work under way")

	assert.Empty(t, effectsOf[RunEnd](r.fire(End{When: now(), Reason: EndCancelled})), "asked once")
	r.fire(EndWorkDone{When: now()})
	st := StatusOf(r.m, r.m.Context())
	assert.True(t, st.Over)
	assert.True(t, st.Ended)
	assert.True(t, st.Ending, "still an end")
	assert.Empty(t, r.fire(End{When: now(), Reason: EndCancelled}), "over is final")
}

func TestQueuedHandBackReleasesItsSlot(t *testing.T) {
	t.Parallel()
	r := joined(t)
	r.fire(HandBack{When: now(), Call: 4, Holder: "h"})
	require.True(t, r.m.Context().HoldsSlot)
	effects := r.fire(DeliveryWaiting{Conv: r.conv()})
	assert.False(t, r.m.Context().HoldsSlot)
	assert.True(t, has[KickScheduler](effects))
}

func TestYieldSteersOnceAndResumesWithoutSpendingANudge(t *testing.T) {
	t.Parallel()
	r := working(t)
	e := YieldRequested{When: now()}
	assert.Empty(t, r.fire(e), "a harness without steer must finish its turn normally")
	r.m.Context().Caps.MidTurnSteer = true
	assert.Empty(t, r.fire(e), "a driver whose steer can start a new turn must wait for a boundary")
	r.m.Context().Caps.TurnScopedSteer = true
	r.m.Context().Policy.Nudges = 0
	fx := r.fire(e)
	assert.Equal(t, []Steer{{Yield: true}}, effectsOf[Steer](fx))
	assert.Empty(t, r.fire(e))
	fx = r.endTurn(harness.TurnCompleted, SettleFacts{})
	assert.Equal(t, []Notify{{Notice: NoticeContinue}}, effectsOf[Notify](fx))
	assert.True(t, has[Deliver](fx))
	assert.False(t, has[Nudge](fx))
	assert.Equal(t, Idle, r.leaf())
	assert.Empty(t, r.fire(e), "a late request cannot start a turn")
	r.fire(TurnStarted{Conv: r.conv()})
	assert.True(t, has[Steer](r.fire(e)))
}
