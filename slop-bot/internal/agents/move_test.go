package agents_test

import (
	"encoding/json"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/agentspec"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const moveCfg = "harnesses: {claude-code: {}, codex: {}}\nagents: {move_grace: 1m}\n"

var bothHarnesses = []string{"claude-code", "codex"}

// moveTo moves ticket to harness as the user.
func (f *fixture) moveTo(ticket ident.TicketID, harness string) (*agents.Moved, error) {
	f.t.Helper()
	return f.mgr.Move(f.ctx(), ident.UserPrincipal(), &agents.MoveRequest{Ticket: ticket, Spec: tickets.AgentSpec{Harness: harness}, Why: "the user moved it"})
}

// awaitMoved waits for agent's end by a move, then for its successor's
// start on to, and returns the successor's session and kick-off.
func (f *fixture) awaitMoved(agent ident.AgentID, ticket ident.TicketID, to string) (*fake.Session, *fake.Report) {
	f.t.Helper()
	f.await(agents.EventFinished, func(e *state.Event) bool {
		var p api.EndedPayload
		_ = json.Unmarshal(e.Payload, &p)
		return e.Agent == agent && p.Reason == "moved to "+to
	})
	ev := f.await(agents.EventSpawned, heldFor(ticket))
	var p api.SpawnedPayload
	require.NoError(f.t, json.Unmarshal(ev.Payload, &p))
	assert.Equal(f.t, to, p.Harness)
	s := f.session()
	return s, f.user(s)
}

// A move between turns stops the agent, keeps its worktrees, and starts
// the next on the new harness, briefed with the work so far: what it said,
// its unanswered question (asked again, as the new agent's), and the git
// state of the worktrees it takes over.
func TestAMoveBetweenTurnsHandsTheTicketOver(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, moveCfg, bothHarnesses)
	s, tk, agent := f.startedAgent("Add export", nil)
	f.turn(s, func() {
		f.do(s, fake.Command{Cmd: fake.CmdText, Text: "I wrote the exporter."})
		_, err := f.mgr.Ask(f.ctx(), agent, "CSV or XLSX?", []string{"CSV", "XLSX"}, "CSV")
		require.NoError(t, err)
	})
	f.await(agents.EventState, toState(state.StateWaitingUser))
	require.NoError(t, f.state.Agents.SetProgressNote(f.ctx(), agent.Agent, "exporter written, tests next"))

	moved, err := f.moveTo(tk.ID, "codex")
	require.NoError(t, err)
	assert.Equal(t, agent.Agent, moved.Agent)
	assert.Equal(t, "claude-code", moved.From)
	assert.Equal(t, "codex", moved.To.Harness)
	_, kick := f.awaitMoved(agent.Agent, tk.ID, "codex")

	assert.Contains(t, kick.Text, `assigned ticket `+string(tk.ID)+`: "Add export"`)
	assert.Contains(t, kick.Text, "## Handover")
	assert.Contains(t, kick.Text, "Agent "+string(agent.Agent)+" worked it on claude-code")
	assert.Contains(t, kick.Text, `Its last progress note: "exporter written, tests next"`)
	assert.Contains(t, kick.Text, "- said: I wrote the exporter.")
	assert.Contains(t, kick.Text, "#### app (")
	assert.Contains(t, kick.Text, "- on slop-bot/t"+string(tk.ID)+"/work")

	next := f.agentFor(tk.ID)
	assert.Equal(t, "codex", next.Harness)
	assert.NotContains(t, f.wts.cleanups, tk.ID, "the worktrees are kept for the next agent")
	assert.Equal(t, "codex", f.ticket(tk.ID).Agent.Harness, "the ticket says where it runs now")

	asks, err := f.state.Messages.OpenAsksFrom(f.ctx(), next.ID)
	require.NoError(t, err)
	require.Len(t, asks, 1, "the question is the new agent's to have answered")
	assert.Equal(t, "CSV or XLSX?", asks[0].Body)
	assert.Equal(t, []string{"CSV", "XLSX"}, asks[0].Options)
	assert.Contains(t, kick.Text, "- ask ")
	assert.Contains(t, kick.Text, "CSV or XLSX? (options: CSV; XLSX; recommended: CSV)")
	assert.Equal(t, 0, f.openAsks(agent.Agent))

	history, err := f.state.Agents.ForTicket(f.ctx(), tk.ID)
	require.NoError(t, err)
	require.Len(t, history, 2)
	assert.Equal(t, "codex", history[0].MovedTo)
	assert.Empty(t, history[1].MovedTo)
}

// A ticket already in progress isn't one the scheduler starts by itself:
// the move is what has it start the next agent.
func TestAMovedTicketInProgressGetsItsNextAgent(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, moveCfg, bothHarnesses)
	s, tk, agent := f.startedAgent("t", func(nt *tickets.NewTicket) { nt.Status = tickets.StatusOpen })
	f.turn(s, func() { f.ask(agent) })
	f.await(agents.EventState, toState(state.StateWaitingUser))
	// The agent's start walks it to in progress; done here too, whichever
	// lands first, so the move meets it there.
	open, inProgress := tickets.StatusOpen, tickets.StatusInProgress
	_, err := f.tickets.Update(f.ctx(), ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Status: &inProgress, IfStatus: &open})
	if err != nil {
		require.ErrorIs(t, err, tickets.ErrStatusChanged)
	}
	require.Equal(t, tickets.StatusInProgress, f.ticket(tk.ID).Status)

	_, err = f.moveTo(tk.ID, "codex")
	require.NoError(t, err)
	_, kick := f.awaitMoved(agent.Agent, tk.ID, "codex")
	assert.Contains(t, kick.Text, "It is in progress: carry on with the work")
}

// Mid-turn, a harness that takes messages during a turn is told to commit
// its work, and its turn is let end before it stops.
func TestAMoveMidTurnTellsTheAgentToCommitFirst(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, moveCfg, bothHarnesses)
	s, tk, agent := f.startedAgent("t", nil)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})

	_, err := f.moveTo(tk.ID, "codex")
	require.NoError(t, err)
	notice := f.user(s)
	assert.True(t, notice.MidTurn)
	assert.Contains(t, notice.Text, "Commit your work in progress to your branch now")
	assert.Zero(t, f.count(ofType(agent.Agent, agents.EventFinished)), "its turn is let end")

	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
	_, kick := f.awaitMoved(agent.Agent, tk.ID, "codex")
	assert.Contains(t, kick.Text, "## Handover")
}

// A turn that doesn't end within agents.move_grace is cut off; a harness
// that can't take a message mid-turn isn't told anything.
func TestAMoveCutsOffATurnPastTheGrace(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, moveCfg, bothHarnesses)
	f.hooks.set(func(h *harnessHooks) { h.noSteer = true })
	s, tk, agent := f.startedAgent("t", nil)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})

	_, err := f.moveTo(tk.ID, "codex")
	require.NoError(t, err)
	// The grace runs on the fake clock: moved on until the stop gives up
	// on the turn.
	for f.count(ofType(agent.Agent, agents.EventFinished)) == 0 {
		f.clock.Advance(time.Minute)
		runtime.Gosched()
	}
	_, kick := f.awaitMoved(agent.Agent, tk.ID, "codex")
	assert.Contains(t, kick.Text, "## Handover")
	assert.Equal(t, 0, f.systemMessages(agent.Agent, "Commit your work in progress"), "nothing it could read mid-turn")
}

func TestAMoveIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, "harnesses: {claude-code: {}, codex: {}, pi: {}}\n", bothHarnesses)
	s, tk, agent := f.startedAgent("t", nil)
	f.turn(s, func() { f.ask(agent) })
	f.await(agents.EventState, toState(state.StateWaitingUser))
	idle := f.file("never started", func(nt *tickets.NewTicket) { nt.Assignee = "" })

	for name, tc := range map[string]struct {
		by     ident.Principal
		ticket ident.TicketID
		spec   tickets.AgentSpec
		want   error
	}{
		"by an agent":           {agent, tk.ID, tickets.AgentSpec{Harness: "codex"}, agents.ErrUserOnly},
		"to no harness":         {ident.UserPrincipal(), tk.ID, tickets.AgentSpec{}, agentspec.ErrInvalid},
		"to an unknown harness": {ident.UserPrincipal(), tk.ID, tickets.AgentSpec{Harness: "cursor"}, agentspec.ErrInvalid},
		"to one not built":      {ident.UserPrincipal(), tk.ID, tickets.AgentSpec{Harness: "pi"}, agentspec.ErrInvalid},
		"to a bad effort":       {ident.UserPrincipal(), tk.ID, tickets.AgentSpec{Harness: "claude-code", Effort: "ludicrous"}, agentspec.ErrInvalid},
		"to where it runs":      {ident.UserPrincipal(), tk.ID, tickets.AgentSpec{Harness: "claude-code"}, agents.ErrSameSpec},
		"with no agent":         {ident.UserPrincipal(), idle.ID, tickets.AgentSpec{Harness: "codex"}, agents.ErrNoLiveAgent},
	} {
		_, err := f.mgr.Move(f.ctx(), tc.by, &agents.MoveRequest{Ticket: tc.ticket, Spec: tc.spec, Why: "test"})
		require.ErrorIs(t, err, tc.want, name)
	}
	assert.Zero(t, f.count(ofType("", string(api.EventMoved))))
	assert.Equal(t, "", f.ticket(tk.ID).Agent.Harness, "a refused move leaves the ticket as it was")
	a, err := f.state.Agents.Get(f.ctx(), agent.Agent)
	require.NoError(t, err)
	assert.Empty(t, a.MovedTo)
	assert.Nil(t, a.EndedAt)
}

// A harness at its plan limit is no place to move to: the agent would only
// wait there.
func TestAMoveToAHeldHarnessIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, moveCfg, bothHarnesses)
	reporter := f.file("reporter", func(nt *tickets.NewTicket) { nt.Agent.Harness = "codex" })
	rs := f.session()
	f.user(rs)
	ra := f.agentFor(reporter.ID)
	f.turn(rs, func() {
		f.do(rs, fake.Command{Cmd: fake.CmdLimit, Used: 99, ResetsAt: t0.Add(time.Hour).Unix()})
		f.ask(ident.AgentPrincipal(ra.ID, reporter.ID))
	})
	f.await(agents.EventState, toState(state.StateWaitingUser))

	s, tk, agent := f.startedAgent("t", nil)
	f.turn(s, func() { f.ask(agent) })
	f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == agent.Agent && toState(state.StateWaitingUser)(e) })
	_, err := f.moveTo(tk.ID, "codex")
	require.ErrorIs(t, err, agents.ErrHarnessHeld)
	assert.ErrorContains(t, err, "codex is at its plan limit until")
	assert.Nil(t, f.agentFor(tk.ID).EndedAt)
}

// A person attached to the agent has it: the move waits for the hand-back.
func TestAMoveOfAnAttachedAgentIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, moveCfg, bothHarnesses)
	s, tk, agent := f.startedAgent("t", nil)
	f.turn(s, func() { f.ask(agent) })
	f.await(agents.EventState, toState(state.StateWaitingUser))
	_, err := f.mgr.Attach(f.ctx(), &agents.AttachRequest{Target: string(tk.ID), Holder: "ada"})
	require.NoError(t, err)

	_, err = f.moveTo(tk.ID, "codex")
	require.ErrorIs(t, err, agents.ErrNotMovable)
	assert.ErrorContains(t, err, "a person has agent")
}
