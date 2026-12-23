package agents_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// A start holds the fence from looking its harness up until its agent is
// recorded, so a reload that removes a harness either sees the agent or
// is seen by the start.
func TestAStartHoldsTheFenceAReloadWaitsOn(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	// The user's, so its agent isn't stopped, but blocked, so the scheduler
	// doesn't start one of its own.
	blocker := f.unassigned("blocker")
	tk := f.file("t", func(nt *tickets.NewTicket) {
		nt.Status, nt.BlockedOn = tickets.StatusOpen, []ident.TicketID{blocker.ID}
	})
	var fenced bool
	f.wts.mu.Lock()
	f.wts.beforeCreate = func(context.Context) error { fenced = f.mgr.SpawningFenced(); return nil }
	f.wts.mu.Unlock()

	require.NoError(t, f.mgr.SpawnAgent(f.ctx(), tk, state.PoolNormal))
	assert.True(t, fenced, "held while its worktrees are made")
	assert.False(t, f.mgr.SpawningFenced(), "let go once it is recorded")

	var live []*state.Agent
	require.NoError(t, f.mgr.Reconfigure(func() error {
		var err error
		live, err = f.state.Agents.ListLive(f.ctx())
		return err
	}))
	require.Len(t, live, 1)
	assert.Equal(t, tk.ID, live[0].Ticket)
}

// The scheduler resolves a blank harness before the start holds the
// fence: the start resolves it again, so a default switched meanwhile is
// the one it starts on. A ticket that named its harness keeps it.
func TestAStartResolvesABlankHarnessAgainstTheDefaultInForce(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, "harnesses: {claude-code: {model: current}, pi: {}}\n", []string{"claude-code", "pi"})
	blank := f.noAgentTicket()
	named := f.file("named", func(nt *tickets.NewTicket) {
		nt.Assignee = ""
		nt.Agent.Harness = "claude-code"
	})
	require.NoError(t, f.limits.SetDefault(f.ctx(), ident.UserPrincipal(), "pi"))

	require.NoError(t, f.mgr.SpawnAgent(f.ctx(), blank, state.PoolNormal))
	require.NoError(t, f.mgr.SpawnAgent(f.ctx(), named, state.PoolNormal))

	for tk, want := range map[ident.TicketID]string{blank.ID: "pi", named.ID: "claude-code"} {
		a, err := f.state.Agents.LiveForTicket(f.ctx(), tk)
		require.NoError(t, err)
		assert.Equal(t, want, a.Harness, "ticket %s", tk)
		if tk == named.ID {
			assert.Equal(t, "current", a.Model)
		}
	}
}

// A ticket started before the default was switched, its agent since
// ended, starts again on the harness it began on; a ticket never started
// takes the new default.
func TestAStartedTicketKeepsItsHarnessWhenTheDefaultIsSwitched(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, "harnesses: {claude-code: {}, pi: {}}\n", []string{"claude-code", "pi"})
	ctx := f.ctx()
	started := f.noAgentTicket()
	_, err := f.state.Agents.Create(ctx, &state.NewAgent{ID: "old", Ticket: started.ID, Harness: "claude-code", Driver: "rpc",
		Pool: state.PoolNormal, State: state.StateStarting, TokenHash: control.HashToken("old")})
	require.NoError(t, err)
	_, err = f.state.Agents.SetState(ctx, &state.Transition{Agent: "old", To: state.StateDone})
	require.NoError(t, err)
	require.NoError(t, f.limits.SetDefault(ctx, ident.UserPrincipal(), "pi"))

	_, err = f.tickets.Assign(ctx, ident.UserPrincipal(), started.ID, "ada")
	require.NoError(t, err)
	f.await(agents.EventSpawned, func(e *state.Event) bool { return e.Ticket == started.ID })
	f.session()
	fresh := f.file("fresh", nil)
	f.await(agents.EventSpawned, func(e *state.Event) bool { return e.Ticket == fresh.ID })
	f.session()

	assert.Equal(t, "claude-code", f.agentFor(started.ID).Harness)
	assert.Equal(t, "pi", f.agentFor(fresh.ID).Harness)
}

func TestAStartedTicketNeverFallsThroughToTheDefaultAfterRemoval(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	ctx := f.ctx()
	tk := f.noAgentTicket()
	_, err := f.state.Agents.Create(ctx, &state.NewAgent{ID: "old", Ticket: tk.ID, Harness: "pi", Driver: "rpc",
		Pool: state.PoolNormal, State: state.StateStarting, TokenHash: control.HashToken("old")})
	require.NoError(t, err)
	_, err = f.state.Agents.SetState(ctx, &state.Transition{Agent: "old", To: state.StateDone})
	require.NoError(t, err)

	err = f.mgr.SpawnAgent(ctx, tk, state.PoolNormal)
	require.ErrorContains(t, err, `harness "pi" isn't configured`)
	assert.Equal(t, tickets.StatusMisconfigured, f.ticket(tk.ID).Status)
}

func TestAStartNeverGuessesWhenItCantReadThePreviousHarness(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.noAgentTicket()
	ctx, cancel := context.WithCancel(f.ctx())
	cancel()

	require.ErrorIs(t, f.mgr.SpawnAgent(ctx, tk, state.PoolNormal), context.Canceled)
	_, err := f.state.Agents.LatestForTicket(f.ctx(), tk.ID)
	assert.ErrorIs(t, err, state.ErrNotFound)
	assert.False(t, f.mgr.SpawningFenced())
}

func TestAStartWaitsIfTheDefaultIsHeldAndNoFallbackIsLoaded(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "harnesses: {claude-code: {}, pi: {}}\n")
	tk := f.noAgentTicket()
	f.reportLimit(100, t0.Add(agents.NoResetHold))

	require.NoError(t, f.mgr.SpawnAgent(f.ctx(), tk, state.PoolNormal))
	_, err := f.state.Agents.LatestForTicket(f.ctx(), tk.ID)
	assert.ErrorIs(t, err, state.ErrNotFound)
	assert.Equal(t, tk.Status, f.ticket(tk.ID).Status)
	assert.False(t, f.mgr.SpawningFenced())
}
