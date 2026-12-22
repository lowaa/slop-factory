package agents

import (
	"context"
	"testing"

	"github.com/lowaa/go-statechart"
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
	require.NoError(t, a.actor.Inspect(context.Background(), func(statechart.View[agentfsm.State], *agentfsm.Ctx) {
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

// answers records, for each claim answered, whether the step's status had
// been published by then.
type answers struct {
	agentSlots
	a         *agent
	before    *agentStatus
	published chan bool
}

func (s *answers) answer(_ *agent, want intent) bool {
	if want == intentClaim {
		s.published <- s.a.status.Load() != s.before
	}
	return false
}

// A delivery's claim on its slot is answered only once the outcome's
// status is published: between the two, a taker would see neither the
// claim nor the turn (Active), and take the same slot.
func TestADeliverysClaimIsAnsweredAfterItsOutcomeIsPublished(t *testing.T) {
	t.Parallel()
	a, _ := runningAgent(t)
	s := &answers{a: a, published: make(chan bool, 1)}
	require.NoError(t, a.actor.Inspect(context.Background(), func(statechart.View[agentfsm.State], *agentfsm.Ctx) {
		deps := *a.deps
		deps.slots = s
		a.deps = &deps
		s.before = a.status.Load()
	}))

	a.post(agentfsm.DeliveryFailed{Conv: agentfsm.Conv{When: a.now()}, SlotClaim: agentfsm.SlotClaim{Claimed: true}})

	assert.True(t, <-s.published)
}

// An outcome of an earlier delivery, one that took no slot, can reach the
// machine after a later delivery has claimed one. The claim stands until its
// own delivery's outcome: dropped early, the pool would look free, and
// start a new agent on the slot.
func TestADeliveryThatTookNoSlotLeavesALaterOnesClaim(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, stale := range map[string]func(cv agentfsm.Conv) agentfsm.Event{
		"waited for a slot": func(cv agentfsm.Conv) agentfsm.Event { return agentfsm.DeliveryWaiting{Conv: cv} },
		"nothing to send":   func(cv agentfsm.Conv) agentfsm.Event { return agentfsm.DeliveryFailed{Conv: cv, Empty: true} },
		"inbox unread":      func(cv agentfsm.Conv) agentfsm.Event { return agentfsm.DeliveryFailed{Conv: cv} },
		"steered":           func(cv agentfsm.Conv) agentfsm.Event { return agentfsm.Delivered{Conv: cv} },
		"steer held":        func(cv agentfsm.Conv) agentfsm.Event { return agentfsm.DeliveryHeld{Conv: cv} },
		"steer not taken":   func(cv agentfsm.Conv) agentfsm.Event { return agentfsm.DeliveryUnsubmitted{Conv: cv} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, _ := runningAgent(t)
			slots := a.mgr().slots
			slots.do(func(p *pool) { p.intents[a.id] = intentClaim })
			cv := agentfsm.Conv{When: a.now()}

			a.post(stale(cv))
			a.handled(ctx)
			assert.True(t, slots.claimed(a.id))

			a.post(agentfsm.Delivered{Conv: cv, SlotClaim: agentfsm.SlotClaim{Claimed: true}, Turn: true})
			a.handled(ctx)
			assert.False(t, slots.claimed(a.id), "its own outcome answers it")
		})
	}
}
