package agents_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets"
)

// Tests of how a dead agent is brought back, through the manager's public
// surface: they cover the recovery paths the agents redesign (WP3) moves.

// A recovery whose resume the daemon's stop cuts short isn't a harness that
// can't run: the agent is left live, and the next start resumes it.
func TestARecoveryCutShortByStopIsLeftForTheNextStart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a := f.working("t")
	entered, _, cancelled := f.blockResumes()
	f.do(s, fake.Command{Cmd: fake.CmdExit, Code: 3})
	<-entered
	require.NoError(t, f.mgr.Stop(f.ctx()))
	<-cancelled
	back, err := f.state.Agents.Get(f.ctx(), a.ID)
	require.NoError(t, err)
	assert.Nil(t, back.EndedAt, "not given up on")
	assert.NotEqual(t, tickets.StatusMisconfigured, f.ticket(a.Ticket).Status)

	f.hooks.set(func(h *harnessHooks) { h.start = nil })
	f.startAgain()
	resumed := f.session()
	assert.Equal(t, s.ID, resumed.ID)
	f.user(resumed)
}

// A harness that dies while its ticket's start is still settling, its
// ticket ended meanwhile, is ended when its recovery runs: not resumed into
// a ticket nobody wants.
func TestARecoveryOfAnEndedTicketsAgentEndsIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	inSync, release := make(chan struct{}), make(chan struct{})
	f.racing.arm(func() {
		close(inSync)
		<-release
	})
	tk := f.file("t", func(nt *tickets.NewTicket) { nt.Status = tickets.StatusOpen })
	s := f.session()
	f.user(s)
	<-inSync // the spawn holds the ticket's start place from here
	a := f.agentFor(tk.ID)
	f.do(s, fake.Command{Cmd: fake.CmdExit, Code: 3})
	f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == a.ID && toState(state.StateCrashed)(e) })
	f.setStatus(tk.ID, tickets.StatusCancelled)
	close(release)

	f.awaitExcept(agents.EventFinished, of(a.ID), ofType(a.ID, agents.EventResumed))
	back, err := f.state.Agents.Get(f.ctx(), a.ID)
	require.NoError(t, err)
	assert.Equal(t, state.StateDone, back.State)
	assert.Zero(t, back.Recoveries, "no resume was tried")
}

// A recovery that finds the agent already running again (another start,
// waited for, resumed it) leaves it: a second harness on one conversation
// would be a second agent.
func TestARecoveryOfARunningAgentLeavesIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a := f.working("t")
	f.mgr.Recover(f.ctx(), a.ID)
	back, err := f.state.Agents.Get(f.ctx(), a.ID)
	require.NoError(t, err)
	assert.Zero(t, back.Recoveries)
	f.turn(s, nil)
	f.awaitExcept(agents.EventNudged, of(a.ID), ofType(a.ID, agents.EventResumed))
}

// An agent given up on whose ticket's work had started is released, and the
// user told how to start another; its ticket stays where it is rather than
// being parked as misconfigured, which is for tickets not yet worked.
func TestAnInProgressAgentGivenUpOnLeavesItsTicket(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, tk, _ := f.openAndStarted("t")
	for range 3 {
		f.do(s, fake.Command{Cmd: fake.CmdExit, Code: 3})
		s = f.session()
		require.True(t, s.Resumed)
		f.user(s)
	}
	f.do(s, fake.Command{Cmd: fake.CmdExit, Code: 3})
	f.awaitExcept(agents.EventReleased, nil, ofType("", agents.EventMisconfigure))
	told := f.await(agents.EventUserTold, func(e *state.Event) bool { return e.Ticket == "" && len(e.Payload) > 0 })
	assert.Contains(t, payloadOf[api.UserToldPayload](t, told).Body, "--status open")
	assert.Equal(t, tickets.StatusInProgress, f.ticket(tk.ID).Status)
	f.noLiveAgent(tk.ID)
}

// A conversation its harness has no record of (harness.ErrConversationGone,
// which Codex's and pi's resume errors wrap) is given up on as gone, not as
// a harness that failed to start.
func TestAGoneConversationIsGivenUpOnAsGone(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a := f.working("t")
	f.hooks.set(func(h *harnessHooks) {
		h.start = func(_ context.Context, _ *harness.Workspace, resume *harness.ConversationRef) error {
			if resume == nil {
				return nil
			}
			return fmt.Errorf("fake: no session %s: %w", resume.ID, harness.ErrConversationGone)
		}
	})
	f.do(s, fake.Command{Cmd: fake.CmdExit, Code: 3})
	released := f.await(agents.EventReleased, func(e *state.Event) bool { return e.Agent == a.ID })
	assert.Contains(t, reason(released), "its conversation is gone, so it couldn't be resumed")
	assert.Contains(t, reason(released), "fake: no session")
}
