package agentfsm

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// Tests of a drain of the agent's host: it is paused (parked) wherever it
// waits, and past the drain's timeout in its turn.

func (r *harnessRun) status() Status { return StatusOf(r.m, r.m.Context()) }

// An agent between turns is paused whatever it waits on, and keeps waiting
// on it: those a park to free a process leaves alone included.
func TestADrainPausesAnAgentWhereverItWaits(t *testing.T) {
	t.Parallel()
	for leaf, recorded := range map[State]state.AgentState{
		Idle: state.StateIdle, WaitingUser: state.StateWaitingUser, Discussion: state.StateDiscussion,
		WaitingMerge: state.StateWaitingMerge, Stalled: state.StateStalled, LimitWait: state.StateIdle, NetworkWait: state.StateIdle,
	} {
		t.Run(leaf.String(), func(t *testing.T) {
			t.Parallel()
			r := restored(t, withConv(newCtx()), leaf)
			require.True(t, r.status().Pausable)
			effects := r.fire(PauseChosen{When: now()})
			assert.Equal(t, []StopConv{{Grace: testPolicy.ParkGrace}}, effectsOf[StopConv](effects))
			assert.True(t, r.m.Is(Parking))
			assert.False(t, r.status().Pausable, "asked once")

			effects = r.fire(HarnessExited{Conv: r.conv()})
			assert.Equal(t, []Record{{Type: api.EventParked, State: recorded}}, effectsOf[Record](effects))
			assert.False(t, has[QueueForSlot](effects), "nothing to resume it for")
			assert.Equal(t, leaf, r.leaf())
			assert.True(t, r.m.Is(Parked))
			assert.Equal(t, t0, r.m.Context().ParkedAt)
		})
	}
}

// Nothing under way is paused: a pause waits for it.
func TestADrainWaitsForWhatIsUnderWay(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		run      func(t *testing.T) *harnessRun
		cuttable bool
	}{
		"starting":  {cuttable: true, run: func(t *testing.T) *harnessRun { r, _ := started(t); return r }},
		"in a turn": {cuttable: true, run: func(t *testing.T) *harnessRun { return working(t) }},
		"waiting for a permission answer": {cuttable: true, run: func(t *testing.T) *harnessRun {
			r := working(t)
			r.fire(PermissionAsked{r.conv()})
			return r
		}},
		"gone quiet in its turn": {cuttable: true, run: func(t *testing.T) *harnessRun {
			r := working(t)
			r.fire(StallDue{When: now(), After: time.Minute})
			require.Equal(t, Stalled, r.leaf())
			return r
		}},
		"settling": {run: func(t *testing.T) *harnessRun {
			r := working(t)
			r.fire(TurnEnded{Conv: r.conv(), Outcome: harness.TurnCompleted})
			return r
		}},
		"its done going through": {run: func(t *testing.T) *harnessRun {
			r := working(t)
			r.fire(Declare{When: now(), Decl: DeclDone, Summary: "s"})
			r.endTurn(harness.TurnCompleted, SettleFacts{})
			require.True(t, r.m.Is(Finishing))
			return r
		}},
		"a person joined to its session": {run: func(t *testing.T) *harnessRun {
			r := working(t)
			r.fire(Attach{When: now(), Call: 1, Holder: "cli", Plan: PlanJoin, LeaseTaken: true})
			return r
		}},
		"being handed to a person": {run: func(t *testing.T) *harnessRun {
			r := working(t)
			r.fire(Attach{When: now(), Call: 1, Holder: "cli", Plan: PlanHandOver})
			return r
		}},
		"being resumed": {run: func(t *testing.T) *harnessRun {
			r := restored(t, newCtx(), Idle)
			r.fire(Resume{When: now()})
			return r
		}},
		"taken back mid-turn, its turn not heard of yet": {cuttable: true, run: func(t *testing.T) *harnessRun {
			r := restored(t, newCtx(), Working)
			r.fire(Resume{When: now()})
			r.fire(Resumed{When: now(), Gen: r.gen(GenConv), Adopted: true, InTurn: true})
			return r
		}},
		"ending": {run: func(t *testing.T) *harnessRun {
			r := restored(t, withConv(newCtx()), Idle)
			r.fire(End{When: now(), Reason: EndCancelled})
			return r
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := tc.run(t)
			assert.False(t, r.status().Pausable)
			assert.Equal(t, tc.cuttable, r.status().Cuttable)
			assert.Empty(t, r.fire(PauseChosen{When: now()}))
			assert.False(t, r.m.Is(Parking))
			if !tc.cuttable {
				assert.Empty(t, r.fire(PauseCut{When: now()}))
				assert.False(t, r.m.Is(Parking))
			}
		})
	}
}

// A session taken back mid-turn is paused once that turn has ended.
func TestATurnTakenBackIsWaitedFor(t *testing.T) {
	t.Parallel()
	r := restored(t, newCtx(), Working)
	r.fire(Resume{When: now(), AdoptOnly: true})
	r.fire(Resumed{When: now(), Gen: r.gen(GenConv), Adopted: true, InTurn: true})
	assert.True(t, r.status().Turning, "before its TurnStarted comes")
	r.fire(TurnStarted{Conv: r.conv()})
	r.endTurn(harness.TurnCompleted, SettleFacts{OpenAsks: true})
	assert.True(t, r.status().Pausable)
}

// A turn that ended by itself, with messages to deliver, is paused before
// that delivery: what came waits in the inbox for the uncordon, and the
// agent isn't told its turn was cut short.
func TestATurnThatEndedByItselfIsntCutShortByAPause(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.endTurn(harness.TurnCompleted, SettleFacts{Pending: true})
	require.True(t, r.m.Is(NoTurn))
	require.True(t, r.status().Pausable, "its turn is over")
	effects := r.fire(PauseChosen{When: now()})
	assert.Equal(t, []StopConv{{Grace: testPolicy.ParkGrace}}, effectsOf[StopConv](effects))
	assert.Equal(t, Idle, r.leaf())

	effects = r.fire(HarnessExited{Conv: r.conv()})
	assert.True(t, r.m.Is(Parked))
	assert.Empty(t, effectsOf[Notify](effects))
	assert.Equal(t, []Record{{Type: api.EventParked, State: state.StateIdle}}, effectsOf[Record](effects))
	assert.Equal(t, Idle, r.leaf())

	// The delivery it was making comes back refused, as the host is paused.
	r.fire(DeliveryWaiting{Conv: r.conv()})
	assert.Equal(t, Idle, r.leaf())
	assert.True(t, r.m.Is(Parked))
}

// Past the drain's timeout the turn is interrupted and the process stopped;
// the agent has its turn to pick up, told once, and is queued for a slot.
func TestADrainsTimeoutCutsTheTurnShort(t *testing.T) {
	t.Parallel()
	// The interrupted turn may end, and settle, before the process has gone.
	for name, meanwhile := range map[string]func(r *harnessRun){
		"the process goes first": func(*harnessRun) {},
		"the turn ends first":    func(r *harnessRun) { r.endTurn(harness.TurnInterrupted, SettleFacts{Pending: true}) },
		"the turn ends first, with nothing waiting": func(r *harnessRun) {
			r.endTurn(harness.TurnInterrupted, SettleFacts{})
			require.True(t, r.m.Is(Parking))
		},
		"it had gone quiet": func(r *harnessRun) {
			r.fire(ParkRefused{When: now()})
			r.fire(StallDue{When: now()})
			require.Equal(t, Stalled, r.leaf())
			r.fire(PauseCut{When: now()})
			require.True(t, r.m.Is(Parking))
			r.endTurn(harness.TurnInterrupted, SettleFacts{})
		},
		"it is settling": func(r *harnessRun) {
			r.fire(TurnEnded{Conv: r.conv(), Outcome: harness.TurnInterrupted})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := working(t)
			effects := r.fire(PauseCut{When: now()})
			assert.Equal(t, []Effect{StopConv{Interrupt: true, Grace: testPolicy.ParkGrace}}, effects)
			assert.True(t, r.m.Is(Parking))
			meanwhile(r)

			effects = r.fire(HarnessExited{Conv: r.conv(), Code: 1})
			assert.Equal(t, Idle, r.leaf())
			assert.True(t, r.m.Is(Parked))
			assert.True(t, r.m.Is(NoTurn))
			assert.Equal(t, []Notify{{Notice: NoticeTurnCut}}, effectsOf[Notify](effects))
			assert.True(t, has[QueueForSlot](effects), "resumed with its next slot")
			assert.False(t, has[Recover](effects), "not a crash")
			assert.False(t, has[TellUser](effects))
			assert.Equal(t, []Record{{Type: api.EventParked, State: state.StateIdle}}, effectsOf[Record](effects))
		})
	}
}

// A done declared in the turn a timeout cut goes through all the same, if
// the turn's end is heard of before the process goes.
func TestADoneInACutTurnGoesThrough(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.fire(Declare{When: now(), Decl: DeclDone, Summary: "s"})
	r.fire(PauseCut{When: now()})
	assert.Equal(t, []Finish{{Summary: "s"}}, effectsOf[Finish](r.endTurn(harness.TurnInterrupted, SettleFacts{})))
	r.fire(HarnessExited{Conv: r.conv()})
	r.fire(Finished{When: now()})
	assert.Equal(t, Done, r.leaf())
}

// A person typing in the agent's TUI session refuses the stop, each time it
// is asked: said once, and told of the cut once.
func TestAPersonInTheSessionRefusesAPause(t *testing.T) {
	t.Parallel()
	t.Run("between turns", func(t *testing.T) {
		t.Parallel()
		r := restored(t, withConv(newCtx()), WaitingUser)
		r.fire(PauseChosen{When: now()})
		assert.Equal(t, []Record{{Type: api.EventParkRefused}}, effectsOf[Record](r.fire(ParkRefused{When: now()})))
		assert.Equal(t, t0, r.status().RefusedAt)
		assert.False(t, r.status().Parkable, "no park to free a process is asked of it again")
		require.True(t, r.status().Pausable, "a drain asks again")
		r.fire(PauseChosen{When: now()})
		assert.Empty(t, r.fire(ParkRefused{When: now()}))
	})
	t.Run("in a turn", func(t *testing.T) {
		t.Parallel()
		r := working(t)
		r.fire(PauseCut{When: now()})
		r.fire(ParkRefused{When: now()})
		assert.Equal(t, Working, r.leaf(), "its turn goes on")
		require.True(t, r.status().Cuttable, "a drain asks again")
		r.fire(PauseCut{When: now()})
		assert.Empty(t, r.fire(ParkRefused{When: now()}))
		r.endTurn(harness.TurnCompleted, SettleFacts{OpenAsks: true})
		assert.True(t, r.status().Pausable)
	})
}

// An agent whose process died, or was lost with the daemon, isn't started
// again while its host drains: it is paused, with any turn it lost to pick
// up. One that was waiting only goes on waiting.
func TestADrainPausesAnAgentWithNoProcess(t *testing.T) {
	t.Parallel()
	for leaf, tc := range map[State]struct {
		to     State
		queued bool
	}{
		Crashed: {Idle, true}, Exited: {Idle, true}, Working: {Idle, true}, Refining: {Idle, true}, Starting: {Idle, true}, Stalled: {Idle, true},
		Idle: {to: Idle}, WaitingUser: {to: WaitingUser}, Discussion: {to: Discussion}, WaitingMerge: {to: WaitingMerge}, LimitWait: {to: LimitWait}, NetworkWait: {to: NetworkWait},
	} {
		t.Run(leaf.String(), func(t *testing.T) {
			t.Parallel()
			r := restored(t, newCtx(), leaf)
			assert.Equal(t, []ResumeConv{{Gen: 1, Note: "n", Adopt: true, AdoptOnly: true}},
				effectsOf[ResumeConv](r.fire(Resume{When: now(), Note: "n", AdoptOnly: true})))
			effects := r.fire(ResumeFailed{When: now(), Gen: r.gen(GenConv), NoSession: true})
			assert.Equal(t, tc.to, r.leaf())
			assert.True(t, r.m.Is(Parked))
			assert.Equal(t, t0, r.m.Context().ParkedAt, "a restart leaves it paused")
			assert.Equal(t, tc.queued, has[QueueForSlot](effects))
			assert.False(t, r.status().ConvUp)

			// Uncordoned, it is resumed as any parked agent is.
			assert.Equal(t, []ResumeConv{{Gen: 2, Adopt: true}}, effectsOf[ResumeConv](r.fire(SlotServed{When: now()})))
			r.fire(Resumed{When: now(), Gen: r.gen(GenConv)})
			assert.True(t, r.m.Is(LifeLive))
		})
	}
}

// A death past the recovery limit doesn't give the agent up while its host
// drains, which would lose its ticket: it is paused, and the next death once
// it runs again decides.
func TestADrainPausesAnAgentPastTheRecoveryLimit(t *testing.T) {
	t.Parallel()
	c := newCtx()
	c.Recoveries = testPolicy.Recoveries
	r := restored(t, c, Crashed)
	require.True(t, has[ResumeConv](r.fire(Resume{When: now(), Recovery: true, AdoptOnly: true})))
	r.fire(ResumeFailed{When: now(), Gen: r.gen(GenConv), NoSession: true})
	assert.Equal(t, Idle, r.leaf())
	require.True(t, r.m.Is(Parked))

	r.fire(SlotServed{When: now()})
	r.fire(Resumed{When: now(), Gen: r.gen(GenConv)})
	require.True(t, r.m.Is(LifeLive))
	r.fire(HarnessExited{Conv: r.conv(), Code: 1})
	r.fire(Resume{When: now(), Recovery: true})
	assert.Equal(t, Released, r.leaf())
}

// Only a missing session pauses it: one that is there and can't be taken
// back gives the agent up, as it does outside a drain.
func TestASessionThatCantBeTakenBackIsStillGivenUp(t *testing.T) {
	t.Parallel()
	r := restored(t, newCtx(), Crashed)
	r.fire(Resume{When: now(), AdoptOnly: true})
	r.fire(ResumeFailed{When: now(), Gen: r.gen(GenConv), Err: "no"})
	assert.Equal(t, Released, r.leaf())
}

// The turn's own clock starts with the turn, not with each sign of it.
func TestATurnsStartIsKept(t *testing.T) {
	t.Parallel()
	r := restored(t, withConv(newCtx()), Idle)
	assert.Zero(t, r.status().TurnSince)
	r.fire(Delivered{Conv: r.conv(), Turn: true})
	later := r.conv()
	later.At = t0.Add(time.Minute)
	r.fire(TurnStarted{Conv: later})
	assert.Equal(t, t0, r.status().TurnSince)
	r.endTurn(harness.TurnCompleted, SettleFacts{OpenAsks: true})
	assert.Zero(t, r.status().TurnSince)
}
