package agentfsm

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

// A join records the attach beginning, then done, as a hand-over does.
func TestAJoinRecordsAttachingThenAttached(t *testing.T) {
	t.Parallel()
	r, _ := started(t)
	records := effectsOf[Record](r.fire(Attach{When: now(), Call: 5, Plan: PlanJoin}))
	assert.Equal(t, []Record{{Type: api.EventAttaching}, {Type: api.EventAttached}}, records)
}

// A join that's to come now interrupts the turn the person joins: they
// take it from where it stopped.
func TestAJoinNowInterruptsTheTurn(t *testing.T) {
	t.Parallel()
	r := working(t)
	effects := r.fire(Attach{When: now(), Call: 5, Holder: "cli", Now: true, Plan: PlanJoin, LeaseTaken: true})
	assert.Contains(t, effects, Effect(Interrupt{}))
	assert.Equal(t, Attached, r.leaf())
	assert.False(t, handOverCurrent.Fn(r.m.Context(), Attach{}, r.m), "only a hand-over's outcome is one")
}

// A session that doesn't outlive the daemon, or can't be joined, isn't.
func TestAJoinNeedsTheCapabilities(t *testing.T) {
	t.Parallel()
	for _, caps := range []harness.Capabilities{{Joinable: true}, {OutlivesDaemon: true}} {
		c := withConv(newCtx())
		c.Caps = caps
		r := restored(t, c, Idle)
		assert.Equal(t, []Effect{Reply{Call: 5, Err: ErrNoHandOver}}, r.fire(Attach{When: now(), Call: 5, Plan: PlanJoin}), "%+v", caps)
		assert.Equal(t, Idle, r.leaf())
	}
}

func TestAHandBackThatFinishesRecordsIt(t *testing.T) {
	t.Parallel()
	r := handedOverRun(t)
	r.fire(Declare{When: now(), Decl: DeclDone})
	r.fire(HandBack{When: now(), Call: 4, Why: "detached"})
	effects := r.fire(Finished{When: now()})
	assert.Contains(t, effects, Effect(Record{Type: api.EventHandedBack, Why: "detached", Outcome: OutcomeFinished}))
}

// A resume that took back a session outliving the daemon marks it adopted,
// so it is never parked: a person may be in it.
func TestAnAdoptedSessionIsntParked(t *testing.T) {
	t.Parallel()
	r := restored(t, newCtx(), WaitingUser)
	r.fire(Resume{When: now()})
	r.fire(Resumed{When: now(), Gen: r.gen(GenConv), Adopted: true})
	assert.True(t, r.m.Context().Adopted)
	assert.False(t, parkable(r.m.Context(), r.m))
}

// A programmatic session taken back after a restart has nobody in it: it
// is parked like any other.
func TestAnAdoptedSessionNobodyCanJoinIsParked(t *testing.T) {
	t.Parallel()
	c := newCtx()
	c.Caps = harness.Capabilities{OutlivesDaemon: true, MidTurnSteer: true}
	r := restored(t, c, WaitingUser)
	r.fire(Resume{When: now()})
	r.fire(Resumed{When: now(), Gen: r.gen(GenConv), Adopted: true})
	assert.True(t, r.m.Context().Adopted)
	assert.True(t, parkable(r.m.Context(), r.m))
}

// The owner gives up only on an agent with nothing running.
func TestAGiveUpWithAConversationRunningIsDropped(t *testing.T) {
	t.Parallel()
	r := working(t)
	assert.Empty(t, r.fire(GiveUp{When: now()}))
	assert.Equal(t, Working, r.leaf())
}

func TestAPersonsCompletedTurnResetsRecoveries(t *testing.T) {
	t.Parallel()
	r := joined(t)
	r.m.Context().Recoveries = 2
	r.fire(TurnStarted{Conv: r.conv()})
	r.fire(TurnEnded{Conv: r.conv(), Outcome: harness.TurnFailed})
	assert.Equal(t, 2, r.m.Context().Recoveries)
	r.fire(TurnStarted{Conv: r.conv()})
	r.fire(TurnEnded{Conv: r.conv(), Outcome: harness.TurnCompleted})
	assert.Zero(t, r.m.Context().Recoveries)
}
