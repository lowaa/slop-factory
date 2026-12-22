package agentfsm

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// Each nudge is counted in the context, which the commit persists, and a
// delivery of anything but nudges ends their run.
func TestTheMachineCountsNudgesInARow(t *testing.T) {
	t.Parallel()
	r := working(t)
	for want := 1; want <= 2; want++ {
		effects := r.endTurn(harness.TurnCompleted, SettleFacts{})
		assert.Equal(t, []Nudge{{Count: want}}, effectsOf[Nudge](effects))
		assert.Equal(t, want, r.m.Context().Nudges)
		r.fire(Delivered{Conv: r.conv(), Turn: true, Nudges: true})
		require.Equal(t, want, r.m.Context().Nudges, "a nudge delivered isn't work")
	}
	r.fire(Delivered{Conv: r.conv(), Nudges: false})
	assert.Zero(t, r.m.Context().Nudges, "a message delivered ends the run")
	r.steps = nil
}

// A new agent's kick-off takes its first turn, unless that turn's events
// came first: over already, it isn't begun again, and the nudge it ended in
// stays counted.
func TestAKickOffHeardOfLateIsNotASecondTurn(t *testing.T) {
	t.Parallel()
	r, _ := started(t)
	kickOff := Delivered{Conv: r.conv(), Turn: true, KickOff: true}
	r.fire(kickOff)
	assert.True(t, r.m.Is(Turning), "heard of first, it takes the turn")

	r = working(t)
	r.endTurn(harness.TurnCompleted, SettleFacts{})
	r.fire(kickOff)
	assert.True(t, r.m.Is(NoTurn))
	assert.Equal(t, 1, r.m.Context().Nudges)
	r.steps = nil
}

// Each resume after the harness died is counted before it is tried, and
// past Policy.Recoveries in a row slop-bot gives up instead. A resume that
// isn't a recovery (a restart's) isn't counted.
func TestARecoveryPastTheLimitGivesUp(t *testing.T) {
	t.Parallel()
	r := restored(t, newCtx(), Crashed)
	r.fire(Resume{When: now()})
	assert.Zero(t, r.m.Context().Recoveries, "a restart's resume isn't a recovery")

	r = restored(t, newCtx(), Crashed)
	for want := 1; want <= testPolicy.Recoveries; want++ {
		r.m.Context().Gens.Disarm(GenConv)
		r.m.Context().Resuming = false
		effects := r.fire(Resume{When: now(), Recovery: true})
		require.True(t, has[ResumeConv](effects), "recovery %d resumes", want)
		assert.Equal(t, want, r.m.Context().Recoveries)
	}
	r.m.Context().Gens.Disarm(GenConv)
	r.m.Context().Resuming = false
	r.steps = nil
	effects := r.fire(Resume{When: now(), Recovery: true})
	assert.False(t, has[ResumeConv](effects))
	assert.Equal(t, Released, r.leaf())
	assert.Equal(t, testPolicy.Recoveries+1, r.m.Context().Recoveries)
	assert.Contains(t, effects, Effect(Record{Type: api.EventReleased, Why: "its harness died 4 times in a row"}))
	mv := r.moved()
	assert.True(t, mv.GivenUp)
	assert.Equal(t, state.StateReleased, mv.State)
}

// What the context counts goes to state.db with each commit, a move of the
// Activity leaf or not.
func TestACommitPersistsTheRunsCounts(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.m.Context().Recoveries = 2
	r.endTurn(harness.TurnCompleted, SettleFacts{})
	var last *Move
	for _, s := range r.steps {
		last = s.move
	}
	require.NotNil(t, last)
	assert.Equal(t, 1, last.Nudges)
	assert.Zero(t, last.Recoveries, "a completed turn reset them")

	r.steps = nil
	at := now()
	r.fire(ParkChosen{When: at})
	require.NotEmpty(t, r.steps)
	assert.Equal(t, at.At, r.steps[len(r.steps)-1].move.ParkedAt)

	r.steps = nil
	r.fire(BlockersTold{When: now(), Any: true})
	require.NotEmpty(t, r.steps)
	assert.True(t, r.steps[len(r.steps)-1].move.BlockedTold)
}

// A blockers notice is recorded told only once it is queued: a machine
// restored from a record written before then tells it again, and one
// asked again while its notice is under way isn't told twice.
func TestABlockersNoticeIsRecordedToldOnceQueued(t *testing.T) {
	t.Parallel()
	r := restored(t, newCtx(), Idle)
	blocked := BlockersChanged{When: now(), Any: true, Notice: "blocked"}
	require.Len(t, effectsOf[Notify](r.fire(blocked)), 1)
	assert.Empty(t, effectsOf[Notify](r.fire(blocked)), "under way: not told twice")
	written := PersistedOf(state.StateIdle, r.m.Context())
	assert.False(t, written.BlockedTold, "not told until queued")

	c := newCtx()
	written.Restore(c)
	lost := restored(t, c, Idle)
	assert.Len(t, effectsOf[Notify](lost.fire(blocked)), 1, "a notice lost to a restart is told again")

	r.steps = nil
	r.fire(BlockersTold{When: now(), Any: true})
	require.NotEmpty(t, r.steps)
	assert.True(t, r.steps[len(r.steps)-1].move.BlockedTold, "recorded once queued")
	assert.Empty(t, effectsOf[Notify](r.fire(blocked)), "told once")
}

// A restored context comes back with what its record persisted.
func TestPersistedRoundTrips(t *testing.T) {
	t.Parallel()
	p := Persisted{State: state.StateIdle, Decl: DeclAsk, Summary: "s", HoldsSlot: true,
		Nudges: 1, Recoveries: 2, BlockedTold: true, ParkedAt: t0}
	c := newCtx()
	p.Restore(c)
	assert.Equal(t, p, PersistedOf(state.StateIdle, c))
}
