package agents_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// Tests of the runner's state moves as the conversation's events drive
// them, through the manager: cover for the agents redesign's explicit
// state machine (WP3).

// harnessEvent matches the conversation's own event of kind for agent.
func harnessEvent(agent string, kind string) func(*state.Event) bool {
	return func(e *state.Event) bool {
		return string(e.Agent) == agent && e.Type == state.EventType(api.HarnessEvent(kind))
	}
}

// A stalled agent that shows life again is working again: shown stalled,
// it would stay so for the rest of a turn that is going fine.
func TestAStalledAgentShowingLifeIsWorkingAgain(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "agents: {stall_after: 15m}\n")
	s, a := f.working("t")
	f.clock.Advance(16 * time.Minute)
	f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == a.ID && toState(state.StateStalled)(e) })
	f.do(s, fake.Command{Cmd: fake.CmdText, Text: "still here"})
	// The turn's end comes after: by then the text must have moved it.
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
	f.awaitExcept(agents.EventState, withReason(state.StateRefining, "active again"), harnessEvent(string(a.ID), "turn_ended"))
}

// A turn while the ticket is in discussion refines it, as while it is
// prepared: the work itself waits for the person's decision.
func TestATurnInADiscussionIsRefining(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, _, agent := f.startedAgent("t", nil)
	f.turn(s, func() { require.NoError(t, f.mgr.Discuss(f.ctx(), agent, "Drop the column?", nil, "")) })
	f.await(agents.EventState, toState(state.StateDiscussion))
	f.tell(agent.Agent, "while you wait: what about the index?")
	f.user(s)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	f.awaitExcept(agents.EventState, withReason(state.StateRefining, "turn started"), toState(state.StateWorking))
}
