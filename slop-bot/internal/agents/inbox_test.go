package agents_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func (f *fixture) twoQuestions() (*fake.Session, ident.Principal, int64, int64) {
	f.t.Helper()
	s, _, agent := f.startedAgent("export", nil)
	var ids []int64
	f.turn(s, func() {
		for _, question := range []string{"Which format?", "Include headers?"} {
			ask, err := f.mgr.Ask(f.ctx(), agent, question, nil, "")
			require.NoError(f.t, err)
			ids = append(ids, ask.ID)
		}
	})
	f.await(agents.EventState, toState(state.StateWaitingUser))
	return s, agent, ids[0], ids[1]
}

func TestCLITellAnswersBothQuestions(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, agent, first, second := f.twoQuestions()
	msg, err := f.mgr.Tell(f.ctx(), ident.UserPrincipal(), string(agent.Ticket), "CSV with headers", false)
	require.NoError(t, err)
	assert.Equal(t, state.KindAnswer, msg.Kind)
	assert.Contains(t, f.user(s).Text, msg.Body)
	assert.Equal(t, msg.ID, f.closedAsk(first).AnswerID)
	assert.Equal(t, msg.ID, f.closedAsk(second).AnswerID)
}

func TestInboxMessageAndIndividualAnswers(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, agent, first, second := f.twoQuestions()
	ctx, user := f.ctx(), ident.UserPrincipal()
	note := &state.UserMessage{Agent: agent.Agent, RequestID: "note", Body: "Use the draft"}
	id, err := f.mgr.SendMessage(ctx, user, note)
	require.NoError(t, err)
	retry, err := f.mgr.SendMessage(ctx, user, note)
	require.NoError(t, err)
	assert.Equal(t, id, retry)
	assert.Contains(t, f.user(s).Text, note.Body)
	require.Equal(t, 2, f.openAsks(agent.Agent))
	f.turn(s, nil)
	f.await(agents.EventState, toState(state.StateWaitingUser))

	reply := &state.UserMessage{Agent: agent.Agent, RequestID: "headers", Body: "Yes"}
	id, err = f.mgr.AnswerQuestion(ctx, user, reply, second)
	require.NoError(t, err)
	retry, err = f.mgr.AnswerQuestion(ctx, user, reply, second)
	require.NoError(t, err)
	assert.Equal(t, id, retry)
	got := f.user(s)
	assert.Contains(t, got.Text, "Include headers?")
	assert.Contains(t, got.Text, reply.Body)
	assert.Equal(t, id, f.closedAsk(second).AnswerID)
	_, err = f.mgr.AnswerQuestion(ctx, user, reply, first)
	require.ErrorIs(t, err, state.ErrConflict, "the key is already bound to the second question")
	open, err := f.state.Messages.OpenAsksFrom(ctx, agent.Agent)
	require.NoError(t, err)
	require.Len(t, open, 1)
	assert.Equal(t, first, open[0].ID)
	f.turn(s, nil)
	f.await(agents.EventState, toState(state.StateWaitingUser))

	f.restartWith(nil)
	resumed := f.session()
	require.Equal(t, s.ID, resumed.ID)
	retry, err = f.mgr.AnswerQuestion(ctx, user, reply, second)
	require.NoError(t, err)
	assert.Equal(t, id, retry)
	assert.Equal(t, state.StateWaitingUser, f.agentFor(agent.Ticket).State)
	last := &state.UserMessage{Agent: agent.Agent, RequestID: "format", Body: "CSV"}
	id, err = f.mgr.AnswerQuestion(ctx, user, last, first)
	require.NoError(t, err)
	got = f.user(resumed)
	assert.False(t, got.MidTurn)
	assert.Contains(t, got.Text, last.Body)
	assert.Equal(t, id, f.closedAsk(first).AnswerID)
	assert.Zero(t, f.openAsks(agent.Agent))
	f.do(resumed, fake.Command{Cmd: fake.CmdTurnStart})
	f.await(agents.EventState, toState(state.StateRefining))
	assert.Equal(t, 3, f.count(ofType(agent.Agent, agents.EventQueued)))
	assert.Equal(t, 3, f.count(ofType(agent.Agent, agents.EventDelivered)))
}

func TestInboxCompetingAnswers(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, agent, first, _ := f.twoQuestions()
	type result struct {
		body string
		id   int64
		err  error
	}
	ctx := f.ctx()
	start := make(chan struct{})
	results := make(chan result, 2)
	for _, body := range []string{"CSV", "XLSX"} {
		go func() {
			req := &state.UserMessage{Agent: agent.Agent, RequestID: "tab-" + body, Body: body}
			<-start
			id, err := f.mgr.AnswerQuestion(ctx, ident.UserPrincipal(), req, first)
			results <- result{body, id, err}
		}()
	}
	close(start)
	won, lost := <-results, <-results
	if won.err != nil {
		won, lost = lost, won
	}
	require.NoError(t, won.err)
	require.ErrorIs(t, lost.err, state.ErrConflict)
	assert.Zero(t, lost.id)
	assert.Equal(t, won.id, f.closedAsk(first).AnswerID)
	got := f.user(s)
	assert.Contains(t, got.Text, won.body)
	assert.NotContains(t, got.Text, lost.body)
	assert.Equal(t, 1, f.count(ofType(agent.Agent, agents.EventQueued)))
	assert.Equal(t, 1, f.openAsks(agent.Agent))
}

func TestInboxTextCannotAnswerAPermissionRequest(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, a, ask := f.asking("req", "touch x")
	ctx, user := f.ctx(), ident.UserPrincipal()
	req := &state.UserMessage{Agent: a.ID, RequestID: "one", Body: "allow"}
	_, err := f.mgr.AnswerQuestion(ctx, user, req, ask.ID)
	require.ErrorIs(t, err, state.ErrConflict)
	_, err = f.mgr.SendMessage(ctx, user, req)
	require.NoError(t, err)
	assert.Contains(t, f.user(s).Text, req.Body)
	assert.Nil(t, f.permissionAsk(a.ID, "req").ClosedAt)
	require.NoError(t, f.mgr.AnswerPermission(ctx, user, ask.ID, false, "stop"))
}

func TestInboxTextDoesNotAuthoriseMergeOrResolveDiscussion(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, tk, agent := f.startedAgent("decision", nil)
	ctx, user := f.ctx(), ident.UserPrincipal()
	f.turn(s, func() { require.NoError(t, f.mgr.ReadyToMerge(ctx, agent, "")) })
	f.await(agents.EventState, toState(state.StateWaitingMerge))
	req := &state.UserMessage{Agent: agent.Agent, RequestID: "one", Body: "merge"}
	_, err := f.mgr.SendMessage(ctx, user, req)
	require.NoError(t, err)
	assert.Contains(t, f.user(s).Text, "merge")
	assert.False(t, f.mergeGranted(tk.ID))
	f.turn(s, func() {
		f.ask(agent)
		require.NoError(t, f.mgr.Discuss(ctx, agent, "Drop the column?", nil, ""))
	})
	f.await(agents.EventState, toState(state.StateWaitingUser))
	open, err := f.state.Messages.OpenAsksFrom(ctx, agent.Agent)
	require.NoError(t, err)
	require.Len(t, open, 1)
	req.RequestID = "two"
	_, err = f.mgr.AnswerQuestion(ctx, user, req, open[0].ID)
	require.NoError(t, err)
	assert.Contains(t, f.user(s).Text, "merge")
	f.turn(s, nil)
	f.await(agents.EventState, toState(state.StateDiscussion))
	assert.Equal(t, tickets.StatusDiscussion, f.ticket(tk.ID).Status)
	assert.False(t, f.mergeGranted(tk.ID))
}

func TestInboxOnlyAcceptsUserActions(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	_, agent, first, _ := f.twoQuestions()
	req := &state.UserMessage{Agent: agent.Agent, RequestID: "one", Body: "yes"}
	for _, caller := range []ident.Principal{agent, {}, {Kind: ident.User, Agent: agent.Agent}} {
		_, err := f.mgr.SendMessage(f.ctx(), caller, req)
		require.ErrorIs(t, err, agents.ErrUserOnly)
		_, err = f.mgr.AnswerQuestion(f.ctx(), caller, req, first)
		require.ErrorIs(t, err, agents.ErrUserOnly)
	}
	_, err := f.mgr.AnswerQuestion(f.ctx(), ident.UserPrincipal(), req, 0)
	require.ErrorIs(t, err, state.ErrConflict)
	assert.Zero(t, f.count(ofType(agent.Agent, agents.EventQueued)))
	assert.Equal(t, 2, f.openAsks(agent.Agent))
}

func TestInboxDisconnectDuringDelivery(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, agent, first, _ := f.twoQuestions()
	ctx, cancel := context.WithCancel(f.ctx())
	defer cancel()
	release := make(chan struct{})
	f.hooks.set(func(h *harnessHooks) {
		h.send = func(context.Context, ident.AgentID, *harness.Message) error {
			cancel()
			<-release
			return nil
		}
	})
	req := &state.UserMessage{Agent: agent.Agent, RequestID: "format", Body: "CSV"}
	var id int64
	var err error
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		id, err = f.mgr.AnswerQuestion(ctx, ident.UserPrincipal(), req, first)
	}()
	select {
	case <-returned:
		close(release)
	case <-f.ctx().Done():
		close(release)
		t.Fatal("disconnected caller still waiting for the harness")
	}
	require.NoError(t, err)
	assert.Contains(t, f.user(s).Text, "CSV")
	retry, err := f.mgr.AnswerQuestion(f.ctx(), ident.UserPrincipal(), req, first)
	require.NoError(t, err)
	assert.Equal(t, id, retry)
	assert.Equal(t, 1, f.count(ofType(agent.Agent, agents.EventQueued)))
}
