package agentfsm

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

// The effects and events carry what their runners need (the step-3
// components in internal/agents).

// The hand-over's rotated token reaches the attach's answer, for the TUI's
// launch command; a release to the person rotates nothing.
func TestTheHandOverCarriesItsToken(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.fire(Attach{When: now(), Call: 7, Holder: "cli", Plan: PlanHandOver})
	effects := r.fire(HarnessExited{Conv: r.conv()})
	assert.Contains(t, effects, Effect(HandOver{Gen: r.gen(GenAttach), Holder: "cli", Rotate: true}))
	effects = r.fire(HandOverReady{When: now(), Gen: r.gen(GenAttach), Token: "tok"})
	assert.Contains(t, effects, Effect(Reply{Call: 7, Value: AttachDone{Token: "tok"}}))

	r = working(t)
	r.fire(Attach{When: now(), Call: 7, Holder: "cli", Plan: PlanHandOver, NoResume: true})
	effects = r.fire(HarnessExited{Conv: r.conv()})
	assert.Contains(t, effects, Effect(HandOver{Gen: r.gen(GenAttach), Holder: "cli", Rotate: false}))
}

// A join holds the lease its owner took before posting it; one the machine
// refuses lets it go.
func TestAJoinHoldsItsLease(t *testing.T) {
	t.Parallel()
	r := restored(t, withConv(newCtx()), Idle)
	r.fire(Attach{When: now(), Call: 5, Holder: "h", Plan: PlanJoin, LeaseTaken: true})
	assert.True(t, r.m.Context().Lease)
	assert.Contains(t, r.fire(HandBack{When: now(), Call: 6, Holder: "h"}), Effect(ReleaseLease{Holder: "h"}))
	assert.False(t, r.m.Context().Lease)

	r = restored(t, withConv(newCtx()), Idle)
	r.fire(DrainBegun{When: now()})
	assert.Equal(t, []Effect{ReleaseLease{Holder: "h"}, Reply{Call: 5, Err: ErrStopping}},
		r.fire(Attach{When: now(), Call: 5, Holder: "h", Plan: PlanJoin, LeaseTaken: true}))
}

// A hand-back's resume never takes back a lasting session (the person's is
// gone); a recovery's, an unpark's or a restart's does.
func TestAResumeSaysWhetherToAdopt(t *testing.T) {
	t.Parallel()
	r := handedOverRun(t)
	assert.False(t, effectsOf[ResumeConv](r.fire(HandBack{When: now(), Call: 4}))[0].Adopt)

	r = restored(t, newCtx(), Crashed)
	assert.True(t, effectsOf[ResumeConv](r.fire(Resume{When: now()}))[0].Adopt)

	r = parkedRun(t)
	assert.True(t, effectsOf[ResumeConv](r.fire(SlotServed{When: now()}))[0].Adopt)
}

// A hand-back's resume that came back under another conversation id records
// the old one with the hand-back.
func TestAHandBackRecordsAChangedConversation(t *testing.T) {
	t.Parallel()
	r := handedOverRun(t)
	r.fire(HandBack{When: now(), Call: 4})
	effects := r.fire(Resumed{When: now(), Gen: r.gen(GenConv), ConversationWas: "old"})
	assert.Contains(t, effects, Effect(Record{Type: api.EventHandedBack, Outcome: OutcomeResumed, ConversationWas: "old"}))
}

// Who may be in a session belongs to its conversation: a new one starts
// with nobody joined, and adopted only if it was taken back as it ran, so
// an agent adopted once and resumed later is parkable again.
func TestAPersonMayBeInOnlyTheConversationTheyWereIn(t *testing.T) {
	t.Parallel()
	r := restored(t, newCtx(), WaitingUser)
	r.fire(Resume{When: now()})
	r.fire(Resumed{When: now(), Gen: r.gen(GenConv), Adopted: true})
	require.True(t, r.m.Context().Adopted)
	r.fire(HarnessExited{Conv: r.conv(), Code: 1})
	r.fire(Resume{When: now()})
	r.fire(Resumed{When: now(), Gen: r.gen(GenConv)})
	assert.False(t, r.m.Context().Adopted)
	assert.True(t, parkable(r.m.Context(), r.m))

	r = joined(t)
	r.fire(HandBack{When: now(), Call: 4, Holder: "h", SessionGone: true})
	r.fire(Resumed{When: now(), Gen: r.gen(GenConv)})
	assert.False(t, r.m.Context().Joined)
}

// A hand-back to a live agent nobody attached is refused, letting nothing
// go; one to an agent that has died is answered ended, letting the
// caller's lease go.
func TestAHandBackToAnAgentNotAttached(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []Effect{Reply{Call: 4, Err: ErrNotAttached}}, working(t).fire(HandBack{When: now(), Call: 4, Holder: "h"}))
	assert.Equal(t, []Effect{ReleaseLease{Holder: "h"}, Reply{Call: 4, Value: OutcomeEnded}},
		restored(t, newCtx(), Crashed).fire(HandBack{When: now(), Call: 4, Holder: "h"}))
}
