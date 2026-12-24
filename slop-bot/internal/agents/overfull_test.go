package agents_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// overfullNotices are what the user has been told of pools over their limit.
func (f *fixture) overfullNotices() (out []string) {
	f.t.Helper()
	msgs, err := f.state.Messages.Pending(context.Background(), state.UserParty)
	require.NoError(f.t, err)
	for _, m := range msgs {
		if strings.Contains(m.Body, "over its limit") {
			out = append(out, m.Body)
		}
	}
	return out
}

// More agents in a turn than the pool allows, for long enough, is told
// once: nothing new can start. Back within the limit, the next spell is
// told again.
func TestAPoolOverItsLimitIsToldOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "concurrency: {max_active: 2, max_live: 6, urgent: {max_active: 0}}\nagents: {nudges: 2, stall_after: 0s}\n")
	s1, _, a1 := f.startedAgent("first", nil)
	s2, _, _ := f.startedAgent("second", nil)
	f.do(s1, fake.Command{Cmd: fake.CmdTurnStart})
	f.do(s2, fake.Command{Cmd: fake.CmdTurnStart})
	f.setLimits(map[string]int{config.KeyMaxActive: 1})

	f.pass()
	f.advanceTo(f.clock.Now().Add(agents.OverfullNoticeAfter - 1))
	f.pass()
	assert.Empty(t, f.overfullNotices(), "not yet")

	f.advanceTo(f.clock.Now().Add(1))
	f.pass()
	notices := f.overfullNotices()
	require.Len(t, notices, 1)
	assert.Contains(t, notices[0], "the normal pool has had 2 agents in a turn for 5m0s, over its limit of 1")

	f.advanceTo(f.clock.Now().Add(agents.OverfullNoticeAfter))
	f.pass()
	assert.Len(t, f.overfullNotices(), 1, "told once a spell")

	// Back within the limit, then over again: a new spell.
	f.ask(a1)
	f.do(s1, fake.Command{Cmd: fake.CmdTurnEnd})
	f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == a1.Agent && toState(state.StateWaitingUser)(e) })
	f.pass()
	// A turn of its own (one that shows itself, so it isn't dropped).
	f.do(s1, fake.Command{Cmd: fake.CmdTurnStart}, fake.Command{Cmd: fake.CmdText, Text: "and another thing"})
	f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == a1.Agent && reason(e) == "turn started" })
	require.True(t, f.mgr.Handled(f.ctx(), a1.Agent))
	f.pass()
	f.advanceTo(f.clock.Now().Add(agents.OverfullNoticeAfter))
	f.pass()
	assert.Len(t, f.overfullNotices(), 2)
}
