package startplan

import (
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Pool is the pool t's agent starts in: its workflow role's own, or the
// urgent or normal one.
func (r *Rules) Pool(t *tickets.Ticket) state.Pool {
	if p, ok := r.Workflow.Pool(t); ok {
		return p
	}
	if t.Urgent && r.Config.UrgentPool() {
		return state.PoolUrgent
	}
	return state.PoolNormal
}

// SlotPool is the pool whose slots an agent of pool takes. With the urgent
// pool off (urgent.max_active: 0) that is the normal one, for an agent
// recorded as urgent before the config changed too, which would otherwise
// wait for a slot that can never free.
func SlotPool(cfg *config.Config, pool state.Pool) state.Pool {
	if pool == state.PoolUrgent && !cfg.UrgentPool() {
		return state.PoolNormal
	}
	return pool
}

// Refusals are the pools that have refused a ticket in this pass. One stays
// full to the rest of the pass, which offers tickets in priority order: a
// slot freed part way through would otherwise go to a ticket behind the one
// refused. The next pass offers it from the top.
type Refusals struct {
	cfg   *config.Config
	pools map[state.Pool]bool
}

// NewRefusals are none yet, for a pass over cfg.
func NewRefusals(cfg *config.Config) *Refusals {
	return &Refusals{cfg: cfg, pools: map[state.Pool]bool{}}
}

// Add records that pool had no slot.
func (f *Refusals) Add(pool state.Pool) { f.pools[SlotPool(f.cfg, pool)] = true }

// Has reports whether pool, or another that takes the same slots, had none.
func (f *Refusals) Has(pool state.Pool) bool { return f.pools[SlotPool(f.cfg, pool)] }
