package agentfsm

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// A Finish takes the declaration it carries out, so a turn's end while it
// is owed issues no second, whatever the Lifecycle is doing: finishing,
// attaching or stopping with the daemon.
func TestAFinishIsIssuedOnce(t *testing.T) {
	t.Parallel()
	for name, meanwhile := range map[string]func(r *harnessRun){
		"finishing": func(*harnessRun) {},
		"attaching": func(r *harnessRun) { r.fire(Attach{When: now(), Call: 7, Holder: "cli", Plan: PlanHandOver}) },
		"stopping":  func(r *harnessRun) { r.fire(StopBegun{When: now()}) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := working(t)
			r.fire(Declare{When: now(), Decl: DeclDone, Summary: "s"})
			meanwhile(r)
			first := r.endTurn(harness.TurnCompleted, SettleFacts{})
			require.Equal(t, []Finish{{Summary: "s"}}, effectsOf[Finish](first))
			assert.True(t, r.m.Context().FinishOwed)
			r.fire(Delivered{Conv: r.conv(), Turn: true})
			r.fire(TurnStarted{Conv: r.conv()})
			assert.Empty(t, effectsOf[Finish](r.endTurn(harness.TurnCompleted, SettleFacts{})))
			// A done declared again while the first is owed waits for it.
			r.fire(Declare{When: now(), Decl: DeclDone, Summary: "again"})
			r.fire(Delivered{Conv: r.conv(), Turn: true})
			r.fire(TurnStarted{Conv: r.conv()})
			assert.Empty(t, effectsOf[Finish](r.endTurn(harness.TurnCompleted, SettleFacts{})))
		})
	}
}

// An attach that interrupted the turn says so in its records, on the
// hand-over's path as on a join's.
func TestAnAttachRecordsItsNow(t *testing.T) {
	t.Parallel()
	r := working(t)
	effects := r.fire(Attach{When: now(), Call: 7, Holder: "cli", Plan: PlanHandOver, Now: true})
	r.fire(HarnessExited{Conv: r.conv()})
	effects = append(effects, r.fire(HandOverReady{When: now(), Gen: r.gen(GenAttach)})...)
	assert.Equal(t, []Record{{Type: api.EventAttaching, Holder: "cli", Now: true}, {Type: api.EventAttached, Holder: "cli", Now: true}},
		effectsOf[Record](effects))
}

// A park a daemon stop overtook still records the park when its stop completes:
// the agent is parked for the next daemon either way.
func TestAParkAStopOvertookIsRecorded(t *testing.T) {
	t.Parallel()
	r := restored(t, withConv(newCtx()), WaitingUser)
	r.fire(ParkChosen{When: now()})
	r.fire(StopBegun{When: now()})
	effects := r.fire(HarnessExited{Conv: r.conv()})
	assert.Equal(t, []Record{{Type: api.EventParked, State: state.StateWaitingUser}}, effectsOf[Record](effects))
	assert.Equal(t, WaitingUser, r.leaf())
	assert.False(t, r.m.Context().ParkStopping)
}

// A give-up for a parked agent ends it released, and it is no longer
// parked.
func TestAParkedAgentGivenUpEnds(t *testing.T) {
	t.Parallel()
	r := parkedRun(t)
	effects := r.fire(GiveUp{When: now(), Why: "too many"})
	assert.Equal(t, Released, r.leaf())
	assert.True(t, r.m.Is(Ending))
	assert.Equal(t, []Record{{Type: api.EventReleased, Why: "too many"}}, effectsOf[Record](effects))
}
