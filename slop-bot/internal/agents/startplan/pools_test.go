package startplan_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/startplan"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func urgentPool(maxActive int) *config.Config {
	return &config.Config{Concurrency: config.Concurrency{Urgent: config.Pool{MaxActive: maxActive}}}
}

func TestTheRoleThenUrgencyPicksThePool(t *testing.T) {
	t.Parallel()
	urgent, plain := &tickets.Ticket{Urgent: true}, &tickets.Ticket{}
	r := rules()
	r.Config = urgentPool(1)
	assert.Equal(t, state.PoolUrgent, r.Pool(urgent))
	assert.Equal(t, state.PoolNormal, r.Pool(plain))
	r.Workflow = &workflow{pool: state.PoolDev}
	assert.Equal(t, state.PoolDev, r.Pool(urgent), "a role has its own pool, urgent or not")
	assert.Equal(t, state.PoolDev, r.Pool(plain))
	r = rules()
	r.Config = urgentPool(0)
	assert.Equal(t, state.PoolNormal, r.Pool(urgent), "the urgent pool is off")
}

func TestUrgentAgentsTakeNormalSlotsOnlyWithTheirPoolOff(t *testing.T) {
	t.Parallel()
	for _, p := range []state.Pool{state.PoolNormal, state.PoolLead, state.PoolDev, state.PoolReview} {
		assert.Equal(t, p, startplan.SlotPool(urgentPool(0), p))
	}
	assert.Equal(t, state.PoolNormal, startplan.SlotPool(urgentPool(0), state.PoolUrgent))
	assert.Equal(t, state.PoolUrgent, startplan.SlotPool(urgentPool(1), state.PoolUrgent))
}

func TestAPoolThatRefusedStaysFullForThePass(t *testing.T) {
	t.Parallel()
	refused := startplan.NewRefusals(urgentPool(1))
	assert.False(t, refused.Has(state.PoolNormal))
	refused.Add(state.PoolNormal)
	assert.True(t, refused.Has(state.PoolNormal))
	assert.False(t, refused.Has(state.PoolUrgent), "it has slots of its own")

	refused = startplan.NewRefusals(urgentPool(0))
	refused.Add(state.PoolUrgent)
	assert.True(t, refused.Has(state.PoolNormal), "with the urgent pool off they are the same slots")
	assert.True(t, refused.Has(state.PoolUrgent))
}
