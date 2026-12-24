package agents

import (
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// PoolUsage is one pool's slots taken (see agent.active) against its limit.
type PoolUsage struct {
	Pool   state.Pool
	Active int
	Max    int
}

// PoolUsage reports every pool's use, normal first; with the urgent pool
// off, the normal one only. It counts as slotFree does.
func (m *Manager) PoolUsage() []PoolUsage {
	limits := m.concurrency()
	out := []PoolUsage{{Pool: state.PoolNormal, Max: limits.MaxActive}}
	if m.cfg().UrgentPool() {
		out = append(out, PoolUsage{Pool: state.PoolUrgent, Max: limits.Urgent.MaxActive})
	}
	if m.cfg().WorkflowDefaultsOn() || m.workflowInUse.Load() {
		out = append(out,
			PoolUsage{Pool: state.PoolLead, Max: limits.Leads.MaxActive},
			PoolUsage{Pool: state.PoolDev, Max: limits.Devs.MaxActive},
			PoolUsage{Pool: state.PoolReview, Max: limits.Reviewers.MaxActive},
		)
	}
	m.slots.usage(out)
	return out
}

// concurrency is the limits in force now: a runtime change reaches the
// next admission, and stops nothing already admitted.
func (m *Manager) concurrency() config.Concurrency { return m.opts.Concurrency.ConcurrencyLimits() }
