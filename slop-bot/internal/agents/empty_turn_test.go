package agents_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// unaskedTurn is an agent that declared ready to merge, between turns,
// given a turn start nothing was sent for: what Claude Code's status line
// did to every idle agent on a host.
func (f *fixture) unaskedTurn() (*fake.Session, ident.Principal) {
	f.t.Helper()
	s, _, agent := f.startedAgent("t", nil)
	f.turn(s, func() { require.NoError(f.t, f.mgr.ReadyToMerge(f.ctx(), agent, "")) })
	f.await(agents.EventState, toState(state.StateWaitingMerge))
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	f.await(agents.EventState, func(e *state.Event) bool { return reason(e) == "turn started" })
	require.Equal(f.t, 1, f.mgr.PoolUsage()[0].Active)
	return s, agent
}

// A turn that shows nothing in its time goes back to what the agent was
// doing, gives up its slot, and is forgotten by the conversation.
func TestATurnStartWithNothingBehindItIsDropped(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	_, agent := f.unaskedTurn()

	f.clock.Advance(agents.EmptyTurnAfter)

	e := f.await(agents.EventState, toState(state.StateWaitingMerge))
	assert.Equal(t, "empty turn dropped: nothing sent into it and nothing shown in 2m0s", reason(e))
	ended := f.await(string(api.HarnessEvent(string(harness.TurnEnded))), func(e *state.Event) bool { return e.Agent == agent.Agent })
	assert.Contains(t, string(ended.Payload), string(harness.TurnForgotten))
	assert.Zero(t, f.mgr.PoolUsage()[0].Active, "its slot is free")
}

// An interrupt of such a turn has nothing to stop: the turn is dropped at
// once, and the message is delivered.
func TestAnInterruptOfATurnThatShowedNothingDeliversTheMessage(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, agent := f.unaskedTurn()
	// As Claude Code with no turn running: it takes the interrupt, and
	// nothing ends.
	f.do(s, fake.Command{Cmd: fake.CmdIgnoreInterrupts, On: true})

	_, err := f.mgr.Tell(f.ctx(), ident.UserPrincipal(), string(agent.Agent), "stop and look at this", true)
	require.NoError(t, err)

	_, err = s.Expect(f.ctx(), fake.RepInterrupt)
	require.NoError(t, err, "interrupted too, in case it was a turn after all")
	assert.Contains(t, f.user(s).Text, "stop and look at this")
	e := f.await(agents.EventState, toState(state.StateWaitingMerge))
	assert.Equal(t, "empty turn dropped: interrupted, with nothing shown", reason(e))
}
