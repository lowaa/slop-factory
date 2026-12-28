package agents_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/agentspec"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const moveCfg = "harnesses: {claude-code: {}, codex: {}}\nagents: {move_grace: 1m}\n"

var bothHarnesses = []string{"claude-code", "codex"}

// moveTo moves ticket to harness as the user.
func (f *fixture) moveTo(ticket ident.TicketID, harness string) (*agents.Moved, error) {
	f.t.Helper()
	// A move is refused while the agent's start settles.
	f.mgr.WaitStarts()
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
	assert.Contains(t, kick.Text, "- said: > I wrote the exporter.")
	assert.Contains(t, kick.Text, "#### app (")
	assert.Contains(t, kick.Text, "- on slop-bot/t"+string(tk.ID)+"/work")

	next := f.agentFor(tk.ID)
	assert.Equal(t, "codex", next.Harness)
	assert.NotContains(t, f.wts.cleanups.all(), tk.ID, "the worktrees are kept for the next agent")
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
	assert.Equal(t, "codex", history[0].MovedTo.Harness)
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
	f.await(agents.EventState, toState(state.StateRefining))

	_, err := f.moveTo(tk.ID, "codex")
	require.NoError(t, err)
	notice := f.user(s)
	assert.True(t, notice.MidTurn)
	assert.True(t, f.agentFor(tk.ID).MovedTo.Turning)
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
	stopping := make(chan struct{}, 1)
	f.hooks.set(func(h *harnessHooks) {
		h.noSteer = true
		h.stop = func(ident.AgentID) {
			select {
			case stopping <- struct{}{}:
			default:
			}
		}
	})
	s, tk, agent := f.startedAgent("t", nil)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	f.await(agents.EventState, toState(state.StateRefining))

	_, err := f.moveTo(tk.ID, "codex")
	require.NoError(t, err)
	// Stop has the grace context now. Advance only its deadline so the
	// store writes and the successor's startup keep their full timeouts.
	<-stopping
	f.clock.Advance(time.Minute)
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
	ra := f.kickedOff(rs, reporter.ID)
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

const autoMoveCfg = "harnesses: {claude-code: {}, codex: {}}\nagents: {move_grace: 1m, auto_move: {after: 30m, to: [claude-code, codex]}}\n"

// A held ticket's event confirms the scheduler has checked automatic
// moves at the current clock time. Don't run a second scheduler in the test.
func (f *fixture) awaitHoldPass() {
	f.t.Helper()
	tk := f.file("waits", func(nt *tickets.NewTicket) { nt.Agent.Harness = "claude-code" })
	f.await(agents.EventHeld, heldFor(tk.ID))
}

// A started ticket whose harness stays held past agents.auto_move.after
// moves to the first configured harness that isn't held, and the user is
// told.
func TestAnAgentOnAHarnessHeldTooLongIsMoved(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, "harnesses: {claude-code: {}, codex: {}, pi: {}}\nagents: {auto_move: {after: 30m, to: [pi, codex]}}\n", bothHarnesses)
	a := f.reportLimit(99, t0.Add(2*time.Hour))

	f.clock.Advance(29 * time.Minute)
	f.awaitHoldPass()
	assert.Zero(t, f.count(ofType(a.ID, string(api.EventMoved))))
	f.clock.Advance(time.Minute)
	_, kick := f.awaitMoved(a.ID, a.Ticket, "codex")
	assert.Contains(t, kick.Text, "## Handover")
	assert.Equal(t, 1, f.count(func(e *state.Event) bool {
		return string(e.Type) == agents.EventUserTold &&
			strings.Contains(string(e.Payload), "moved from claude-code to codex: claude-code was held by its plan limit for 30m")
	}), "the user is told")
}

// An agent mid-turn on a held harness is left to end its turn, then moved.
func TestAnAutoMoveWaitsForTheTurnToEnd(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, autoMoveCfg, bothHarnesses)
	s, tk, agent := f.startedAgent("t", nil)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart}, fake.Command{Cmd: fake.CmdLimit, Used: 99, ResetsAt: t0.Add(2 * time.Hour).Unix()})
	f.await(string(api.EventLimit), nil)
	f.clock.Advance(45 * time.Minute)
	f.awaitHoldPass()
	assert.Zero(t, f.count(ofType(agent.Agent, string(api.EventMoved))), "mid-turn")

	f.ask(agent)
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
	f.awaitMoved(agent.Agent, tk.ID, "codex")
}

// With nowhere to go (every fallback held too), the agent stays.
func TestAnAutoMoveNeedsAHarnessThatIsntHeld(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, autoMoveCfg, bothHarnesses)
	s, _, other := f.startedAgent("fallback", func(nt *tickets.NewTicket) { nt.Agent.Harness = "codex" })
	f.turn(s, func() {
		f.do(s, fake.Command{Cmd: fake.CmdLimit, Used: 99, ResetsAt: t0.Add(2 * time.Hour).Unix()})
		f.ask(other)
	})
	f.await(agents.EventState, toState(state.StateWaitingUser))
	a := f.reportLimit(99, t0.Add(2*time.Hour))
	f.clock.Advance(time.Hour)
	f.awaitHoldPass()
	assert.Zero(t, f.count(ofType(a.ID, string(api.EventMoved))))
	assert.Nil(t, f.agentFor(a.Ticket).EndedAt)
}

// An agent whose kick-off is still being sent is starting: a move then
// would race the start, whose failure cleans up its worktrees.
func TestAMoveOfAStartingAgentIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, moveCfg, bothHarnesses)
	sending, release := make(chan struct{}), make(chan struct{})
	f.hooks.set(func(h *harnessHooks) {
		h.send = func(context.Context, ident.AgentID, *harness.Message) error {
			close(sending)
			<-release
			return nil
		}
	})
	tk := f.file("t", nil)
	<-sending
	_, err := f.mgr.Move(f.ctx(), ident.UserPrincipal(), &agents.MoveRequest{Ticket: tk.ID, Spec: tickets.AgentSpec{Harness: "codex"}})
	close(release)
	require.ErrorIs(t, err, agents.ErrNotMovable)
	assert.ErrorContains(t, err, "is starting")
}

// A daemon stopped between a move's record and its agent's end finishes
// the move as it starts again: the ticket already names the new harness.
func TestAMoveCutShortByARestartIsFinished(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, moveCfg, bothHarnesses)
	s, tk, agent := f.startedAgent("t", nil)
	f.turn(s, func() { f.ask(agent) })
	f.await(agents.EventState, toState(state.StateWaitingUser))
	require.NoError(t, f.state.Agents.SetMovedTo(f.ctx(), agent.Agent, state.MoveTarget{Harness: "codex"}))
	codex := tickets.AgentSpec{Harness: "codex"}
	_, err := f.tickets.Update(f.ctx(), ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Agent: &codex})
	require.NoError(t, err)

	f.restartWith(nil)
	_, kick := f.awaitMoved(agent.Agent, tk.ID, "codex")
	assert.Contains(t, kick.Text, "## Handover")
	assert.Equal(t, "codex", f.agentFor(tk.ID).Harness)
	assert.NotContains(t, f.wts.cleanups.all(), tk.ID)
}

// A session left running by a daemon restart must exit before another
// harness starts writing to the same worktrees.
type survivingMoveSession struct {
	harness.Conversation
	events  chan harness.Event
	stopped chan struct{}
	notice  string
}

func (s *survivingMoveSession) Events() <-chan harness.Event { return s.events }
func (s *survivingMoveSession) Ref() harness.ConversationRef {
	return harness.ConversationRef{ID: "old"}
}
func (s *survivingMoveSession) Undelivered() []*harness.Message { return nil }
func (s *survivingMoveSession) Send(_ context.Context, msg *harness.Message) error {
	s.notice = msg.Text
	return nil
}
func (s *survivingMoveSession) Stop(context.Context, bool) error {
	close(s.stopped)
	s.events <- harness.Event{Kind: harness.Exited}
	close(s.events)
	return nil
}

func TestAMoveStopsASessionThatSurvivedARestart(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, moveCfg, bothHarnesses)
	s, tk, agent := f.startedAgent("t", nil)
	f.turn(s, func() { f.ask(agent) })
	f.await(agents.EventState, toState(state.StateWaitingUser))
	old := &survivingMoveSession{events: make(chan harness.Event, 1), stopped: make(chan struct{})}
	f.restartWith(func() {
		_, changeErr := f.state.Agents.SetState(f.ctx(), &state.Transition{Agent: agent.Agent, To: state.StateWorking})
		require.NoError(t, changeErr)
		require.NoError(t, f.state.Agents.SetMovedTo(f.ctx(), agent.Agent, state.MoveTarget{Harness: "codex", Turning: true}))
		_, err := f.tickets.Update(f.ctx(), ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Agent: &tickets.AgentSpec{Harness: "codex"}})
		require.NoError(t, err)
		f.hooks.set(func(h *harnessHooks) {
			h.adopt = func(context.Context, ident.AgentID, string) (harness.Conversation, error) { return old, nil }
			h.start = func(context.Context, *harness.Workspace, *harness.ConversationRef) error {
				select {
				case <-old.stopped:
					assert.Contains(t, old.notice, "Commit your work in progress to your branch now")
				default:
					t.Error("successor started while old session still running")
				}
				return nil
			}
		})
	})
	f.awaitMoved(agent.Agent, tk.ID, "codex")
	assert.NotContains(t, f.wts.cleanups.all(), tk.ID)
}

// A failed turn leaves the agent in the plan-limit queue. Its successor
// needs the user's messages before it starts acting on the old brief.
func TestAutoMoveFromLimitWaitIncludesQueuedInstructions(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, autoMoveCfg, bothHarnesses)
	s, tk, a := f.startedAgent("export", nil)
	f.failAtLimit(s, a, t0.Add(2*time.Hour))
	f.tell(a.Agent, "Skip the export and document the format.")
	require.Equal(t, 1, f.pending(a.Agent))
	f.clock.Advance(30 * time.Minute)
	_, kick := f.awaitMoved(a.Agent, tk.ID, "codex")
	assert.Contains(t, kick.Text, "Skip the export and document the format.")
	assert.Zero(t, f.pending(a.Agent))
	assert.Zero(t, f.pending(f.agentFor(tk.ID).ID))
}

func TestMoveRefusedWhenItsRecordCannotBeWritten(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, moveCfg, bothHarnesses)
	s, tk, a := f.startedAgent("export", nil)
	f.turn(s, func() { f.ask(a) })
	f.await(agents.EventState, toState(state.StateWaitingUser))
	f.failOn("BEFORE UPDATE OF moved_to ON agents")
	_, err := f.moveTo(tk.ID, "codex")
	require.ErrorContains(t, err, "injected failure")
	assert.Empty(t, f.ticket(tk.ID).Agent.Harness)
	assert.Equal(t, a.Agent, f.agentFor(tk.ID).ID)
	f.dropFailure()
	f.racing.failGet(tk.ID, errBackendAway)
	_, err = f.moveTo(tk.ID, "codex")
	require.ErrorIs(t, err, errBackendAway)
	f.racing.healGet(tk.ID)
	assert.Empty(t, f.agentFor(tk.ID).MovedTo)
}

func TestMoveInDiscussionKeepsTheDecisionWithTheUser(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, moveCfg, bothHarnesses)
	s, tk, a := f.startedAgent("export", nil)
	f.turn(s, func() {
		require.NoError(t, f.mgr.Discuss(f.ctx(), a, "Replace the format?", []string{"keep", "replace"}, "keep"))
	})
	f.await(agents.EventState, toState(state.StateDiscussion))
	_, err := f.moveTo(tk.ID, "codex")
	require.NoError(t, err)
	next, kick := f.awaitMoved(a.Agent, tk.ID, "codex")
	assert.Contains(t, kick.Text, "Replace the format?")
	assert.Contains(t, kick.Text, "Recommendation: keep")
	f.turn(next, func() {})
	f.await(agents.EventState, toState(state.StateDiscussion))
	assert.Equal(t, tickets.StatusDiscussion, f.ticket(tk.ID).Status)
	require.NoError(t, f.mgr.ResolveDiscussion(f.ctx(), ident.UserPrincipal(), tk.ID, "Keep CSV"))
	assert.Contains(t, f.user(next).Text, "Your discussion is resolved: Keep CSV")
}

func TestAMoveInterruptedBeforeChangingTheTicketResumesTheOriginalAgent(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, moveCfg, bothHarnesses)
	s, tk, a := f.startedAgent("export", func(nt *tickets.NewTicket) {
		nt.Agent = tickets.AgentSpec{Harness: "claude-code", Model: "old-model"}
	})
	f.turn(s, func() { f.ask(a) })
	f.await(agents.EventState, toState(state.StateWaitingUser))
	f.restartWith(func() {
		require.NoError(t, f.state.Agents.SetMovedTo(f.ctx(), a.Agent, state.MoveTarget{Harness: "claude-code", Model: "new-model"}))
	})
	next := f.session()
	f.mgr.WaitStarts()
	assert.Equal(t, s.ID, next.ID)
	assert.Equal(t, a.Agent, f.agentFor(tk.ID).ID)
	assert.Empty(t, f.agentFor(tk.ID).MovedTo)
	assert.Equal(t, 1, f.openAsks(a.Agent))
}

func TestFailedMoveSuccessorKeepsWorktreesAndHandover(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, moveCfg, bothHarnesses)
	s, tk, a := f.startedAgent("export", nil)
	f.turn(s, func() { f.ask(a) })
	f.await(agents.EventState, toState(state.StateWaitingUser))
	_, err := f.state.Messages.Enqueue(f.ctx(), &state.NewMessage{
		From: state.UserParty, To: state.AgentParty(a.Agent), Kind: state.KindTell, Body: "use the staging files",
	})
	require.NoError(t, err)
	f.hooks.set(func(h *harnessHooks) {
		h.send = func(context.Context, ident.AgentID, *harness.Message) error { return errBackendAway }
	})
	_, err = f.moveTo(tk.ID, "codex")
	require.NoError(t, err)
	f.await(agents.EventMisconfigure, heldFor(tk.ID))
	f.mgr.WaitStarts()
	_ = f.session()
	assert.NotContains(t, f.wts.cleanups.all(), tk.ID)
	pending, err := f.state.Agents.Moved(f.ctx(), []ident.TicketID{tk.ID})
	require.NoError(t, err)
	assert.True(t, pending[tk.ID])

	f.hooks.set(func(h *harnessHooks) { h.send = nil })
	f.setStatus(tk.ID, tickets.StatusPreparing)
	f.mgr.Kick()
	kick := f.user(f.session())
	f.mgr.WaitStarts()
	assert.Empty(t, f.agentFor(tk.ID).HandoverFrom)
	assert.Contains(t, kick.Text, "use the staging files")
	assert.Contains(t, kick.Text, "Agent "+string(a.Agent)+" worked it on claude-code")
	assert.Equal(t, 1, f.openAsks(f.agentFor(tk.ID).ID))
}

func TestMoveDoesNotOverwriteAConcurrentSpecChange(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, moveCfg, bothHarnesses)
	f.warnsOfNothing()
	s, tk, a := f.startedAgent("export", nil)
	f.turn(s, func() { f.ask(a) })
	f.await(agents.EventState, toState(state.StateWaitingUser))
	f.mgr.WaitStarts()
	edit := tickets.AgentSpec{Harness: "claude-code", Effort: "high"}
	ctx := f.racing.afterGet(f.ctx(), tk.ID, func() {
		_, err := f.tickets.Update(f.ctx(), ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Agent: &edit})
		assert.NoError(t, err)
	})
	_, err := f.mgr.Move(ctx, ident.UserPrincipal(), &agents.MoveRequest{Ticket: tk.ID, Spec: tickets.AgentSpec{Harness: "codex"}})
	require.ErrorIs(t, err, tickets.ErrSpecChanged)
	assert.Equal(t, edit, f.ticket(tk.ID).Agent)
	assert.Empty(t, f.agentFor(tk.ID).MovedTo)
	assert.Equal(t, 1, f.openAsks(a.Agent))
}

func TestMoveWaitsIfTheSurvivingSessionCannotBeAdopted(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, moveCfg, bothHarnesses)
	s, tk, a := f.startedAgent("export", nil)
	f.turn(s, func() { f.ask(a) })
	f.await(agents.EventState, toState(state.StateWaitingUser))
	f.restartWith(func() {
		require.NoError(t, f.state.Agents.SetMovedTo(f.ctx(), a.Agent, state.MoveTarget{Harness: "codex"}))
		_, err := f.tickets.Update(f.ctx(), ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Agent: &tickets.AgentSpec{Harness: "codex"}})
		require.NoError(t, err)
		f.hooks.set(func(h *harnessHooks) {
			h.adopt = func(context.Context, ident.AgentID, string) (harness.Conversation, error) { return nil, errBackendAway }
		})
	})
	f.await(agents.EventUserTold, toldContaining("could not take back the old session"))
	// A pass that took the ticket for free would start a successor now.
	f.pass()
	f.mgr.WaitStarts()
	assert.Equal(t, a.Agent, f.agentFor(tk.ID).ID)
	assert.NotContains(t, f.wts.cleanups.all(), tk.ID)
}

func TestAutoMoveAfterRestartWaitsForTheFullDelay(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, autoMoveCfg, bothHarnesses)
	s, tk, a := f.startedAgent("export", nil)
	f.failAtLimit(s, a, t0.Add(2*time.Hour))
	f.clock.Advance(25 * time.Minute)
	f.restartWith(nil)
	_ = f.session()
	f.mgr.WaitStarts()
	f.clock.Advance(29 * time.Minute)
	f.awaitHoldPass()
	require.Equal(t, a.Agent, f.agentFor(tk.ID).ID)
	assert.Zero(t, f.count(ofType(a.Agent, string(api.EventMoved))))
	f.clock.Advance(time.Minute)
	f.awaitMoved(a.Agent, tk.ID, "codex")
}

func TestBackgroundMoveSkipsACappedFallback(t *testing.T) {
	t.Parallel()
	const cfg = "harnesses: {claude-code: {}, codex: {}, pi: {}}\nagents: {auto_move: {after: 30m, to: [codex, pi]}}\n"
	f := newFixtureFor(t, cfg, []string{"claude-code", "codex", "pi"})
	reporter, _, p := f.startedAgent("foreground", func(nt *tickets.NewTicket) { nt.Agent.Harness = "codex" })
	f.turn(reporter, func() {
		f.do(reporter, fake.Command{Cmd: fake.CmdLimit, Window: "week", Weekly: true, Used: 81, ResetsAt: t0.Add(time.Hour).Unix()})
		f.ask(p)
	})
	f.await(agents.EventState, toState(state.StateWaitingUser))

	s, tk, a := f.startedAgent("audit", background)
	f.failAtLimit(s, a, t0.Add(2*time.Hour))
	_, err := f.moveTo(tk.ID, "codex")
	require.ErrorIs(t, err, agents.ErrHarnessHeld)
	f.clock.Advance(30 * time.Minute)
	f.awaitMoved(a.Agent, tk.ID, "pi")
	assert.Equal(t, "pi", f.ticket(tk.ID).Agent.Harness)
	assert.True(t, f.ticket(tk.ID).Background)
}
