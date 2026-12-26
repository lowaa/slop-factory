package agents

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/textfmt"
)

// An agent whose turn failed because its harness couldn't reach its API
// (harness.FailureNetwork) waits in agentfsm's NetworkWait, queued for a
// slot like one waiting out a plan limit (limits.go). Where a limit holds
// the whole harness until its reset, each of these has a retry time of its
// own, jittered, so they don't all come back at once.

const (
	networkRetryFirst = 30 * time.Second
	// NetworkRetryMax is the longest a network retry waits. A turn is cheap
	// to try, and an agent shouldn't sit idle long once the network is back.
	NetworkRetryMax = 10 * time.Minute
	// OutageNoticeAfter is how long an outage lasts before the user is told:
	// most mend themselves, and there is nothing to do about those.
	OutageNoticeAfter = time.Hour
)

// outage is the live agents whose harness can't reach its API. since is zero
// while every one of them only waits for a slot: its retry is due, so none
// can tell whether the network is back.
type outage struct {
	since     time.Time
	harnesses []string
	tickets   []string
}

// add counts one more agent, cut off at; trying is false for one that only
// waits for a slot.
func (o *outage) add(a *agent, at time.Time, trying bool) {
	if trying && (o.since.IsZero() || at.Before(o.since)) {
		o.since = at
	}
	if !slices.Contains(o.harnesses, a.harness) {
		o.harnesses = append(o.harnesses, a.harness)
	}
	o.tickets = append(o.tickets, string(a.ticket))
}

// notice is what the user is told of o, as of now.
func (o *outage) notice(now time.Time) string {
	slices.Sort(o.harnesses)
	slices.Sort(o.tickets)
	what := "tickets "
	if len(o.tickets) == 1 {
		what = "ticket "
	}
	return fmt.Sprintf("%s can't reach its API from this host, for %s now: %s%s waiting. slop-bot keeps trying, "+
		"and the agents carry on by themselves once it is back. Check this host's internet connection.",
		strings.Join(o.harnesses, " or "), textfmt.Duration(now.Sub(o.since)), what, strings.Join(o.tickets, ", "))
}

// watchNetwork has the scheduler look again when the next network retry is
// due, and tells the user, once for the host, of an outage that goes on.
// Only the scheduler goroutine calls it.
func (m *Manager) watchNetwork(ctx context.Context) {
	now := m.opts.Clock.Now()
	var o outage
	for _, id := range m.slots.liveIDs() {
		a, ok := m.agentOf(id)
		if !ok {
			continue
		}
		st := a.status.Load()
		if st.NetworkRetryAt.After(now) {
			m.wakeAt(st.NetworkRetryAt)
		}
		// An attached agent's conversation is the person's to watch.
		if !st.NetworkSince.IsZero() && !st.Held {
			o.add(a, st.NetworkSince, st.NetworkRetryAt.IsZero() || st.NetworkRetryAt.After(now))
		}
	}
	switch {
	case len(o.tickets) == 0:
		m.setOutageTold(ctx, false)
	case m.outageTold || o.since.IsZero():
	case now.Sub(o.since) < OutageNoticeAfter:
		m.wakeAt(o.since.Add(OutageNoticeAfter))
	default:
		if err := m.notify.queueUserNote(ctx, "", o.notice(now)); err != nil {
			// Not told: the next pass tries again.
			m.opts.Logger.Warn("agents: telling the user of an outage", "err", err)
			return
		}
		m.setOutageTold(ctx, true)
	}
}

func (m *Manager) setOutageTold(ctx context.Context, told bool) {
	if m.outageTold == told {
		return
	}
	m.outageTold = told
	if err := m.opts.State.Settings.SetOutageTold(ctx, told); err != nil {
		m.opts.Logger.Warn("agents: recording whether the user knows of an outage", "err", err)
	}
}
