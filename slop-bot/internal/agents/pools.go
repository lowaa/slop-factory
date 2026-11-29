package agents

import "github.com/lowaa/slop-factory/slop-bot/internal/state"

// PoolUsage is one pool's slots taken (see runner.active) against its limit.
type PoolUsage struct {
	Pool   state.Pool
	Active int
	Max    int
}

// PoolUsage reports every pool's use, normal first; with the urgent pool
// off, the normal one only. It counts as slotFree does.
func (m *Manager) PoolUsage() []PoolUsage {
	out := []PoolUsage{{Pool: state.PoolNormal, Max: m.opts.Config.Concurrency.MaxActive}}
	if m.opts.Config.UrgentPool() {
		out = append(out, PoolUsage{Pool: state.PoolUrgent, Max: m.opts.Config.Concurrency.Urgent.MaxActive})
	}
	m.slots.usage(out)
	return out
}
