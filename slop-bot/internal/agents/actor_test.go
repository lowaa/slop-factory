package agents_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Tests of what the per-agent actors (WP3) fixed: slow work for one agent
// holds up no other, and a slot a hand-back carries isn't lost.

// git making the worktree for one agent's new repo runs on that agent's
// actor, not the scheduler: another ticket is started meanwhile (CONC-4).
func TestANewReposWorktreeHoldsUpNoOtherTicket(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, tk, _ := f.startedAgent("slow", func(nt *tickets.NewTicket) { nt.Repos = nil })
	entered, release := make(chan struct{}), make(chan struct{})
	f.wts.mu.Lock()
	f.wts.beforeCreate = func(_ context.Context, ticket ident.TicketID) error {
		if ticket == tk.ID {
			close(entered)
			<-release
		}
		return nil
	}
	f.wts.mu.Unlock()
	repos := []string{"app"}
	_, err := f.tickets.Update(context.Background(), ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Repos: &repos})
	require.NoError(t, err)
	<-entered

	other := f.file("other", nil)
	f.user(f.session())
	assert.Equal(t, other.ID, f.agentFor(other.ID).Ticket, "started while git held the first")
	close(release)
	assert.Contains(t, f.user(s).Text, "also touches these repos")
}

// A hand-back's delivery held for a person in the session keeps the slot
// the hand-back carried, for its retry: new work doesn't take it meanwhile
// (CONC-10).
func TestAHeldHandBackDeliveryKeepsItsCarriedSlot(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	s, a := f.working("t")
	f.attached(s, a, &agents.AttachRequest{})
	f.failFirstSend(a.ID, harness.ErrAttached)

	out, err := f.mgr.HandBack(f.ctx(), a.ID, holder, "the person quit the TUI")
	require.NoError(t, err)
	require.Equal(t, agents.Resumed, out)
	f.await(agents.EventState, withReason(state.StateIdle, "a person is in its session"))

	assert.Equal(t, 1, f.mgr.PoolUsage()[0].Active, "it holds the slot it was handed back with")
	// The retry was armed before HandBack returned.
	resumed := f.session()
	f.clock.Advance(agents.HeldRetry)
	assert.Contains(t, f.user(resumed).Text, "A person worked with you directly")
}

// failedWaitingRecord has an agent ask and settle into waiting_user while
// state.db refuses every state write: memory moves, the record doesn't, and
// nothing after it will move the agent. The store is writable again when
// it returns.
func (f *fixture) failedWaitingRecord() ident.Principal {
	f.t.Helper()
	s, _, agent := f.startedAgent("t", nil)
	f.failOn("BEFORE UPDATE OF state ON agents")
	f.turn(s, func() { f.ask(agent) })
	f.await(agents.EventState, toState(state.StateWaitingUser))
	rec, err := f.state.Agents.Get(context.Background(), agent.Agent)
	require.NoError(f.t, err)
	require.Equal(f.t, state.StateStarting, rec.State, "the writes failed")
	f.dropFailure()
	return agent
}

// A state record that failed is written again by the actor, with no move to
// follow it: an idle agent may not move again for hours, and a restart
// meanwhile would go by the stale record.
func TestAFailedStateRecordIsWrittenAgainWithoutAnotherMove(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "agents: {stall_after: 0s}\n")
	rewritten := make(chan ident.AgentID, 1)
	f.mgr.OnRecordRewritten(func(id ident.AgentID) { rewritten <- id })
	timers := f.clock.Waiters()
	agent := f.failedWaitingRecord()

	f.blockUntil(timers + 1) // the rewrite's backoff
	f.clock.Advance(time.Second)
	select {
	case id := <-rewritten:
		assert.Equal(t, agent.Agent, id)
	case <-f.ctx().Done():
		require.FailNow(t, "the failed record was never written again")
	}
	rec, err := f.state.Agents.Get(context.Background(), agent.Agent)
	require.NoError(t, err)
	assert.Equal(t, state.StateWaitingUser, rec.State)
}

// The drain writes a failed record once more before it completes, whether
// or not the actor's retry has come round.
func TestTheDrainWritesAFailedStateRecord(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "agents: {stall_after: 0s}\n")
	agent := f.failedWaitingRecord()

	require.NoError(t, f.mgr.Stop(f.ctx()))

	rec, err := f.state.Agents.Get(context.Background(), agent.Agent)
	require.NoError(t, err)
	assert.Equal(t, state.StateWaitingUser, rec.State)
}

// An ended agent's last state write that fails is written again though
// its actor has stopped: a restart going by the stale record would resume
// an agent whose ticket is done.
func TestAFailedFinalStateRecordIsWrittenAgain(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "agents: {stall_after: 0s}\n")
	s, tk, agent := f.startedAgent("t", nil)
	// Its ticket's move to done isn't synced, which would end the record
	// itself: only the rewrite puts it right.
	f.racing.lose(tk.ID)
	waiting, rewritten := make(chan ident.AgentID, 1), make(chan ident.AgentID, 4)
	f.mgr.OnRewriteWaiting(func(id ident.AgentID) { waiting <- id })
	f.mgr.OnRecordRewritten(func(id ident.AgentID) { rewritten <- id })
	f.failOn("BEFORE UPDATE OF state ON agents")
	f.turn(s, func() { require.NoError(t, f.mgr.Done(f.ctx(), agent, "shipped")) })
	select {
	case <-waiting:
	case <-f.ctx().Done():
		require.FailNow(t, "the final record's rewrite never waited to try again")
	}
	f.dropFailure()
	f.clock.Advance(time.Second)

	f.await(agents.EventFinished, of(agent.Agent))
	rec, err := f.state.Agents.Get(context.Background(), agent.Agent)
	require.NoError(t, err)
	assert.Equal(t, state.StateDone, rec.State)
	assert.NotNil(t, rec.EndedAt)
}
