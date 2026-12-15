package agents

import (
	"context"
	"testing"

	fsm "github.com/lowaa/go-fsm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// What a step asks to run after its publish runs in one order, whatever
// order the machine emitted it in: the deliveries as asked, then the
// recovery, then the kick.
func TestAPostStepGathersDeliveriesInOrderThenRecoveryThenKick(t *testing.T) {
	t.Parallel()
	var p postStep
	p.add(agentfsm.KickScheduler{})
	p.add(agentfsm.Nudge{Gen: 1})
	p.add(agentfsm.Recover{})
	p.add(agentfsm.Deliver{Gen: 2})
	p.add(agentfsm.Steer{Gen: 3})

	assert.Equal(t, []agentfsm.AfterPublish{agentfsm.Nudge{Gen: 1}, agentfsm.Deliver{Gen: 2}, agentfsm.Steer{Gen: 3}}, p.deliveries)
	assert.True(t, p.recover)
	assert.True(t, p.kick)
}

// The post-step sees the status its own step left the agent in: a
// delivery takes its slot by that status, and a scheduler kicked by it
// decides on it.
func TestAPostStepRunsOnceItsStepsStatusIsPublished(t *testing.T) {
	t.Parallel()
	a, _ := runningAgent(t)
	require.False(t, a.status.Load().BlockedTold)
	saw := make(chan bool, 1)
	require.NoError(t, a.actor.Inspect(context.Background(), func(fsm.View[agentfsm.State], *agentfsm.Ctx) {
		a.onPostStep = func(context.Context, *agentWork) { saw <- a.status.Load().BlockedTold }
	}))

	a.post(agentfsm.BlockersTold{When: a.now(), Any: true})

	assert.True(t, <-saw, "the step's status, published before its post-step")
}

// calls records, in order, what an agent asked of its host and its pool.
// Anything else it reaches fails the test: the embedded interfaces are nil.
type calls struct {
	agentHost
	agentSlots
	made []string
}

func (c *calls) Kick()                { c.made = append(c.made, "kick") }
func (c *calls) forget(ident.AgentID) { c.made = append(c.made, "forget") }
func (c *calls) goRecover(*agent)     { c.made = append(c.made, "recover") }

// A post-step's recovery lets go of the agent's live place before the pool
// recovers it, and kicks the scheduler after: the agent hands both to its
// host and pool, and holds no Manager.
func TestAPostStepRecoversThenKicksThroughTheAgentsSeams(t *testing.T) {
	t.Parallel()
	c := &calls{}
	a := idleAgent("a1", t0Park)
	a.deps = &agentDeps{host: c, slots: c}
	a.afterPublish.add(agentfsm.KickScheduler{})
	a.afterPublish.add(agentfsm.Recover{})

	a.runPostStep(context.Background(), nil)

	assert.Equal(t, []string{"forget", "recover", "kick"}, c.made)
	assert.Equal(t, postStep{}, a.afterPublish, "the next step's starts afresh")
}
