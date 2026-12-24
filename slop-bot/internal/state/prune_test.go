package state_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

func TestPruneWithNoCutoffsDeletesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	f.setState(t, "a1", state.StateDone)
	f.appendEvent(t, "e")
	f.clock.Advance(365 * 24 * time.Hour)

	r, err := f.Pruner.Prune(ctx, &state.PruneCutoffs{})
	require.NoError(t, err)
	assert.Equal(t, &state.PruneResult{}, r)
	assert.EqualValues(t, 1, f.count(t, "agents"))
	assert.EqualValues(t, 1, f.count(t, "events"))
}

func TestPruneEventsAndStateChangesStrictlyBeforeTheCutoff(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.appendEvent(t, "old")
	f.createAgent(t, "a1", "1") // its first state change, at t0
	f.clock.Advance(time.Hour)
	cutoff := f.clock.Now()
	kept := f.appendEvent(t, "at the cutoff")
	f.setState(t, "a1", state.StateWorking)

	r, err := f.Pruner.Prune(ctx, &state.PruneCutoffs{Events: cutoff, StateChanges: cutoff})
	require.NoError(t, err)
	assert.Equal(t, &state.PruneResult{Events: 1, StateChanges: 1}, r)

	evs, err := f.Events.ReadAfter(ctx, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, []int64{kept}, seqs(evs))
	hist, err := f.Agents.History(ctx, "a1")
	require.NoError(t, err)
	require.Len(t, hist, 1)
	assert.Equal(t, state.StateWorking, hist[0].To)
	// The agent itself is live, so it stays.
	_, err = f.Agents.Get(ctx, "a1")
	assert.NoError(t, err)
}

func TestPruneDeliveredMessagesKeepsUnreadAndOpenAsks(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.askers(t, "a1", "a2")
	read := f.enqueue(t, tell(state.UserParty, "a1", "read"))
	unread := f.enqueue(t, tell(state.UserParty, "a1", "unread"))
	open, err := f.Messages.Ask(ctx, &state.NewAsk{From: "a2", Question: "still open?"})
	require.NoError(t, err)
	answered, err := f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "answered?"})
	require.NoError(t, err)
	_, _, err = f.Messages.Answer(ctx, &state.NewMessage{From: state.UserParty, To: "a1", Body: "yes"})
	require.NoError(t, err)
	_, err = f.Messages.MarkRead(ctx, "a1", []int64{read.ID})
	require.NoError(t, err)
	// The user read both asks; only the answered one may go.
	_, err = f.Messages.MarkRead(ctx, state.UserParty, []int64{open.ID, answered.ID})
	require.NoError(t, err)

	f.clock.Advance(time.Hour)
	r, err := f.Pruner.Prune(ctx, &state.PruneCutoffs{DeliveredMessages: f.clock.Now()})
	require.NoError(t, err)
	assert.EqualValues(t, 2, r.Messages)

	log, err := f.Messages.Log(ctx, &state.LogQuery{})
	require.NoError(t, err)
	assert.Equal(t, []string{unread.Body, open.Body, "yes"}, bodies(log))
	asks, err := f.Messages.OpenAsks(ctx)
	require.NoError(t, err)
	require.Len(t, asks, 1)
	assert.Equal(t, open.ID, asks[0].ID)
	assert.EqualValues(t, 1, f.count(t, "asks"), "the pruned ask's row went with its message")
}

// A message pushed into an agent's conversation (steer or turn) is delivered
// but never read unless the agent runs `inbox`, so retention must cover it.
func TestPruneDeliveredMessagesCoversDeliveredButUnread(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	pushed, err := f.Messages.Enqueue(ctx, &state.NewMessage{From: state.UserParty, To: "a1", Kind: state.KindTell, Body: "pushed"})
	require.NoError(t, err)
	require.NoError(t, f.Messages.MarkDelivered(ctx, pushed.ID, state.DeliveryTurn))
	queued := f.enqueue(t, tell(state.UserParty, "a1", "still queued"))
	f.clock.Advance(365 * 24 * time.Hour)

	r, err := f.Pruner.Prune(ctx, &state.PruneCutoffs{DeliveredMessages: f.clock.Now()})
	require.NoError(t, err)
	assert.EqualValues(t, 1, r.Messages)
	log, err := f.Messages.Log(ctx, &state.LogQuery{})
	require.NoError(t, err)
	assert.Equal(t, []string{queued.Body}, bodies(log))
}

func TestPruneDeliveredMessagesUsesWhenTheyWereRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	m := f.enqueue(t, tell(state.UserParty, "a1", "sent long ago"))
	f.clock.Advance(time.Hour)
	_, err := f.Messages.MarkRead(ctx, "a1", []int64{m.ID})
	require.NoError(t, err)

	r, err := f.Pruner.Prune(ctx, &state.PruneCutoffs{DeliveredMessages: f.clock.Now()})
	require.NoError(t, err)
	assert.EqualValues(t, 0, r.Messages, "read just now")
}

func TestPruneEndedAgentsKeepsLiveOnesAndOnesWithWorktrees(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "ended", "1")
	f.createAgent(t, "kept-worktree", "2")
	require.NoError(t, f.Agents.AddWorktree(ctx, "kept-worktree", &state.Worktree{Repo: "r", Path: "/w/t2-r", Primary: true}))
	f.createAgent(t, "live", "3")
	f.createAgent(t, "recent", "4")
	f.setState(t, "ended", state.StateDone)
	f.setState(t, "kept-worktree", state.StateDone)
	f.clock.Advance(time.Hour)
	cutoff := f.clock.Now()
	f.setState(t, "recent", state.StateReleased)

	r, err := f.Pruner.Prune(ctx, &state.PruneCutoffs{EndedAgents: cutoff})
	require.NoError(t, err)
	assert.EqualValues(t, 1, r.Agents)

	_, err = f.Agents.Get(ctx, "ended")
	assert.ErrorIs(t, err, state.ErrNotFound)
	hist, err := f.Agents.History(ctx, "ended")
	require.NoError(t, err)
	assert.Empty(t, hist, "its history went with it")
	for _, id := range []string{"kept-worktree", "live", "recent"} {
		_, err := f.Agents.Get(ctx, ident.AgentID(id))
		assert.NoError(t, err, id)
	}

	// Once its worktree is cleaned up, the next sweep takes it.
	require.NoError(t, f.Agents.RemoveWorktree(ctx, "kept-worktree", "r"))
	r, err = f.Pruner.Prune(ctx, &state.PruneCutoffs{EndedAgents: cutoff})
	require.NoError(t, err)
	assert.EqualValues(t, 1, r.Agents)
}

// A person's take-over is what keeps new agents off its ticket, so its
// record outlives retention; an agent slop-bot gave up on blocks nothing.
func TestPruneEndedAgentsKeepsOnesReleasedToAPerson(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "taken-over", "1")
	f.createAgent(t, "given-up", "2")
	f.setState(t, "taken-over", state.StateReleased)
	_, err := f.Agents.SetState(ctx, &state.Transition{Agent: "given-up", To: state.StateReleased, GivenUp: true})
	require.NoError(t, err)
	f.clock.Advance(365 * 24 * time.Hour)

	r, err := f.Pruner.Prune(ctx, &state.PruneCutoffs{EndedAgents: f.clock.Now()})
	require.NoError(t, err)
	assert.EqualValues(t, 1, r.Agents)
	released, err := f.Agents.ReleasedForTicket(ctx, "1")
	require.NoError(t, err)
	assert.True(t, released, "the take-over still blocks a respawn")
	_, err = f.Agents.Get(ctx, "given-up")
	assert.ErrorIs(t, err, state.ErrNotFound)
}

// A delete the database refuses fails the sweep with the step it was in and
// leaves the steps before it done: the next sweep carries on.
func TestPruneReportsAFailedStepAndKeepsTheStepsBeforeIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.appendEvent(t, "old")
	f.createAgent(t, "a1", "1")
	f.setState(t, "a1", state.StateWorking)
	f.clock.Advance(time.Hour)
	require.NoError(t, f.exec(t, `CREATE TRIGGER no_state_change_deletes BEFORE DELETE ON agent_state_changes
		BEGIN SELECT RAISE(ABORT, 'deletes refused'); END`))

	cutoff := f.clock.Now()
	r, err := f.Pruner.Prune(ctx, &state.PruneCutoffs{Events: cutoff, StateChanges: cutoff})
	require.Error(t, err)
	assert.Nil(t, r)
	assert.ErrorContains(t, err, "state: pruning agent state changes")
	assert.ErrorContains(t, err, "deletes refused")
	assert.Zero(t, f.count(t, "events"))
	assert.EqualValues(t, 2, f.count(t, "agent_state_changes"))
}

func TestPruneCheckNoticesDeletesOnlyRowsOlderThanTheCutoff(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	claim := func(runID string) bool {
		claimed, err := f.CheckNotices.Claim(ctx, "https://forge/o/app/pull/1", "h1", "ci-ok", runID)
		require.NoError(t, err)
		return claimed
	}
	assert.True(t, claim("old"))
	f.clock.Advance(time.Hour)
	cutoff := f.clock.Now()
	assert.True(t, claim("at the cutoff"))
	f.clock.Advance(time.Hour)
	assert.True(t, claim("fresh"))

	r, err := f.Pruner.Prune(ctx, &state.PruneCutoffs{CheckNotices: cutoff})
	require.NoError(t, err)
	assert.Equal(t, &state.PruneResult{CheckNotices: 1}, r)
	assert.EqualValues(t, 2, f.count(t, "check_notices"))
	assert.True(t, claim("old"), "the pruned claim can be claimed again")
	assert.False(t, claim("at the cutoff"), "a claim at the cutoff is kept")
	assert.False(t, claim("fresh"), "a fresh claim is kept")
}

func TestPruneCheckNoticesZeroCutoffKeepsAll(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	claimed, err := f.CheckNotices.Claim(ctx, "https://forge/o/app/pull/1", "h1", "ci-ok", "1")
	require.NoError(t, err)
	assert.True(t, claimed)
	f.clock.Advance(365 * 24 * time.Hour)

	r, err := f.Pruner.Prune(ctx, &state.PruneCutoffs{})
	require.NoError(t, err)
	assert.Equal(t, &state.PruneResult{}, r)
	assert.EqualValues(t, 1, f.count(t, "check_notices"))
}
