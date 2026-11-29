package agentfsm

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A failed hand-over lets its lease go once: the hand-back it raises has no
// lease of its own to let go.
func TestAFailedHandOverLetsTheLeaseGoOnce(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.fire(Attach{When: now(), Call: 7, Holder: "cli", Plan: PlanHandOver})
	r.fire(HarnessExited{Conv: r.conv()})
	effects := r.fire(HandOverFailed{When: now(), Gen: r.gen(GenAttach), Err: "token"})
	assert.Equal(t, []ReleaseLease{{Holder: "cli"}}, effectsOf[ReleaseLease](effects))
}

// An attach given up before its TUI started took no lease, so its hand-back
// lets none go.
func TestAnAbandonedAttachLetsNoLeaseGo(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.fire(Attach{When: now(), Call: 7, Holder: "cli", Plan: PlanHandOver})
	r.fire(AttachAbandoned{When: now(), Call: 7})
	effects := r.fire(HarnessExited{Conv: r.conv()})
	assert.Empty(t, effectsOf[ReleaseLease](effects))
	assert.True(t, has[ResumeConv](effects))
}

// A hand-back during the hand-over's lease taking is refused, keeping the
// lease, so the agent is attached holding it.
func TestAHandBackDuringTheHandOverKeepsTheLease(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.fire(Attach{When: now(), Call: 7, Holder: "cli", Plan: PlanHandOver})
	r.fire(HarnessExited{Conv: r.conv()})
	assert.Equal(t, []Effect{Reply{Call: 4, Err: ErrNotAttached}}, r.fire(HandBack{When: now(), Call: 4, Holder: "cli"}))
	r.fire(HandOverReady{When: now(), Gen: r.gen(GenAttach)})
	assert.Equal(t, Attached, r.leaf())
	assert.True(t, r.m.Context().Lease)
}

// A recovery under way when a drain begins may still give up on its agent:
// the drain starts nothing new, but doesn't stop what already runs.
func TestAGiveUpDuringADrainReleases(t *testing.T) {
	t.Parallel()
	c := newCtx()
	c.Recovering = true
	r := restored(t, c, Crashed)
	r.fire(DrainBegun{When: now()})
	r.fire(GiveUp{When: now()})
	assert.Equal(t, Released, r.leaf())
}

// A joined session can't be released to the person: they work in
// slop-bot's session.
func TestAJoinCantRelease(t *testing.T) {
	t.Parallel()
	r := restored(t, withConv(newCtx()), Idle)
	assert.Equal(t, []Effect{Reply{Call: 5, Err: ErrNoHandOver}},
		r.fire(Attach{When: now(), Call: 5, Holder: "h", Plan: PlanJoin, NoResume: true}))
	assert.Equal(t, Idle, r.leaf())
}

// A declared-done hand-back keeps its lease until the finish goes through.
// If a drain lands and the finish fails, the hand-back is refused for the
// stop and the agent stays attached, holding the lease, for the next daemon.
func TestADrainDuringAFailedFinishKeepsTheLease(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.fire(Attach{When: now(), Call: 7, Holder: "cli", Plan: PlanHandOver})
	r.fire(HarnessExited{Conv: r.conv()})
	r.fire(HandOverReady{When: now(), Gen: r.gen(GenAttach)})
	r.fire(Declare{When: now(), Decl: DeclDone})
	effects := r.fire(HandBack{When: now(), Call: 4, Holder: "cli", Why: "detached"})
	assert.Empty(t, effectsOf[ReleaseLease](effects), "not until the finish goes through")
	r.fire(DrainBegun{When: now()})
	effects = r.fire(FinishFailed{When: now(), Err: "no"})
	assert.Contains(t, effects, Effect(Reply{Call: 4, Err: ErrStopping}))
	assert.Empty(t, effectsOf[ReleaseLease](effects))
	assert.Equal(t, Attached, r.leaf())
	assert.True(t, r.m.Context().Lease)
}
