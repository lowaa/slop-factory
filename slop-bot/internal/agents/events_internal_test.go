package agents

import (
	"context"
	"testing"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"

	"github.com/stretchr/testify/assert"
)

// Every kind of event the actor takes has its handler: a kind without one
// would panic the actor on its first arrival.
func TestEveryEventKindHasAHandler(t *testing.T) {
	t.Parallel()
	for k := evHarness; k <= evReposAdded; k++ {
		assert.NotNil(t, eventHandlers[k], "kind %d", k)
	}
	assert.Len(t, eventHandlers, int(evReposAdded))
}

// attachable is a runner whose actor would begin an attach if it handled
// one: its life would be attaching.
func attachable(t *testing.T) *runner {
	m := bareManager(t, 1)
	return &runner{m: m, conv: idleConv{}, st: state.StateIdle, mail: newMailbox(), retired: make(chan struct{}), stopped: make(chan struct{})}
}

// A call its caller gave up on before the actor began it is withdrawn: the
// actor never handles it, so a caller told it failed can't find it done
// later (an attach begun with nobody left to carry it on).
func TestACallGivenUpBeforeItsBegunIsNeverHandled(t *testing.T) {
	t.Parallel()
	r := attachable(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, ok := r.call(ctx, &agentEvent{kind: evBeginAttach, agent: &state.Agent{ID: "a"}, holder: "h"})
	assert.False(t, ok)
	for _, ev := range r.mail.take() {
		r.dispatch(ev)
	}
	assert.Equal(t, live, r.phase(), "the withdrawn attach wasn't begun")
}

// A runner let go of for good (forgotten, or replaced at a hand-back) acts
// on nothing more posted to it, and its caller is told so: a stale caller
// can't act through it.
func TestARunnerLetGoOfActsOnNothingPosted(t *testing.T) {
	t.Parallel()
	r := attachable(t)
	r.letGo()
	done := make(chan agentResult, 1)

	r.dispatch(&agentEvent{kind: evBeginAttach, agent: &state.Agent{ID: "a"}, holder: "h", done: done})

	assert.Equal(t, live, r.phase(), "not handled")
	assert.True(t, (<-done).dropped, "and its caller told")
}
