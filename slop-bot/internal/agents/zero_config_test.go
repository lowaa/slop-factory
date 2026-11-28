package agents_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets"
)

// stall_after: 0 turns stall detection off: a turn quiet for a day is left
// to run.
func TestAStallAfterOfZeroNeverStalls(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "agents: {stall_after: 0s}\n")
	f.file("t", nil)
	s := f.session()
	f.user(s)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	f.await(agents.EventState, toState(state.StateRefining))
	f.clock.Advance(24 * time.Hour)
	f.do(s, fake.Command{Cmd: fake.CmdText, Text: "still here"})
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
	// The turn's end, ended without a reason, is a nudge: had the clock
	// stalled the agent, the state before it would be stalled.
	f.awaitExcept(agents.EventNudged, nil, func(e *state.Event) bool {
		return string(e.Type) == agents.EventState && toState(state.StateStalled)(e)
	})
}

// nudges: 0 stalls an agent at its first stop without a reason.
func TestNudgesOfZeroStallAtTheFirstStop(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "agents: {nudges: 0}\n")
	f.file("t", nil)
	s := f.session()
	f.user(s)
	f.turn(s, nil)
	f.awaitExcept(agents.EventState, toState(state.StateStalled), func(e *state.Event) bool {
		return string(e.Type) == agents.EventNudged
	})
}

// ask_reminder_after: 0 turns reminders off.
func TestAnAskReminderAfterOfZeroNeverReminds(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "agents: {ask_reminder_after: 0s}\n")
	f.waitingAgent("t", nil)
	f.clock.Advance(48 * time.Hour)
	f.mgr.RemindAsks(f.ctx())
	assert.Empty(t, f.reminders())
}

// urgent.max_active: 0 turns the urgent pool off: an urgent ticket runs in
// the normal pool, and status shows no urgent pool.
func TestAnUrgentTicketRunsInTheNormalPoolWhenTheUrgentPoolIsOff(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "concurrency: {max_active: 1, urgent: {max_active: 0}}\n")
	f.file("t", func(nt *tickets.NewTicket) { nt.Urgent, nt.UrgentReason = true, "the build is red" })
	s := f.session()
	f.user(s)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	f.await(agents.EventState, toState(state.StateRefining))
	usage := f.mgr.PoolUsage()
	require.Len(t, usage, 1, "no urgent pool")
	assert.Equal(t, agents.PoolUsage{Pool: state.PoolNormal, Active: 1, Max: 1}, usage[0])
}
