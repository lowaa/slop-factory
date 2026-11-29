package agentfsm

import (
	"testing"

	"github.com/stretchr/testify/assert"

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

// A hand-back that replaces a joined session before its exit is seen
// queues again what the session held: the exit, now stale, won't. Only an
// accepted hand-back lets the lease go.
func TestAHandBackReplacingASessionRequeues(t *testing.T) {
	t.Parallel()
	r := joined(t)
	effects := r.fire(HandBack{When: now(), Call: 4, Holder: "h", SessionGone: true})
	assert.Contains(t, effects, Effect(Requeue{}))
	assert.Contains(t, effects, Effect(ReleaseLease{Holder: "h"}))
	assert.Empty(t, r.fire(HarnessExited{Conv: Conv{When: now(), Gen: r.gen(GenConv) - 1}}), "the old exit is stale")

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
