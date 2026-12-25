package state_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
)

func TestCreateAndGetRoundTripEveryField(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	n := &state.NewAgent{
		ID: "a1", Ticket: "42", Harness: "agy", Driver: "tui", Model: "m", Effort: "high",
		Pool: state.PoolUrgent, State: state.StateRefining, Reason: "spawned",
		TokenHash: control.HashToken("secret"), BlockedTold: true,
		Worktrees: []state.Worktree{
			{Repo: "go-db", Path: "/w/t42-go-db", Branch: "t42"},
			{Repo: "slop-factory", Path: "/w/t42-slop-factory", Branch: "t42", Primary: true},
		},
	}
	created, err := f.Agents.Create(ctx, n)
	require.NoError(t, err)

	got, err := f.Agents.Get(ctx, "a1")
	require.NoError(t, err)
	want := &state.Agent{
		ID: "a1", Ticket: "42", Harness: "agy", Driver: "tui", Model: "m", Effort: "high",
		Mode: state.ModeProgrammatic, Pool: state.PoolUrgent,
		State: state.StateRefining, StateSince: t0, CreatedAt: t0, BlockedTold: true,
		// The primary first: it is the harness's cwd.
		Worktrees: []state.Worktree{n.Worktrees[1], n.Worktrees[0]},
	}
	assert.Equal(t, want, got)
	assert.Equal(t, want, created)

	hist, err := f.Agents.History(ctx, "a1")
	require.NoError(t, err)
	require.Len(t, hist, 1)
	assert.Equal(t, state.StateChange{ID: hist[0].ID, Agent: "a1", To: state.StateRefining, Reason: "spawned", At: t0}, hist[0])
}

func TestTokenIsStoredOnlyAsItsHash(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	n := newAgent("a1", "1")
	n.TokenHash = control.HashToken("plaintext-token")
	_, err := f.Agents.Create(ctx, n)
	require.NoError(t, err)

	var stored string
	require.NoError(t, f.db.Reader().NewRaw("SELECT token_hash FROM agents").Scan(ctx, &stored))
	assert.Equal(t, control.HashToken("plaintext-token"), stored)
	assert.NotContains(t, stored, "plaintext-token")

	// The store is what socket auth resolves tokens through.
	var resolver control.TokenResolver = f.Agents
	got, err := resolver.AgentForTokenHash(ctx, control.HashToken("plaintext-token"))
	require.NoError(t, err)
	assert.Equal(t, ident.AgentPrincipal("a1", "1"), got)
	_, err = resolver.AgentForTokenHash(ctx, control.HashToken("other"))
	assert.ErrorIs(t, err, state.ErrNotFound)

	// Anything but a hex sha256 is refused, so a plaintext token can't be
	// stored by mistake.
	n = newAgent("a2", "2")
	n.TokenHash = "plaintext-token"
	_, err = f.Agents.Create(ctx, n)
	assert.ErrorContains(t, err, "CHECK")
}

func TestCreateRefusesConflicts(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")

	cases := map[string]*state.NewAgent{
		"second live agent for a ticket": newAgent("a2", "1"),
		"taken id":                       newAgent("a1", "2"),
		"reused token hash": func() *state.NewAgent {
			n := newAgent("a3", "3")
			n.TokenHash = control.HashToken("token-a1")
			return n
		}(),
		"two primary worktrees": func() *state.NewAgent {
			n := newAgent("a4", "4")
			n.Worktrees = []state.Worktree{{Repo: "x", Path: "/x", Primary: true}, {Repo: "y", Path: "/y", Primary: true}}
			return n
		}(),
		"the same repo twice": func() *state.NewAgent {
			n := newAgent("a5", "5")
			n.Worktrees = []state.Worktree{{Repo: "x", Path: "/x"}, {Repo: "x", Path: "/x2"}}
			return n
		}(),
	}
	// The group returns once its parallel subtests have.
	t.Run("refused", func(t *testing.T) {
		for name, n := range cases {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				_, err := f.Agents.Create(ctx, n)
				assert.ErrorIs(t, err, state.ErrConflict)
			})
		}
	})
	// None of the refused creates left anything behind: each is one
	// transaction, worktrees and history included.
	assert.EqualValues(t, 1, f.count(t, "agents"))
	assert.EqualValues(t, 1, f.count(t, "agent_state_changes"))
	assert.EqualValues(t, 0, f.count(t, "agent_worktrees"))
}

func TestCreateRefusesTheUserNameAndAnEndingState(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	_, err := f.Agents.Create(ctx, newAgent("user", "1"))
	assert.ErrorContains(t, err, "CHECK")

	n := newAgent("a1", "1")
	n.State = state.StateDone
	_, err = f.Agents.Create(ctx, n)
	assert.Error(t, err)
	assert.EqualValues(t, 0, f.count(t, "agents"))
}

func TestATicketGetsANewAgentOnceItsLastEnded(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	f.setState(t, "a1", state.StateDone)

	_, err := f.Agents.Create(ctx, newAgent("a2", "1"))
	require.NoError(t, err)
	live, err := f.Agents.LiveForTicket(ctx, "1")
	require.NoError(t, err)
	assert.Equal(t, ident.AgentID("a2"), live.ID)
}

func TestReleasedForTicketSeesOnlyARelease(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	f.setState(t, "a1", state.StateDone)
	f.createAgent(t, "a2", "2")
	f.setState(t, "a2", state.StateReleased)
	f.createAgent(t, "a3", "3")
	// Given up on by slop-bot, not taken over by a person.
	f.createAgent(t, "a5", "5")
	_, err := f.Agents.SetState(ctx, &state.Transition{Agent: "a5", To: state.StateReleased, Reason: "kept dying", GivenUp: true})
	require.NoError(t, err)

	for ticket, want := range map[ident.TicketID]bool{"1": false, "2": true, "3": false, "4": false, "5": false} {
		got, err := f.Agents.ReleasedForTicket(ctx, ticket)
		require.NoError(t, err)
		assert.Equal(t, want, got, "ticket %s", ticket)
	}
}

// Taken is LiveForTicket and ReleasedForTicket asked of many tickets at
// once: a live agent, or one a person took over, takes its ticket.
func TestTakenIsEveryTicketWithALiveOrTakenOverAgent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	f.setState(t, "a1", state.StateDone)
	f.createAgent(t, "a2", "2")
	f.setState(t, "a2", state.StateReleased)
	f.createAgent(t, "a3", "3")
	f.createAgent(t, "a5", "5")
	_, err := f.Agents.SetState(ctx, &state.Transition{Agent: "a5", To: state.StateReleased, Reason: "kept dying", GivenUp: true})
	require.NoError(t, err)
	// A done agent then a live one, for one ticket: taken.
	f.createAgent(t, "a6", "6")
	f.setState(t, "a6", state.StateDone)
	f.createAgent(t, "a7", "6")

	got, err := f.Agents.Taken(ctx, []ident.TicketID{"1", "2", "3", "4", "5", "6"})
	require.NoError(t, err)
	assert.Equal(t, map[ident.TicketID]bool{"2": true, "3": true, "6": true}, got)
	none, err := f.Agents.Taken(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, none)
}

func TestLatestForTicketIsTheNewestLiveOrEnded(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	_, err := f.Agents.LatestForTicket(ctx, "1")
	require.ErrorIs(t, err, state.ErrNotFound)

	// Same millisecond: creation order still decides.
	f.createAgent(t, "a1", "1")
	f.setState(t, "a1", state.StateDone)
	f.createAgent(t, "a2", "1")
	f.createAgent(t, "b1", "2")
	latest, err := f.Agents.LatestForTicket(ctx, "1")
	require.NoError(t, err)
	assert.Equal(t, ident.AgentID("a2"), latest.ID)

	f.setState(t, "a2", state.StateDone)
	f.clock.Advance(time.Second)
	f.createAgent(t, "a0", "1")
	f.setState(t, "a0", state.StateReleased)
	latest, err = f.Agents.LatestForTicket(ctx, "1")
	require.NoError(t, err)
	assert.Equal(t, ident.AgentID("a0"), latest.ID, "ended, but the newest")
}

func TestSetStateRecordsHistoryAndSince(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")

	f.clock.Advance(time.Minute)
	changed, err := f.Agents.SetState(ctx, &state.Transition{Agent: "a1", To: state.StateWorking, Reason: "first event"})
	require.NoError(t, err)
	assert.True(t, changed)
	f.clock.Advance(time.Minute)
	f.setState(t, "a1", state.StateIdle)

	// Already idle: nothing written, so StateSince still says since when.
	f.clock.Advance(time.Minute)
	changed, err = f.Agents.SetState(ctx, &state.Transition{Agent: "a1", To: state.StateIdle})
	require.NoError(t, err)
	assert.False(t, changed)

	got, err := f.Agents.Get(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, state.StateIdle, got.State)
	assert.Equal(t, t0.Add(2*time.Minute), got.StateSince)

	hist, err := f.Agents.History(ctx, "a1")
	require.NoError(t, err)
	var steps []string
	for _, h := range hist {
		steps = append(steps, fmt.Sprintf("%s->%s@%s %s", h.From, h.To, h.At.Sub(t0), h.Reason))
	}
	assert.Equal(t, []string{"->starting@0s ", "starting->working@1m0s first event", "working->idle@2m0s "}, steps)
}

func TestSetStateFromMustMatch(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")

	_, err := f.Agents.SetState(ctx, &state.Transition{Agent: "a1", From: state.StateWorking, To: state.StateIdle})
	assert.ErrorIs(t, err, state.ErrConflict)
	_, err = f.Agents.SetState(ctx, &state.Transition{Agent: "nope", To: state.StateIdle})
	assert.ErrorIs(t, err, state.ErrNotFound)

	got, err := f.Agents.Get(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, state.StateStarting, got.State)
	assert.EqualValues(t, 1, f.count(t, "agent_state_changes"))
}

func TestConcurrentConditionalSetStateHasOneWinner(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	f.setState(t, "a1", state.StateWorking)

	targets := []state.AgentState{state.StateIdle, state.StateWaitingUser, state.StateStalled, state.StateExited, state.StateCrashed, state.StateDiscussion}
	errs := make([]error, len(targets))
	var wg sync.WaitGroup
	for i, to := range targets {
		wg.Go(func() {
			_, errs[i] = f.Agents.SetState(ctx, &state.Transition{Agent: "a1", From: state.StateWorking, To: to})
		})
	}
	wg.Wait()

	var winner state.AgentState
	for i, err := range errs {
		if err == nil {
			assert.Empty(t, winner, "two transitions out of working both won")
			winner = targets[i]
			continue
		}
		assert.ErrorIs(t, err, state.ErrConflict)
	}
	got, err := f.Agents.Get(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, winner, got.State)
	hist, err := f.Agents.History(ctx, "a1")
	require.NoError(t, err)
	assert.Len(t, hist, 3, "created, working, and the one winner")
}

func TestSetStateRollsBackWhenHistoryCannotBeWritten(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	// The real schema, made to refuse the history row: the state update
	// before it must not survive alone.
	require.NoError(t, f.exec(t, `CREATE TRIGGER no_history BEFORE INSERT ON agent_state_changes
		BEGIN SELECT RAISE(ABORT, 'history refused'); END`))

	f.clock.Advance(time.Minute)
	_, err := f.Agents.SetState(ctx, &state.Transition{Agent: "a1", To: state.StateDone})
	require.ErrorContains(t, err, "history refused")

	got, err := f.Agents.Get(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, state.StateStarting, got.State)
	assert.Equal(t, t0, got.StateSince)
	assert.Nil(t, got.EndedAt)
}

func TestAnEndedAgentIsFrozenAndNoLongerLive(t *testing.T) {
	t.Parallel()
	for _, end := range []state.AgentState{state.StateDone, state.StateReleased} {
		t.Run(string(end), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			ctx := context.Background()
			f.createAgent(t, "a1", "1")
			f.createAgent(t, "a2", "2")
			f.clock.Advance(time.Hour)
			f.setState(t, "a1", end)

			got, err := f.Agents.Get(ctx, "a1")
			require.NoError(t, err)
			assert.Equal(t, ptr(t0.Add(time.Hour)), got.EndedAt)

			_, err = f.Agents.SetState(ctx, &state.Transition{Agent: "a1", To: state.StateWorking})
			assert.ErrorIs(t, err, state.ErrEnded)
			assert.ErrorIs(t, f.Agents.SetProgressNote(ctx, "a1", "x"), state.ErrEnded)
			assert.ErrorIs(t, f.Agents.SetConversation(ctx, "a1", "x", "/ws"), state.ErrEnded)
			_, err = f.Agents.SetState(ctx, &state.Transition{Agent: "a1", To: end, Run: &state.Run{Nudges: 1}})
			assert.ErrorIs(t, err, state.ErrEnded, "an ended agent's run is written no more")
			assert.ErrorIs(t, f.Agents.AddWorktree(ctx, "a1", &state.Worktree{Repo: "r", Path: "/r"}), state.ErrEnded)

			_, err = f.Agents.AgentForTokenHash(ctx, control.HashToken("token-a1"))
			assert.ErrorIs(t, err, state.ErrNotFound, "an ended agent's token authenticates no one")
			_, err = f.Agents.LiveForTicket(ctx, "1")
			assert.ErrorIs(t, err, state.ErrNotFound)
			live, err := f.Agents.ListLive(ctx)
			require.NoError(t, err)
			require.Len(t, live, 1)
			assert.Equal(t, ident.AgentID("a2"), live[0].ID)
		})
	}
}

// A harness that exited or crashed is still the ticket's agent: the daemon
// resumes it, so it stays live, and keeps its token, until something ends it.
func TestExitedAndCrashedAgentsStayLive(t *testing.T) {
	t.Parallel()
	for _, st := range []state.AgentState{state.StateExited, state.StateCrashed} {
		t.Run(string(st), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			ctx := context.Background()
			f.createAgent(t, "a1", "1")
			f.setState(t, "a1", st)

			live, err := f.Agents.LiveForTicket(ctx, "1")
			require.NoError(t, err)
			assert.Equal(t, ident.AgentID("a1"), live.ID)
			assert.Equal(t, st, live.State)
			assert.Nil(t, live.EndedAt, "not ended")
			all, err := f.Agents.ListLive(ctx)
			require.NoError(t, err)
			require.Len(t, all, 1)
			assert.Equal(t, st, all[0].State)
			_, err = f.Agents.AgentForTokenHash(ctx, control.HashToken("token-a1"))
			assert.NoError(t, err, "its token still authenticates it")

			f.setState(t, "a1", state.StateWorking)
			live, err = f.Agents.LiveForTicket(ctx, "1")
			require.NoError(t, err)
			assert.Equal(t, state.StateWorking, live.State)
		})
	}
}

func TestListLiveIsOldestFirstWithWorktrees(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "b", "2")
	f.clock.Advance(time.Second)
	f.createAgent(t, "a", "1")
	require.NoError(t, f.Agents.AddWorktree(ctx, "a", &state.Worktree{Repo: "r", Path: "/w/t1-r", Primary: true}))

	live, err := f.Agents.ListLive(ctx)
	require.NoError(t, err)
	require.Len(t, live, 2)
	assert.Equal(t, ident.AgentID("b"), live[0].ID)
	assert.Empty(t, live[0].Worktrees)
	assert.Equal(t, []state.Worktree{{Repo: "r", Path: "/w/t1-r", Primary: true}}, live[1].Worktrees)
}

func TestAgentFieldUpdates(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")

	require.NoError(t, f.Agents.SetConversation(ctx, "a1", "conv-1", "/agents/a1"))
	require.NoError(t, f.Agents.SetProgressNote(ctx, "a1", "running the e2e suite"))
	got, err := f.Agents.Get(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, "conv-1", got.ConversationID)
	assert.Equal(t, "/agents/a1", got.ConversationDir)
	assert.Equal(t, "running the e2e suite", got.ProgressNote)

	assert.False(t, got.Discussing)
	for _, on := range []bool{true, false} {
		require.NoError(t, f.Agents.SetDiscussing(ctx, "a1", on))
		live, err := f.Agents.LiveForTicket(ctx, "1")
		require.NoError(t, err)
		assert.Equal(t, on, live.Discussing)
	}

	assert.ErrorIs(t, f.Agents.SetProgressNote(ctx, "nope", "x"), state.ErrNotFound)
	_, err = f.Agents.Get(ctx, "nope")
	assert.ErrorIs(t, err, state.ErrNotFound)
}

func TestSetWorktreeBranch(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	f.createAgent(t, "a2", "2")
	require.NoError(t, f.Agents.AddWorktree(ctx, "a1", &state.Worktree{Repo: "a", Path: "/a1/a", Branch: "old-a", Primary: true}))
	require.NoError(t, f.Agents.AddWorktree(ctx, "a1", &state.Worktree{Repo: "b", Path: "/a1/b", Branch: "old-b"}))
	require.NoError(t, f.Agents.AddWorktree(ctx, "a2", &state.Worktree{Repo: "a", Path: "/a2/a", Branch: "old-a"}))
	f.setState(t, "a1", state.StateDone)

	require.NoError(t, f.Agents.SetWorktreeBranch(ctx, "a1", "b", "old-b", "slop-bot/t2/part3b"))

	got, err := f.Agents.Get(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, "old-a", got.Worktrees[0].Branch, "another repo is untouched")
	assert.Equal(t, "slop-bot/t2/part3b", got.Worktrees[1].Branch, "an ended agent's worktree record still updates")
	other, err := f.Agents.Get(ctx, "a2")
	require.NoError(t, err)
	assert.Equal(t, "old-a", other.Worktrees[0].Branch, "another agent's same repo is untouched")
	assert.ErrorIs(t, f.Agents.SetWorktreeBranch(ctx, "a1", "b", "stale-snapshot", "x"), state.ErrConflict)
	assert.NoError(t, f.Agents.SetWorktreeBranch(ctx, "a1", "b", "stale-snapshot", "slop-bot/t2/part3b"), "already there")
	assert.ErrorIs(t, f.Agents.SetWorktreeBranch(ctx, "a1", "missing", "old", "x"), state.ErrNotFound)
	assert.ErrorIs(t, f.Agents.SetWorktreeBranch(ctx, "missing", "a", "old", "x"), state.ErrNotFound)
}

func TestWorktrees(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")

	require.NoError(t, f.Agents.AddWorktree(ctx, "a1", &state.Worktree{Repo: "a", Path: "/a", Primary: true}))
	require.NoError(t, f.Agents.AddWorktree(ctx, "a1", &state.Worktree{Repo: "b", Path: "/b"}))
	assert.ErrorIs(t, f.Agents.AddWorktree(ctx, "a1", &state.Worktree{Repo: "c", Path: "/c", Primary: true}), state.ErrConflict)
	assert.ErrorIs(t, f.Agents.AddWorktree(ctx, "a1", &state.Worktree{Repo: "d", Path: "/b"}), state.ErrConflict)
	assert.ErrorIs(t, f.Agents.AddWorktree(ctx, "nope", &state.Worktree{Repo: "a", Path: "/a"}), state.ErrNotFound)

	// Cleanup runs after the ticket ends.
	f.setState(t, "a1", state.StateDone)
	require.NoError(t, f.Agents.RemoveWorktree(ctx, "a1", "a"))
	assert.ErrorIs(t, f.Agents.RemoveWorktree(ctx, "a1", "a"), state.ErrNotFound)

	got, err := f.Agents.Get(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, []state.Worktree{{Repo: "b", Path: "/b"}}, got.Worktrees)
}

func TestAttachLease(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	lease := func(holder string, d time.Duration) *state.Lease {
		return &state.Lease{Holder: holder, ExpiresAt: f.clock.Now().Add(d)}
	}

	require.NoError(t, f.Agents.AcquireLease(ctx, "a1", lease("cli-1", time.Minute)))
	got, err := f.Agents.Get(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, state.ModeAttached, got.Mode)
	assert.Equal(t, &state.Lease{Holder: "cli-1", ExpiresAt: t0.Add(time.Minute)}, got.Lease)

	// A second attach is refused, naming who holds it.
	err = f.Agents.AcquireLease(ctx, "a1", lease("cli-2", time.Minute))
	assert.ErrorIs(t, err, state.ErrConflict)
	var held *state.LeaseHeldError
	require.ErrorAs(t, err, &held)
	assert.Equal(t, "cli-1", held.Holder)
	assert.Contains(t, err.Error(), "attach lease held by cli-1 until")

	// The holder's heartbeat extends it; nobody else's does.
	require.NoError(t, f.Agents.RenewLease(ctx, "a1", lease("cli-1", 2*time.Minute)))
	assert.ErrorIs(t, f.Agents.RenewLease(ctx, "a1", lease("cli-2", time.Hour)), state.ErrConflict)

	f.clock.Advance(time.Minute)
	expired, err := f.Agents.ExpiredLeases(ctx, f.clock.Now())
	require.NoError(t, err)
	assert.Empty(t, expired)
	f.clock.Advance(time.Minute)
	expired, err = f.Agents.ExpiredLeases(ctx, f.clock.Now())
	require.NoError(t, err)
	require.Len(t, expired, 1)
	assert.Equal(t, ident.AgentID("a1"), expired[0].ID)

	// Expired, so another attach takes it over.
	require.NoError(t, f.Agents.AcquireLease(ctx, "a1", lease("cli-2", time.Minute)))
	assert.ErrorIs(t, f.Agents.ReleaseLease(ctx, "a1", "cli-1"), state.ErrConflict)
	require.NoError(t, f.Agents.ReleaseLease(ctx, "a1", "cli-2"))
	got, err = f.Agents.Get(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, state.ModeProgrammatic, got.Mode)
	assert.Nil(t, got.Lease)

	// Once handed back, a late heartbeat can't re-attach it.
	assert.ErrorIs(t, f.Agents.RenewLease(ctx, "a1", lease("cli-2", time.Minute)), state.ErrConflict)
}

func TestAnAgentThatEndsWhileAttachedCanStillBeReleased(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	require.NoError(t, f.Agents.AcquireLease(ctx, "a1", &state.Lease{Holder: "cli", ExpiresAt: t0.Add(time.Minute)}))
	f.setState(t, "a1", state.StateDone)

	assert.ErrorIs(t, f.Agents.AcquireLease(ctx, "a1", &state.Lease{Holder: "cli-2", ExpiresAt: t0.Add(time.Hour)}), state.ErrEnded)
	require.NoError(t, f.Agents.ReleaseLease(ctx, "a1", "cli"))
	assert.ErrorIs(t, f.Agents.AcquireLease(ctx, "nope", &state.Lease{Holder: "cli", ExpiresAt: t0}), state.ErrNotFound)
}

func TestLeaseColumnsMoveWithTheMode(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.createAgent(t, "a1", "1")
	// The schema refuses a lease on a programmatic agent, and an attached
	// agent without one, whatever writes the row.
	assert.ErrorContains(t, f.exec(t, "UPDATE agents SET lease_holder = 'x' WHERE id = 'a1'"), "CHECK")
	assert.ErrorContains(t, f.exec(t, "UPDATE agents SET mode = 'attached' WHERE id = 'a1'"), "CHECK")
}

func TestTheExpirySweepLosesToAHeartbeatThatBeatIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	require.NoError(t, f.Agents.AcquireLease(ctx, "a1", &state.Lease{Holder: "cli", ExpiresAt: t0.Add(time.Minute)}))

	f.clock.Advance(time.Minute)
	sweptAt := f.clock.Now()
	expired, err := f.Agents.ExpiredLeases(ctx, sweptAt)
	require.NoError(t, err)
	require.Len(t, expired, 1)

	// Expired but not yet swept: its holder is still attached, so the
	// heartbeat renews it (a machine waking from suspend).
	require.NoError(t, f.Agents.RenewLease(ctx, "a1", &state.Lease{Holder: "cli", ExpiresAt: sweptAt.Add(time.Minute)}))

	// The sweep, acting on what it read before the heartbeat, loses.
	assert.ErrorIs(t, f.Agents.ReleaseExpiredLease(ctx, "a1", "cli", sweptAt), state.ErrConflict)
	got, err := f.Agents.Get(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, state.ModeAttached, got.Mode)

	// Left to expire again, the sweep hands it back.
	f.clock.Advance(time.Minute)
	require.NoError(t, f.Agents.ReleaseExpiredLease(ctx, "a1", "cli", f.clock.Now()))
	got, err = f.Agents.Get(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, state.ModeProgrammatic, got.Mode)
}

func TestRenewingTheLeaseOfAnEndedAgentIsErrEnded(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	require.NoError(t, f.Agents.AcquireLease(ctx, "a1", &state.Lease{Holder: "cli", ExpiresAt: t0.Add(time.Minute)}))
	f.setState(t, "a1", state.StateDone)

	assert.ErrorIs(t, f.Agents.RenewLease(ctx, "a1", &state.Lease{Holder: "cli", ExpiresAt: t0.Add(time.Hour)}), state.ErrEnded)
	assert.ErrorIs(t, f.Agents.RenewLease(ctx, "nope", &state.Lease{Holder: "cli", ExpiresAt: t0.Add(time.Hour)}), state.ErrNotFound)
}

func TestRotateTokenHashRetiresTheOldToken(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	n := newAgent("a1", "1")
	n.TokenHash = control.HashToken("old")
	_, err := f.Agents.Create(ctx, n)
	require.NoError(t, err)

	require.NoError(t, f.Agents.RotateTokenHash(ctx, "a1", control.HashToken("new")))
	_, err = f.Agents.AgentForTokenHash(ctx, control.HashToken("old"))
	assert.ErrorIs(t, err, state.ErrNotFound)
	got, err := f.Agents.AgentForTokenHash(ctx, control.HashToken("new"))
	require.NoError(t, err)
	assert.Equal(t, ident.AgentPrincipal("a1", "1"), got)
}

// Migration 00046 drops tui_session from agents, and nothing else: not a
// column, a row, nor what hangs off the table.
func TestDroppingTheTUISessionKeepsTheRestOfEveryAgent(t *testing.T) {
	t.Parallel()
	columns := func(db *sqlitex.DB) []string {
		var names []string
		require.NoError(t, db.Reader().NewRaw("SELECT name FROM pragma_table_info('agents') ORDER BY cid").Scan(t.Context(), &names))
		return names
	}
	// An index with no SQL is one a PRIMARY KEY or UNIQUE made.
	schema := func(db *sqlitex.DB) []string {
		var parts []string
		require.NoError(t, db.Reader().NewRaw(`SELECT type || ' ' || name || ': ' || COALESCE(sql, '') FROM sqlite_schema
			WHERE tbl_name = 'agents' AND type != 'table' ORDER BY 1`).Scan(t.Context(), &parts))
		return parts
	}
	rows := func(db *sqlitex.DB, columns []string) []string {
		var rows []string
		require.NoError(t, db.Reader().NewRaw("SELECT json_array("+strings.Join(columns, ", ")+") FROM agents ORDER BY id").Scan(t.Context(), &rows))
		return rows
	}
	var kept, schemaBefore, rowsBefore []string
	f := upgraded(t, migrationsUpTo(t, 45), func(db *sqlitex.DB) {
		insertOldAgent(t, db, "live", "1")
		insertOldAgent(t, db, "ended", "2")
		for _, q := range []string{
			`UPDATE agents SET tui_session = 't', mode = 'attached', lease_holder = 'l', lease_expires_at = 60, pool = 'urgent', progress_note = 'p' WHERE id = 'live'`,
			`UPDATE agents SET state = 'released', ended_at = 70 WHERE id = 'ended'`,
		} {
			require.NoError(t, sqlitextest.Exec(t, db, q))
		}
		before := columns(db)
		require.Contains(t, before, "tui_session")
		kept = slices.DeleteFunc(before, func(c string) bool { return c == "tui_session" })
		schemaBefore, rowsBefore = schema(db), rows(db, kept)
		require.NotEmpty(t, schemaBefore)
		require.Len(t, rowsBefore, 2)
	})

	assert.Equal(t, kept, columns(f.db))
	assert.Equal(t, schemaBefore, schema(f.db))
	assert.Equal(t, rowsBefore, rows(f.db, kept))
	assert.EqualValues(t, 2, f.count(t, "agent_state_changes"))
	f.createAgent(t, "new", "3")
}
