package agents

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Every kind of event the actor takes has its handler: a kind without one
// would panic the actor on its first arrival.
func TestEveryEventKindHasAHandler(t *testing.T) {
	t.Parallel()
	for k := evHarness; k <= evRecordFailed; k++ {
		assert.NotNil(t, eventHandlers[k], "kind %d", k)
	}
	assert.Len(t, eventHandlers, int(evRecordFailed))
}

// A call its caller gave up on before the actor began it is withdrawn: the
// actor never handles it, so a caller told it failed can't find it done
// later (an attach begun with nobody left to carry it on).
func TestACallGivenUpBeforeItsBegunIsNeverHandled(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 1)
	r := &runner{m: m, mail: newMailbox(), stopped: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, ok := r.call(ctx, &agentEvent{kind: evRecordFailed})
	assert.False(t, ok)
	for _, ev := range r.mail.take() {
		r.dispatch(ev)
	}
	assert.Nil(t, r.rewrite, "the withdrawn event wasn't handled")
}

// A runner let go of for good (forgotten, or replaced at a hand-back) acts
// on nothing more posted to it: a stale caller can't send through it, or
// change the slot queue for the runner that replaced it.
func TestARunnerLetGoOfActsOnNothingPosted(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 1)
	r := &runner{m: m, mail: newMailbox(), retired: make(chan struct{}), stopped: make(chan struct{})}
	r.letGo()

	r.dispatch(&agentEvent{kind: evRecordFailed})

	assert.Nil(t, r.rewrite, "not handled")
}
