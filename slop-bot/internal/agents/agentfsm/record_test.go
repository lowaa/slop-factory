package agentfsm

import (
	"testing"
	"time"

	"github.com/lowaa/go-statechart"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// moved is what state.db would record of the last microstep that moved the
// Activity leaf since the last call.
func (r *harnessRun) moved() *Move {
	r.t.Helper()
	var last *Move
	for _, s := range r.steps {
		if s.from != s.to {
			last = s.move
		}
	}
	r.steps = nil
	require.NotNil(r.t, last, "no move")
	return last
}

// The reason recorded is the Activity region's transition, once, with the
// detail its actions noted (today's "exit 3", "attached by cli"); a move to
// released is a give-up only when slop-bot gave up.
func TestAMoveRecordsTheActivityRegionsReason(t *testing.T) {
	t.Parallel()
	attach := func(r *harnessRun, noResume bool) {
		r.fire(Attach{When: now(), Call: 7, Holder: "cli", Plan: PlanHandOver, NoResume: noResume})
		r.fire(HarnessExited{Conv: r.conv()})
		r.fire(HandOverReady{When: now(), Gen: r.gen(GenAttach)})
	}
	attached := func(t testing.TB) *harnessRun {
		r := working(t)
		attach(r, false)
		r.steps = nil
		return r
	}
	idle := func(t testing.TB) *harnessRun { return restored(t, withConv(newCtx()), Idle) }
	crashed := func(t testing.TB) *harnessRun { return restored(t, newCtx(), Crashed) }
	for name, c := range map[string]struct {
		setup   func(t testing.TB) *harnessRun
		path    func(r *harnessRun)
		to      state.AgentState
		reason  string
		givenUp bool
	}{
		"a turn, named by two regions": {
			setup: func(t testing.TB) *harnessRun { r, _ := started(t); return r },
			path:  func(r *harnessRun) { r.fire(TurnStarted{Conv: r.conv()}) },
			to:    state.StateWorking, reason: "turn started",
		},
		"a stall": {
			setup: working,
			path:  func(r *harnessRun) { r.fire(StallDue{When: now(), After: 5 * time.Minute}) },
			to:    state.StateStalled, reason: "no activity: 5m0s",
		},
		"a failed turn": {
			setup: working,
			path: func(r *harnessRun) {
				r.endTurn(harness.TurnFailed, SettleFacts{Outcome: harness.TurnFailed, Text: "rate limited"})
			},
			to: state.StateStalled, reason: "turn failed: rate limited",
		},
		"a failed turn that said nothing": {
			setup: working,
			path:  func(r *harnessRun) { r.endTurn(harness.TurnFailed, SettleFacts{Outcome: harness.TurnFailed}) },
			to:    state.StateStalled, reason: "turn failed",
		},
		"a crash": {
			setup: working,
			path:  func(r *harnessRun) { r.fire(HarnessExited{Conv: r.conv(), Code: 3, Err: "killed"}) },
			to:    state.StateCrashed, reason: "exit non-zero: 3: killed",
		},
		"a crash with no error": {
			setup: working,
			path:  func(r *harnessRun) { r.fire(HarnessExited{Conv: r.conv(), Code: 3}) },
			to:    state.StateCrashed, reason: "exit non-zero: 3",
		},
		"a clean exit": {
			setup: working,
			path:  func(r *harnessRun) { r.fire(HarnessExited{Conv: r.conv()}) },
			to:    state.StateExited, reason: "exit 0",
		},
		"a clean exit with an error": {
			setup: working,
			path:  func(r *harnessRun) { r.fire(HarnessExited{Conv: r.conv(), Err: "eof"}) },
			to:    state.StateExited, reason: "exit 0: 0: eof",
		},
		"an attach": {
			setup: working,
			path:  func(r *harnessRun) { attach(r, false) },
			to:    state.StateAttached, reason: "attached: cli",
		},
		"a join": {
			setup: idle,
			path: func(r *harnessRun) {
				r.fire(Attach{When: now(), Call: 5, Holder: "cli", Plan: PlanJoin, LeaseTaken: true})
			},
			to: state.StateAttached, reason: "attached: cli",
		},
		"a release to the person": {
			setup: working,
			path:  func(r *harnessRun) { attach(r, true) },
			to:    state.StateReleased, reason: "released: cli",
		},
		"a hand-back rejoined": {
			setup: idle,
			path: func(r *harnessRun) {
				r.fire(Attach{When: now(), Call: 5, Holder: "cli", Plan: PlanJoin, LeaseTaken: true})
				r.fire(HandBack{When: now(), Call: 4, Holder: "cli", Why: "detached"})
			},
			to: state.StateIdle, reason: "handed back: detached",
		},
		"a hand-back resumed": {
			setup: attached,
			path: func(r *harnessRun) {
				r.fire(HandBack{When: now(), Call: 4, Holder: "cli", Why: "detached"})
				r.fire(Resumed{When: now(), Gen: r.gen(GenConv)})
			},
			to: state.StateStarting, reason: "handed back: detached",
		},
		"a hand-back that can't resume": {
			setup: attached,
			path: func(r *harnessRun) {
				r.fire(HandBack{When: now(), Call: 4, Holder: "cli", Why: "detached"})
				r.fire(ResumeFailed{When: now(), Gen: r.gen(GenConv), Err: "no session"})
			},
			to: state.StateCrashed, reason: "couldn't resume after an attach: no session",
		},
		"a give-up": {
			setup: crashed,
			path:  func(r *harnessRun) { r.fire(GiveUp{When: now(), Why: "crashed 3 times"}) },
			to:    state.StateReleased, reason: "given up: crashed 3 times", givenUp: true,
		},
		"a recovery that can't resume": {
			setup: crashed,
			path: func(r *harnessRun) {
				r.fire(Resume{When: now()})
				r.fire(ResumeFailed{When: now(), Gen: r.gen(GenConv), Err: "no session"})
			},
			to: state.StateReleased, reason: "not resumed: no session", givenUp: true,
		},
		"a hand-back cut short by a restart": {
			setup: func(t testing.TB) *harnessRun { return restored(t, newCtx(), Attached) },
			path:  func(r *harnessRun) { r.fire(Restored{When: now()}) },
			to:    state.StateStarting, reason: "an interrupted hand-back",
		},
		"an attach cut short by a restart": {
			setup: func(t testing.TB) *harnessRun { return restored(t, newCtx(), WaitingUser) },
			path:  func(r *harnessRun) { r.fire(Restored{When: now(), Lease: true, Holder: "cli"}) },
			to:    state.StateAttached, reason: "attached at restart: cli",
		},
		"a start given up, its ticket left": {
			setup: func(t testing.TB) *harnessRun { return restored(t, newCtx(), Starting) },
			path:  func(r *harnessRun) { r.fire(GiveUp{When: now(), Why: "failed to start", LeaveTicket: true}) },
			to:    state.StateReleased, reason: "given up: failed to start", givenUp: true,
		},
		"an end, beside the Lifecycle's": {
			setup: func(t testing.TB) *harnessRun { return restored(t, newCtx(), Idle) },
			path:  func(r *harnessRun) { r.fire(End{When: now(), Reason: EndCancelled}) },
			to:    state.StateDone, reason: EndCancelled,
		},
		"an end by the conversation's exit": {
			setup: working,
			path: func(r *harnessRun) {
				r.fire(End{When: now(), Forced: true, Reason: EndMarkedDone})
				r.fire(HarnessExited{Conv: r.conv()})
			},
			to: state.StateDone, reason: EndMarkedDone,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := c.setup(t)
			r.steps = nil
			c.path(r)
			mv := r.moved()
			assert.Equal(t, c.to, mv.State)
			assert.Equal(t, c.reason, mv.Reason)
			assert.Equal(t, c.givenUp, mv.GivenUp)
		})
	}
}

// A move carries the agent, its ticket and the persisted context as the
// microstep left them; a step that doesn't move the Activity leaf has no
// reason, whichever region took it.
func TestAMoveCarriesThePersistedContext(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.fire(Declare{When: now(), Decl: DeclMerge, Summary: "PR 4"})
	require.Len(t, r.steps, 1)
	assert.Equal(t, &Move{
		Agent: "a-1", Ticket: "T-1",
		Persisted: Persisted{State: state.StateWorking, Decl: DeclMerge, Summary: "PR 4"},
	}, r.steps[0].move)

	r = handedOverRun(t)
	r.fire(HandBack{When: now(), Call: 4})
	r.fire(Resumed{When: now(), Gen: r.gen(GenConv)})
	assert.True(t, r.moved().HoldsSlot, "a hand-back carries its slot")

	r = restored(t, withConv(newCtx()), WaitingUser)
	r.fire(ParkChosen{When: now()})
	require.Len(t, r.steps, 1)
	assert.Empty(t, r.steps[0].move.Reason, "parking moves the Lifecycle")
	assert.Equal(t, state.StateWaitingUser, r.steps[0].move.State)
}

func TestAMoveNeedsAnActivityLeaf(t *testing.T) {
	t.Parallel()
	_, ok := MoveOf(mustDefinition(t), &Commit{To: &statechart.Snapshot[State]{}, After: newCtx()})
	assert.False(t, ok)
}

// A start's event is a kind of its own, never a resume's outcome.
func TestAStartIsNoResumesOutcome(t *testing.T) {
	t.Parallel()
	assert.Equal(t, KindSpawned, Spawned{}.Kind())
	c := withConv(newCtx())
	c.Resuming = true
	assert.False(t, resumeOutcomeCurrent(c, Spawned{now()}))
	assert.True(t, resumeOutcomeCurrent(c, Resumed{When: now(), Gen: genOf(c, GenConv)}))
}

func TestStatusIsWhatTheGuardsSay(t *testing.T) {
	t.Parallel()
	r := working(t)
	st := StatusOf(r.m, r.m.Context())
	assert.Equal(t, state.StateWorking, st.State)
	assert.True(t, st.Active && st.Turning && st.ConvUp)
	assert.False(t, st.Parkable || st.Ended || st.Held)

	r.endTurn(harness.TurnCompleted, SettleFacts{OpenAsks: true})
	st = StatusOf(r.m, r.m.Context())
	assert.Equal(t, state.StateWaitingUser, st.State)
	assert.True(t, st.Parkable, "waiting on the user, between turns")
	assert.False(t, st.Active || st.Turning)

	r.fire(ParkChosen{When: now()})
	assert.True(t, StatusOf(r.m, r.m.Context()).Parking)
	r.fire(HarnessExited{Conv: r.conv()})
	st = StatusOf(r.m, r.m.Context())
	assert.True(t, st.Parked && !st.ConvUp)
	assert.Equal(t, state.StateWaitingUser, st.State, "a park keeps the state")
}

// Only the Activity region's notes are a move's detail: another region's
// action in the same microstep notes something of its own.
func TestAMoveTakesOnlyTheActivityRegionsNotes(t *testing.T) {
	t.Parallel()
	def := mustDefinition(t)
	snap := func(leaf State) *statechart.Snapshot[State] {
		s, err := def.Complete(&statechart.Snapshot[State]{Leaves: []State{leaf}})
		require.NoError(t, err)
		return s
	}
	mv, ok := MoveOf(def, &Commit{
		From: snap(Working), To: snap(Stalled), After: newCtx(),
		Taken: []statechart.Taken[State]{{Name: "stalled", Region: Activity, From: Working, To: Stalled}},
		Notes: []statechart.Note[State]{
			{Text: "from the lifecycle", Region: Lifecycle},
			{Text: "no activity", Region: Activity, Transition: "stalled"},
		},
	})
	require.True(t, ok)
	assert.Equal(t, "stalled: no activity", mv.Reason)
}
