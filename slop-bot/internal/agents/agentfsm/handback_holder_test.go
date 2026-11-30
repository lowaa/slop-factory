package agentfsm

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A hand-back is its holder's: one from another (a sweep that read a lease
// someone has since taken) is refused, and the attach goes on.
func TestAHandBackFromAnotherHolderIsRefused(t *testing.T) {
	t.Parallel()
	r := joined(t) // held by "h"
	effects := r.fire(HandBack{When: now(), Call: 4, Holder: "someone else"})
	assert.Equal(t, []Effect{Reply{Call: 4, Err: ErrNotAttached}}, effects)
	assert.Equal(t, Attached, r.leaf())
	assert.True(t, r.m.Context().Joined)
}

// A second hand-back while the first's resume is under way is refused: the
// first is still waiting for its answer.
func TestASecondHandBackWhileResumingIsRefused(t *testing.T) {
	t.Parallel()
	r := handedOverRun(t)
	r.fire(HandBack{When: now(), Call: 4})
	effects := r.fire(HandBack{When: now(), Call: 5})
	assert.Equal(t, []Effect{Reply{Call: 5, Err: ErrNotAttached}}, effects)
	assert.Equal(t, CallID(4), r.m.Context().Pending.HandBack)
	assert.Contains(t, r.fire(Resumed{When: now(), Gen: r.gen(GenConv)}), Effect(Reply{Call: 4, Value: OutcomeResumed}))
}

// A delivery outcome decided before an attach that lands during it leaves
// the agent where it is.
func TestADeliveryOutcomeDuringAnAttachLeavesTheAgent(t *testing.T) {
	t.Parallel()
	for name, ev := range map[string]func(r *harnessRun) Event{
		"no slot":     func(r *harnessRun) Event { return DeliveryWaiting{r.conv()} },
		"held":        func(r *harnessRun) Event { return DeliveryHeld{Conv: r.conv()} },
		"unsubmitted": func(r *harnessRun) Event { return DeliveryUnsubmitted{Conv: r.conv()} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := restored(t, withConv(newCtx()), WaitingUser)
			r.fire(Attach{When: now(), Call: 7, Holder: "h", Plan: PlanHandOver})
			require.True(t, r.m.Is(Attaching))
			effects := r.fire(ev(r))
			assert.Equal(t, WaitingUser, r.leaf())
			assert.False(t, has[TellUser](effects))
		})
	}
}

// An agent whose harness dies while it finishes, and whose finish then
// fails, is recovered: the Resume the exit's recovery sent was dropped while
// the finish ran.
func TestACrashDuringAFailedFinishIsRecovered(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.fire(Declare{When: now(), Decl: DeclDone})
	r.endTurn("completed", SettleFacts{})
	require.True(t, r.m.Is(Finishing))
	r.fire(HarnessExited{Conv: r.conv(), Code: 1})
	assert.Empty(t, r.fire(Resume{When: now()}), "dropped while it finishes")
	effects := r.fire(FinishFailed{When: now(), Err: "no"})
	assert.Contains(t, effects, Effect(Recover{}))
	assert.True(t, r.m.Is(LifeLive))
	assert.True(t, has[ResumeConv](r.fire(Resume{When: now()})))
}
