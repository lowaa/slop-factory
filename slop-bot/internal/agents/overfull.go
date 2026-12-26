package agents

import (
	"context"
	"fmt"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// OverfullNoticeAfter is how long a pool holds more agents in a turn than
// its limit before the user is told: a lowered limit, or turns started
// past it, take that long to settle back, and until then nothing new
// starts in it.
const OverfullNoticeAfter = 5 * time.Minute

// overfull is, per pool, when it went over its limit and whether the user
// has been told. Only the scheduler goroutine touches it (evaluate).
type overfull map[state.Pool]*overfullSpell

type overfullSpell struct {
	since time.Time
	told  bool
}

// watchOverfull tells the user, once a spell, of a pool that has held more
// agents in a turn than its limit for OverfullNoticeAfter. A spell ends when
// the pool is back within its limit; the next is told again.
func (m *Manager) watchOverfull(ctx context.Context) {
	now := m.opts.Clock.Now()
	for _, u := range m.PoolUsage() {
		if u.Active <= u.Max {
			delete(m.overfull, u.Pool)
			continue
		}
		spell := m.overfull[u.Pool]
		if spell == nil {
			spell = &overfullSpell{since: now}
			m.overfull[u.Pool] = spell
		}
		due := spell.since.Add(OverfullNoticeAfter)
		switch {
		case spell.told:
		case now.Before(due):
			m.wakeAt(due)
		default:
			if err := m.notify.queueUserNote(ctx, "", overfullNotice(&u, now.Sub(spell.since))); err != nil {
				// Not told: the next pass tries again.
				m.opts.Logger.Warn("agents: telling the user a pool is over its limit", "pool", u.Pool, "err", err)
				continue
			}
			spell.told = true
		}
	}
}

func overfullNotice(u *PoolUsage, d time.Duration) string {
	return fmt.Sprintf("the %s pool has had %d agents in a turn for %s, over its limit of %d: nothing new starts in it until enough of them end "+
		"(`slop-bot status` shows which are working)", u.Pool, u.Active, d.Round(time.Minute), u.Max)
}
