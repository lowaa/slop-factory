package agentfsm

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
)

// unasked is an agent restored into leaf, then given a turn start nothing
// was sent for, as Claude Code's status line gave every idle agent on a
// host (harness/claudecode/testdata/commands_changed.jsonl). It returns the
// turn's timer.
func unasked(t *testing.T, leaf State) (*harnessRun, StartTimer) {
	t.Helper()
	r := restored(t, withConv(newCtx()), leaf)
	effects := r.fire(TurnStarted{Conv: r.conv()})
	require.True(t, r.m.Is(Turning))
	timers := effectsOf[StartTimer](effects)
	require.Len(t, timers, 1)
	r.names()
	return r, timers[0]
}

// lastMove is the reason state.db records for the last microstep that moved
// the Activity leaf.
func (r *harnessRun) lastMove() string {
	r.t.Helper()
	for i := len(r.steps) - 1; i >= 0; i-- {
		if s := r.steps[i]; s.move != nil && s.from != s.to {
			return s.move.Reason
		}
	}
	return ""
}

func TestATurnNothingWentIntoHasItsTimeToShowItself(t *testing.T) {
	t.Parallel()
	r, timer := unasked(t, Idle)
	assert.Equal(t, TimerEmptyTurn, timer.Name)
	assert.Equal(t, now().At.Add(testPolicy.EmptyTurnAfter), timer.At)
	assert.Equal(t, r.gen(GenEmptyTurn), timer.Gen)
}

// A turn that showed nothing in its time goes back to what the agent was
// doing, gives up its slot (no turn), and has the conversation forget it.
// What waited for its end goes.
func TestATurnThatShowedNothingIsDropped(t *testing.T) {
	t.Parallel()
	for _, before := range []State{Idle, WaitingUser, Discussion, WaitingMerge, Stalled} {
		t.Run(before.String(), func(t *testing.T) {
			t.Parallel()
			r, timer := unasked(t, before)
			require.Equal(t, Working, r.leaf())

			effects := r.fire(EmptyTurnDue{When: now(), Gen: timer.Gen})

			assert.Equal(t, before, r.leaf())
			assert.True(t, r.m.Is(NoTurn), "its slot is free: %v", r.m.Configuration())
			assert.Equal(t, "empty turn dropped: nothing sent into it and nothing shown in 2m0s", r.lastMove())
			assert.Equal(t, []ForgetTurn{{Gen: r.gen(GenConv)}}, effectsOf[ForgetTurn](effects))
			assert.Len(t, effectsOf[Deliver](effects), 1)
		})
	}
}

// A wait on the harness's API went with its retry as it was left: a turn
// dropped from one goes back to idle, to be delivered to.
func TestATurnDroppedFromAWaitOnTheAPIGoesBackToIdle(t *testing.T) {
	t.Parallel()
	for _, before := range []State{LimitWait, NetworkWait} {
		r, timer := unasked(t, before)
		r.fire(EmptyTurnDue{When: now(), Gen: timer.Gen})
		assert.Equal(t, Idle, r.leaf(), "from %v", before)

		// Whatever an earlier turn went back to.
		c := withConv(newCtx())
		c.Before = WaitingMerge
		r = restored(t, c, before)
		r.fire(TurnStarted{Conv: r.conv()})
		r.fire(EmptyTurnDue{When: now(), Gen: r.gen(GenEmptyTurn)})
		assert.Equal(t, Idle, r.leaf(), "from %v, after a turn from WaitingMerge", before)
	}
}

func TestATurnThatShowsItselfIsKept(t *testing.T) {
	t.Parallel()
	for name, show := range map[string]func(r *harnessRun) Event{
		"text, a tool or thinking": func(r *harnessRun) Event { return Progress{Conv: r.conv()} },
		"a permission request":     func(r *harnessRun) Event { return PermissionAsked{Conv: r.conv()} },
		"a message sent into it":   func(r *harnessRun) Event { return Delivered{Conv: r.conv(), Turn: true} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, timer := unasked(t, Idle)
			effects := r.fire(show(r))
			assert.Contains(t, effects, Effect(StopTimer{Name: TimerEmptyTurn}))
			r.names()

			r.fire(EmptyTurnDue{When: now(), Gen: timer.Gen})
			assert.True(t, r.m.Is(Turning), "still in its turn: %v", r.m.Configuration())
			assert.Empty(t, r.names())
		})
	}
}

// What an earlier conversation shows late says nothing of this one's turn.
func TestAnotherConversationsProgressDoesntShowTheTurn(t *testing.T) {
	t.Parallel()
	r, timer := unasked(t, Idle)
	effects := r.fire(Progress{Conv: Conv{When: now(), Gen: r.gen(GenConv) + 1}})
	assert.Empty(t, effects)
	r.fire(EmptyTurnDue{When: now(), Gen: timer.Gen})
	assert.Equal(t, Idle, r.leaf())
	assert.True(t, r.m.Is(NoTurn))
}

// A turn slop-bot delivered has nothing to show: it gets no timer.
func TestADeliveredTurnIsNotTimed(t *testing.T) {
	t.Parallel()
	r := restored(t, withConv(newCtx()), Idle)
	effects := r.fire(Delivered{Conv: r.conv(), Turn: true})
	effects = append(effects, r.fire(TurnStarted{Conv: r.conv()})...)
	assert.Empty(t, effectsOf[StartTimer](effects))
	assert.Equal(t, Working, r.leaf())
}

// A delivery reported after its turn ended (a kick-off's can be) says
// nothing of the next turn: that one is still timed.
func TestALateDeliveryLeavesTheNextTurnTimed(t *testing.T) {
	t.Parallel()
	r := restored(t, withConv(newCtx()), Idle)
	r.fire(Delivered{Conv: r.conv(), Turn: true})
	r.endTurn(harness.TurnCompleted, SettleFacts{})
	require.True(t, r.m.Is(NoTurn))

	r.fire(Delivered{Conv: r.conv(), KickOff: true})
	effects := r.fire(TurnStarted{Conv: r.conv()})
	assert.Len(t, effectsOf[StartTimer](effects), 1)
}

// An earlier turn's timer, due in a later turn, is stale.
func TestAnEarlierTurnsTimerDropsNothing(t *testing.T) {
	t.Parallel()
	r, first := unasked(t, Idle)
	r.endTurn(harness.TurnCompleted, SettleFacts{})
	require.True(t, r.m.Is(NoTurn))
	r.fire(TurnStarted{Conv: r.conv()})
	r.names()

	r.fire(EmptyTurnDue{When: now(), Gen: first.Gen})
	assert.True(t, r.m.Is(Turning))
	assert.Empty(t, r.names())
}

// The conversation's end of a forgotten turn closes its bracket: there is
// nothing to settle.
func TestAForgottenTurnsEndSettlesNothing(t *testing.T) {
	t.Parallel()
	r, timer := unasked(t, WaitingMerge)
	r.fire(EmptyTurnDue{When: now(), Gen: timer.Gen})
	r.names()

	effects := r.fire(TurnEnded{Conv: r.conv(), Outcome: harness.TurnForgotten})
	assert.Empty(t, effects)
	assert.Equal(t, WaitingMerge, r.leaf())
	assert.True(t, r.m.Is(NoTurn))
}

// An interrupt has nothing to stop in a turn that showed nothing: the turn
// is dropped at once (interrupted too, in case it was one after all), and
// the message goes.
func TestAnInterruptOfATurnThatShowedNothingDropsIt(t *testing.T) {
	t.Parallel()
	r, _ := unasked(t, WaitingMerge)
	effects := r.fire(Tell{When: now(), Interrupt: true})

	assert.Equal(t, WaitingMerge, r.leaf())
	assert.True(t, r.m.Is(NoTurn))
	assert.Equal(t, "empty turn dropped: interrupted, with nothing shown", r.lastMove())
	assert.Equal(t, []ForgetTurn{{Gen: r.gen(GenConv), Interrupt: true}}, effectsOf[ForgetTurn](effects))
	assert.Len(t, effectsOf[Deliver](effects), 1)
	assert.Empty(t, effectsOf[Interrupt](effects))
}

func TestAnInterruptOfATurnThatShowedItselfInterruptsIt(t *testing.T) {
	t.Parallel()
	r, _ := unasked(t, Idle)
	r.fire(Progress{Conv: r.conv()})
	effects := r.fire(Tell{When: now(), Interrupt: true})
	assert.Equal(t, []Effect{Interrupt{}}, effects)
	assert.True(t, r.m.Is(Turning))
}

// A person's turn is theirs, however quiet.
func TestAPersonsTurnIsNeverDropped(t *testing.T) {
	t.Parallel()
	r := joined(t)
	effects := r.fire(TurnStarted{Conv: r.conv()})
	timers := effectsOf[StartTimer](effects)
	if len(timers) > 0 {
		r.fire(EmptyTurnDue{When: now(), Gen: timers[0].Gen})
	}
	r.fire(Tell{When: now(), Interrupt: true})
	assert.Equal(t, Attached, r.leaf())
	assert.True(t, r.m.Is(Turning))
}

// A zero EmptyTurnAfter turns the check off.
func TestTheCheckIsOffAtZero(t *testing.T) {
	t.Parallel()
	c := withConv(newCtx())
	c.Policy.EmptyTurnAfter = 0
	r := restored(t, c, Idle)
	effects := r.fire(TurnStarted{Conv: r.conv()})
	assert.Empty(t, effectsOf[StartTimer](effects))
	assert.Equal(t, []Effect{Interrupt{}}, r.fire(Tell{When: now(), Interrupt: true}))
}

// The timer's time is the turn's start's, not when its owner gets to it.
func TestTheTimerIsDueFromTheTurnsStart(t *testing.T) {
	t.Parallel()
	r := restored(t, withConv(newCtx()), Idle)
	at := now()
	at.At = at.At.Add(time.Hour)
	effects := r.fire(TurnStarted{Conv: Conv{When: at, Gen: r.gen(GenConv)}})
	timers := effectsOf[StartTimer](effects)
	require.Len(t, timers, 1)
	assert.Equal(t, at.At.Add(testPolicy.EmptyTurnAfter), timers[0].At)
}

// A daemon stop waits for the turn under way: one that showed nothing is
// dropped all the same, so the stop needn't wait on it, but nothing new is
// delivered into the stop.
func TestATurnDroppedDuringAStopDeliversNothing(t *testing.T) {
	t.Parallel()
	r, timer := unasked(t, Idle)
	r.fire(StopBegun{When: now()})
	require.True(t, r.m.Is(Stopping))

	effects := r.fire(EmptyTurnDue{When: now(), Gen: timer.Gen})

	assert.True(t, r.m.Is(NoTurn))
	assert.Len(t, effectsOf[ForgetTurn](effects), 1)
	assert.Empty(t, effectsOf[Deliver](effects))
}
