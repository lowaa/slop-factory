package agentfsm

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Neither a resume nor a give-up touches an agent a person holds, one being
// handed to a person, one a park is stopping, or one whose done is being
// carried out: nothing starts under them, and nothing is cleaned up from
// under them.
func TestResumeAndGiveUpLeaveAHeldAgentAlone(t *testing.T) {
	t.Parallel()
	for name, setup := range map[string]func(t testing.TB) *harnessRun{
		"handed over to a person": handedOverRun,
		"a hand-over in flight": func(t testing.TB) *harnessRun {
			r := working(t)
			r.fire(Attach{When: now(), Call: 7, Plan: PlanHandOver, NoResume: true})
			r.fire(HarnessExited{Conv: r.conv()})
			return r
		},
		"parking":   func(t testing.TB) *harnessRun { return restored(t, newCtx(), Idle, Parking) },
		"finishing": func(t testing.TB) *harnessRun { return restored(t, newCtx(), Idle, Finishing) },
		// A parked agent is resumed when it is served a slot, not by a
		// recovery's Resume; a give-up ends it
		// (TestAParkedAgentGivenUpEnds).
		"parked": func(t testing.TB) *harnessRun { return restored(t, newCtx(), Idle, Parked) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := setup(t)
			before := r.m.Configuration()
			assert.Empty(t, r.fire(Resume{When: now()}), "resume")
			assert.False(t, r.m.Context().Resuming)
			if name != "parked" {
				assert.Empty(t, r.fire(GiveUp{When: now()}), "give up")
			}
			assert.Equal(t, before, r.m.Configuration())
		})
	}
}

// An end that overtakes a hand-over whose lease is being taken lets the
// lease go: the hand-over's outcome is then stale.
func TestAnEndDuringAHandOverLetsTheLeaseGo(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.fire(Attach{When: now(), Call: 7, Holder: "cli", Plan: PlanHandOver})
	r.fire(HarnessExited{Conv: r.conv()})
	attach := r.gen(GenAttach)
	effects := r.fire(End{When: now()})
	assert.Contains(t, effects, Effect(ReleaseLease{Holder: "cli"}))
	assert.Contains(t, effects, Effect(Reply{Call: 7, Err: ErrNotLive}))
	assert.Empty(t, r.fire(HandOverReady{When: now(), Gen: attach}))
	assert.Equal(t, Done, r.leaf())
}

// A hand-back to an agent that has ended lets the lease go, as there is no
// attach left to keep it for; one refused for a stop keeps it.
func TestAHandBackToAnEndedAgentLetsTheLeaseGo(t *testing.T) {
	t.Parallel()
	r := joined(t)
	r.fire(End{When: now()})
	effects := r.fire(HandBack{When: now(), Call: 4, Holder: "h"})
	assert.Equal(t, []Effect{ReleaseLease{Holder: "h"}, Reply{Call: 4, Value: OutcomeEnded}}, effects)

	r = handedOverRun(t)
	r.fire(DrainBegun{When: now()})
	assert.Equal(t, []Effect{Reply{Call: 4, Err: ErrStopping}}, r.fire(HandBack{When: now(), Call: 4}))
}

func TestAttachCannotFollowAReplacedConversation(t *testing.T) {
	t.Parallel()
	r := working(t)
	effects := r.fire(Attach{When: now(), Call: 7, Plan: PlanHandOver, Gen: r.gen(GenConv) + 1})
	assert.Contains(t, effects, Effect(Reply{Call: 7, Err: ErrNotLive}))
}
