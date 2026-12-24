package agentfsm

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/lowaa/go-statechart"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
)

func TestNames(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "Agent", Agent.String())
	assert.Equal(t, "Settling", Settling.String())
	assert.Equal(t, "State(0)", State(0).String())
	assert.Equal(t, "State(-1)", State(-1).String())
	assert.Equal(t, fmt.Sprintf("State(%d)", int(stateEnd)), stateEnd.String())
	assert.Equal(t, "Ready", KindReady.String())
	assert.Equal(t, "Spawned", KindSpawned.String())
	assert.Equal(t, "Kind(0)", Kind(0).String())
	assert.Equal(t, "Kind(-1)", Kind(-1).String())
	assert.Equal(t, fmt.Sprintf("Kind(%d)", int(kindEnd)), kindEnd.String())
	for s := State(1); s < stateEnd; s++ {
		assert.NotContains(t, s.String(), "State(", "%d has a name", int(s))
	}
	for k := Kind(1); k < kindEnd; k++ {
		assert.NotContains(t, k.String(), "Kind(", "%d has a name", int(k))
	}
}

// Only a completed turn shows the harness works again after a recovery: a
// resume that can't find its session reports a failed one before it exits.
func TestOnlyACompletedTurnResetsRecoveries(t *testing.T) {
	t.Parallel()
	for outcome, want := range map[harness.TurnOutcome]bool{
		harness.TurnCompleted: true, harness.TurnFailed: false, harness.TurnInterrupted: false,
	} {
		r := working(t)
		r.m.Context().Recoveries = 2
		r.fire(TurnEnded{Conv: r.conv(), Outcome: outcome})
		assert.Equal(t, want, r.m.Context().Recoveries == 0, "%s", outcome)
	}
}

// An attach to a parked agent, or one stopping to be parked, is refused and
// queues it to be resumed, so the person can attach once it runs.
func TestAnAttachWhileParkedQueuesIt(t *testing.T) {
	t.Parallel()
	r := restored(t, withConv(newCtx()), Idle)
	r.fire(ParkChosen{When: now()})
	assert.Equal(t, []Effect{Reply{Call: 9, Err: ErrParked}, QueueForSlot{}}, r.fire(Attach{When: now(), Call: 9, Plan: PlanHandOver}))
	assert.Equal(t, []Effect{Reply{Call: 9, Err: ErrNoHandOver}}, working(t).fire(Attach{When: now(), Call: 9, Plan: PlanNone}),
		"not for an agent that isn't parking")
	assert.Equal(t, []Effect{Reply{Call: 9, Err: ErrParked}, QueueForSlot{}},
		parkedRun(t).fire(Attach{When: now(), Call: 9, Plan: PlanHandOver}))
}

// A hand-back the machine raised for itself (an attach given up) has no
// caller to answer.
func TestARaisedHandBackDefersNothing(t *testing.T) {
	t.Parallel()
	r := handedOverRun(t)
	r.fire(Declare{When: now(), Decl: DeclDone})
	effects := r.fire(HandBack{When: now()})
	assert.False(t, has[Defer](effects), describe(effects))
	assert.True(t, has[Finish](effects))
}

// A move whose record fails is refused, and leaves the configuration and
// the context as they were, with no effect run: memory never gets ahead of
// state.db.
func TestAMoveWhoseRecordFailsIsNotMade(t *testing.T) {
	t.Parallel()
	r := working(t)
	before := r.m.Context().Clone()
	r.m.OnCommit(func(context.Context, *statechart.Commit[State, Event, *agentCtx]) error {
		return errors.New("disk full")
	})
	res, err := r.m.Fire(context.Background(), HarnessExited{Conv: r.conv(), Code: 1})
	require.ErrorIs(t, err, statechart.ErrCommit)
	assert.Empty(t, res.Effects)
	assert.Equal(t, Working, r.leaf())
	assert.Equal(t, before, r.m.Context())
}

// Each event reports its own kind: a transition matches on it, so two
// events sharing one would fire each other's transitions.
func TestEveryEventReportsItsOwnKind(t *testing.T) {
	t.Parallel()
	seen := map[Kind]Event{}
	for _, c := range []struct {
		ev   Event
		kind Kind
	}{
		{Spawned{}, KindSpawned},
		{Ready{}, KindReady},
		{TurnStarted{}, KindTurnStarted},
		{Progress{}, KindProgress},
		{TurnEnded{}, KindTurnEnded},
		{LimitReport{}, KindLimitReport},
		{UsageReport{}, KindUsageReport},
		{Warning{}, KindWarning},
		{HarnessExited{}, KindHarnessExited},
		{EventsClosed{}, KindEventsClosed},
		{PermissionAsked{}, KindPermissionAsked},
		{PermissionClosed{}, KindPermissionClosed},
		{Reconnecting{}, KindReconnecting},
		{StallDue{}, KindStallDue},
		{RedeliverDue{}, KindRedeliverDue},
		{EmptyTurnDue{}, KindEmptyTurnDue},
		{DropTurn{}, KindDropTurn},
		{Tell{}, KindTell},
		{Declare{}, KindDeclare},
		{Attach{}, KindAttach},
		{AttachAbandoned{}, KindAttachAbandoned},
		{HandBack{}, KindHandBack},
		{BlockersChanged{}, KindBlockersChanged},
		{BlockersTold{}, KindBlockersTold},
		{ReposAdded{}, KindReposAdded},
		{Wake{}, KindWake},
		{SlotServed{}, KindSlotServed}, {YieldRequested{}, KindYieldRequested},
		{LimitCleared{}, KindLimitCleared},
		{NetworkRetry{}, KindNetworkRetry},
		{ParkChosen{}, KindParkChosen},
		{PauseChosen{}, KindPauseChosen},
		{PauseCut{}, KindPauseCut},
		{StopBegun{}, KindStopBegun},
		{End{}, KindEnd},
		{EndWorkDone{}, KindEndWorkDone},
		{Restored{}, KindRestored},
		{SettleFacts{}, KindSettleFacts},
		{Delivered{}, KindDelivered},
		{DeliveryWaiting{}, KindDeliveryWaiting},
		{DeliveryHeld{}, KindDeliveryHeld},
		{DeliveryUnsubmitted{}, KindDeliveryUnsubmitted},
		{DeliveryFailed{}, KindDeliveryFailed},
		{ParkRefused{}, KindParkRefused},
		{HandOverReady{}, KindHandOverReady},
		{HandOverFailed{}, KindHandOverFailed},
		{WorktreesSynced{}, KindWorktreesSynced},
		{Resume{}, KindResume},
		{Resumed{}, KindResumed},
		{ResumeFailed{}, KindResumeFailed},
		{GiveUp{}, KindGiveUp},
		{Finished{}, KindFinished},
		{FinishFailed{}, KindFinishFailed},
		{Settle{}, KindSettle},
		{FinishBegun{}, KindFinishBegun},
	} {
		assert.Equal(t, c.kind, c.ev.Kind(), "%T", c.ev)
		assert.NotContains(t, seen, c.kind, "%T repeats the kind of another event", c.ev)
		seen[c.kind] = c.ev
	}
	assert.Len(t, seen, int(kindEnd)-1, "every kind has an event")
}
