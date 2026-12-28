package agents_test

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// heredoc is a command of the kind Claude Code's checks can't classify,
// and asks about even in permissive mode.
const heredoc = "python3 - <<'EOF'\nprint(\"$x $$ 'q' \\\"n\\\"\")\nEOF\n | grep -v x"

// asking has a working agent's harness ask permission to run command,
// and returns the ask it became.
func (f *fixture) asking(request, command string) (*fake.Session, *state.Agent, *state.Ask) {
	f.t.Helper()
	s, a := f.working("t")
	input := `{"command":` + jsonString(f.t, command) + `}`
	f.do(s, fake.Command{Cmd: fake.CmdPermission, Request: request, Tool: "Bash", Text: input})
	f.await(agents.EventState, toState(state.StateWaitingUser))
	return s, a, f.permissionAsk(a.ID, request)
}

func (f *fixture) permissionAsk(agent ident.AgentID, request string) *state.Ask {
	f.t.Helper()
	open, err := f.state.Messages.OpenAsksFrom(context.Background(), agent)
	require.NoError(f.t, err)
	for _, a := range open {
		if a.Permission != nil && a.Permission.RequestID == request {
			return a
		}
	}
	require.FailNow(f.t, "no open permission ask for "+request)
	return nil
}

func (f *fixture) closedAsk(id int64) *state.Ask {
	f.t.Helper()
	ask, err := f.state.Messages.GetAsk(context.Background(), id)
	require.NoError(f.t, err)
	require.NotNil(f.t, ask.ClosedAt, "ask %d is still open", id)
	return ask
}

func TestAPermissionRequestIsAskedWithTheWholeCall(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	_, a, ask := f.asking("req-1", heredoc)
	assert.Equal(t, state.Party(a.ID), ask.From)
	assert.JSONEq(t, `{"command":`+jsonString(t, heredoc)+`}`, string(ask.Permission.Input))
	assert.Equal(t, "Bash", ask.Permission.Tool)
	assert.Equal(t, "/fake", ask.Permission.Cwd)
	assert.Contains(t, ask.Body, "Command:\n"+heredoc+"\n", "the command as it would run, whole")
	assert.Contains(t, ask.Body, "Working directory: /fake")
	assert.Contains(t, ask.Body, "slop-bot allow "+itoa(ask.ID))
	assert.Contains(t, ask.Body, "slop-bot deny "+itoa(ask.ID))
	got, err := f.state.Agents.Get(f.ctx(), a.ID)
	require.NoError(t, err)
	assert.Equal(t, state.StateWaitingUser, got.State)
}

func TestAnAllowReachesTheHarnessAndTheTurnGoesOn(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, _, ask := f.asking("req-1", "rm -rf build")
	require.NoError(t, f.mgr.AnswerPermission(f.ctx(), ident.UserPrincipal(), ask.ID, true, ""))
	r, err := s.Expect(f.ctx(), fake.RepPermission)
	require.NoError(t, err)
	assert.Equal(t, "req-1", r.ID, "the answer names the request it was asked for")
	assert.True(t, r.Allow)
	f.await(agents.EventState, toState(state.StateRefining))
	assert.Equal(t, "allowed by the user", f.closedAsk(ask.ID).ClosedNote)

	err = f.mgr.AnswerPermission(f.ctx(), ident.UserPrincipal(), ask.ID, false, "")
	require.ErrorIs(t, err, agents.ErrNotPending, "a repeated answer is refused")
}

func TestADenyGivesTheAgentTheReason(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, _, ask := f.asking("req-1", "rm -rf build")
	require.NoError(t, f.mgr.AnswerPermission(f.ctx(), ident.UserPrincipal(), ask.ID, false, "use make clean"))
	r, err := s.Expect(f.ctx(), fake.RepPermission)
	require.NoError(t, err)
	assert.Equal(t, "req-1", r.ID)
	assert.False(t, r.Allow)
	assert.Equal(t, "use make clean", r.Text)
	assert.Equal(t, "denied by the user: use make clean", f.closedAsk(ask.ID).ClosedNote)
}

// The harness's own word that a request is over can be handled before the
// answer it was given is recorded.
func TestAnAnswerIsRecordedThoughTheHarnessClosesTheRequestFirst(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, reason, note string
		allow              bool
	}{
		{name: "allow", allow: true, note: "allowed by the user"},
		{name: "deny", reason: "use make clean", note: "denied by the user: use make clean"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, "")
			_, _, ask := f.asking("req-1", "rm -rf build")
			f.hooks.set(func(h *harnessHooks) {
				h.answered = func(ident.AgentID) {
					f.await(agents.EventState, toState(state.StateRefining))
					f.closedAsk(ask.ID)
				}
			})
			require.NoError(t, f.mgr.AnswerPermission(f.ctx(), ident.UserPrincipal(), ask.ID, tc.allow, tc.reason))
			assert.Equal(t, tc.note, f.closedAsk(ask.ID).ClosedNote)
		})
	}
}

func TestAWithdrawnRequestCanNoLongerBeAnswered(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a, ask := f.asking("req-1", "touch x")
	f.do(s, fake.Command{Cmd: fake.CmdPermissionCancel, Request: "req-1"})
	f.await(agents.EventState, toState(state.StateRefining))
	assert.Equal(t, "withdrawn", f.closedAsk(ask.ID).ClosedNote)

	err := f.mgr.AnswerPermission(f.ctx(), ident.UserPrincipal(), ask.ID, true, "")
	require.ErrorIs(t, err, agents.ErrNotPending, "nothing approves late")
	// Nothing reached the harness: the next thing it hears is this tell.
	f.tell(a.ID, "carry on")
	_, err = s.Expect(f.ctx(), fake.RepUser)
	require.NoError(t, err)
}

func TestAnAnswerReachesOnlyItsOwnRequest(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a, first := f.asking("req-1", "touch a")
	f.do(s, fake.Command{Cmd: fake.CmdPermission, Request: "req-2", Tool: "Bash", Text: `{"command":"touch b"}`})
	second := f.awaitPermissionAsk(a.ID, "req-2")

	require.NoError(t, f.mgr.AnswerPermission(f.ctx(), ident.UserPrincipal(), second.ID, true, ""))
	r, err := s.Expect(f.ctx(), fake.RepPermission)
	require.NoError(t, err)
	assert.Equal(t, "req-2", r.ID)
	assert.Nil(t, f.permissionAsk(a.ID, "req-1").ClosedAt, "the first still waits")
	got, err := f.state.Agents.Get(f.ctx(), a.ID)
	require.NoError(t, err)
	assert.Equal(t, state.StateWaitingUser, got.State, "still waiting on the first")

	require.NoError(t, f.mgr.AnswerPermission(f.ctx(), ident.UserPrincipal(), first.ID, false, ""))
	r, err = s.Expect(f.ctx(), fake.RepPermission)
	require.NoError(t, err)
	assert.Equal(t, "req-1", r.ID)
	f.await(agents.EventState, toState(state.StateRefining))
}

// awaitPermissionAsk waits for agent's harness's request to have become
// an ask: the pump records it before the machine sees it.
func (f *fixture) awaitPermissionAsk(agent ident.AgentID, request string) *state.Ask {
	f.t.Helper()
	f.await(agents.EventAsked, func(e *state.Event) bool { return e.Agent == agent })
	return f.permissionAsk(agent, request)
}

func TestOnlyTheUserAnswersAPermissionAsk(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	_, a, ask := f.asking("req-1", "touch x")
	err := f.mgr.AnswerPermission(f.ctx(), ident.AgentPrincipal(a.ID, a.Ticket), ask.ID, true, "")
	require.ErrorIs(t, err, agents.ErrUserOnly)
	assert.Nil(t, f.permissionAsk(a.ID, "req-1").ClosedAt)
}

func TestAQuestionIsNotAnsweredByAllow(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	_, a := f.waitingAgent("t", nil)
	open, err := f.state.Messages.OpenAsksFrom(f.ctx(), a.Agent)
	require.NoError(t, err)
	require.Len(t, open, 1)
	err = f.mgr.AnswerPermission(f.ctx(), ident.UserPrincipal(), open[0].ID, true, "")
	require.ErrorIs(t, err, agents.ErrNotPending)
	require.ErrorIs(t, f.mgr.AnswerPermission(f.ctx(), ident.UserPrincipal(), 999999, true, ""), state.ErrNoAsk)
}

func TestATellDoesNotCloseAPermissionAsk(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	f.warnsOfNothing()
	s, a, ask := f.asking("req-1", "touch x")
	f.tell(a.ID, "allow")
	_, err := s.Expect(f.ctx(), fake.RepUser)
	require.NoError(t, err, "steered into the turn")
	assert.Nil(t, f.permissionAsk(a.ID, "req-1").ClosedAt, "a tell isn't the answer: allow is")
	require.NoError(t, f.mgr.AnswerPermission(f.ctx(), ident.UserPrincipal(), ask.ID, true, ""))
}

func TestATurnEndingClosesItsPermissionAsk(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, _, ask := f.asking("req-1", "touch x")
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd, Outcome: "interrupted"})
	r, err := s.Expect(f.ctx(), fake.RepPermission)
	require.NoError(t, err)
	assert.False(t, r.Allow, "denied, never left to approve late")
	assert.Equal(t, "the turn ended", f.closedAskEventually(ask.ID).ClosedNote)
}

// closedAskEventually is ask id once it has closed: the pump closes it
// after the fake has reported the denial.
func (f *fixture) closedAskEventually(id int64) *state.Ask {
	f.t.Helper()
	f.await(agents.EventState, toState(state.StateIdle))
	return f.closedAsk(id)
}

func TestAWaitingAgentIsNotStalled(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "agents: {stall_after: 15m}\n")
	_, a, ask := f.asking("req-1", "touch x")
	f.clock.Advance(16 * time.Minute)
	require.NoError(t, f.mgr.AnswerPermission(f.ctx(), ident.UserPrincipal(), ask.ID, true, ""))
	f.await(agents.EventState, toState(state.StateRefining))
	assert.Zero(t, f.count(func(e *state.Event) bool { return e.Agent == a.ID && toState(state.StateStalled)(e) }))
}

func TestAPermissionAskIsRemindedOfWithHowToAnswerIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "agents: {ask_reminder_after: 1h}\n")
	_, _, ask := f.asking("req-1", "touch x")
	f.clock.Advance(time.Hour)
	f.await(agents.EventAskReminded, nil)
	got := f.reminders()
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "slop-bot allow "+itoa(ask.ID))
}

func jsonString(t testing.TB, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	require.NoError(t, err)
	return string(b)
}

func itoa(id int64) string { return strconv.FormatInt(id, 10) }

// A daemon that died with a permission ask open finds it gone with the
// session: the ask closes, and the agent, which was mid-turn, is resumed
// and told its turn may have been cut short, not left waiting on nothing.
func TestARestartClosesAPermissionAskLeftOpen(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a := f.waitingAgent("t", nil)
	var lost int64
	f.restartWith(func() {
		ask, err := f.state.Messages.Ask(context.Background(), &state.NewAsk{
			From: a.Agent, Question: "may it run?",
			Permission: &state.Permission{RequestID: "req-1", Tool: "Bash", Input: []byte(`{"command":"touch x"}`), Cwd: "/fake"},
		})
		require.NoError(t, err)
		lost = ask.ID
	})

	resumed := f.session()
	assert.Equal(t, s.ID, resumed.ID)
	assert.Contains(t, f.user(resumed).Text, "your last turn may have been cut short")
	assert.Equal(t, "slop-bot restarted, and the request went with the session", f.closedAsk(lost).ClosedNote)
}

// recordedPermissionAsk records a permission ask from agent for a request
// its harness was never asked, as one left behind would be.
func (f *fixture) recordedPermissionAsk(agent ident.AgentID, request string) *state.Ask {
	f.t.Helper()
	ask, err := f.state.Messages.Ask(f.ctx(), &state.NewAsk{
		From:       agent,
		Question:   "permission to run Bash",
		Permission: &state.Permission{RequestID: request, Tool: "Bash", Input: json.RawMessage(`{"command":"ls"}`)},
	})
	require.NoError(f.t, err)
	return ask
}

// An ask whose request the harness no longer has is closed, not answered.
func TestAnAnswerToARequestTheHarnessDoesntHaveIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	f.warnsOfNothing()
	_, a := f.working("t")
	ask := f.recordedPermissionAsk(a.ID, "ghost")

	err := f.mgr.AnswerPermission(f.ctx(), ident.UserPrincipal(), ask.ID, true, "")
	require.ErrorIs(t, err, agents.ErrNotPending)
	assert.Equal(t, "the request was no longer pending", f.closedAsk(ask.ID).ClosedNote)
}

// A parked agent has no session to answer: its ask is closed, not answered.
func TestAnAnswerToAnAgentWithoutASessionIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t, twoLive)
	_, first := f.waitingAgent("first", nil)
	f.clock.Advance(time.Minute)
	f.waitingAgent("second", nil)
	f.file("third", nil)
	f.await(agents.EventParked, of(first.Agent))
	ask := f.recordedPermissionAsk(first.Agent, "req-1")

	err := f.mgr.AnswerPermission(f.ctx(), ident.UserPrincipal(), ask.ID, true, "")
	require.ErrorIs(t, err, agents.ErrNotPending)
	assert.Equal(t, "the session ended before anyone answered", f.closedAsk(ask.ID).ClosedNote)
}

// A request that can't be put to the user is denied, never left pending to
// hold the turn.
func TestARequestThatCantBeRecordedIsDenied(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a := f.working("t")
	f.failOn("BEFORE INSERT ON asks")
	f.do(s, fake.Command{Cmd: fake.CmdPermission, Request: "req-1", Tool: "Bash", Text: `{"command":"ls"}`})

	r, err := s.Expect(f.ctx(), fake.RepPermission)
	require.NoError(t, err)
	assert.Equal(t, "req-1", r.ID)
	assert.False(t, r.Allow)
	assert.Contains(t, r.Text, "couldn't")
	f.dropFailure()
	assert.Zero(t, f.openAsks(a.ID))
}

// An ask left open when its agent ends is closed with its session, and an
// answer then says how it closed.
func TestAnAnswerAfterTheAgentEndedSaysSo(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a := f.working("t")
	ask := f.recordedPermissionAsk(a.ID, "req-1")
	f.turn(s, func() { require.NoError(t, f.mgr.Done(f.ctx(), ident.AgentPrincipal(a.ID, a.Ticket), "shipped")) })
	f.await(agents.EventFinished, of(a.ID))

	err := f.mgr.AnswerPermission(f.ctx(), ident.UserPrincipal(), ask.ID, true, "")
	require.ErrorIs(t, err, agents.ErrNotPending)
	assert.ErrorContains(t, err, "closed (the session ended before anyone answered)")
}
