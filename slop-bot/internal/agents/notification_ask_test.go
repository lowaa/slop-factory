package agents_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func (f *fixture) countMessages(agent ident.AgentID, kind state.MessageKind) int {
	f.t.Helper()
	msgs, err := f.state.Messages.Log(context.Background(), &state.LogQuery{Party: state.AgentParty(agent), Limit: 500})
	require.NoError(f.t, err)
	n := 0
	for _, m := range msgs {
		if m.Kind == kind {
			n++
		}
	}
	return n
}

func TestEpicApprovalWakeOnALiveLeadDoesNotAnswerItsAsk(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := f.ctx()
	epic := f.workflowEpic("Build auth")
	f.await(agents.EventSpawned, heldFor(epic.ID))
	f.mgr.WaitStarts()
	s := f.session()
	_ = f.user(s)
	lead := f.agentFor(epic.ID)
	f.roleTurn(s, func() {
		f.ask(ident.AgentPrincipal(lead.ID, epic.ID))
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(lead.ID, epic.ID), "submit", "", "plan done"))
	})
	f.await(agents.EventState, func(e *state.Event) bool {
		return e.Agent == lead.ID && toState(state.StateWaitingUser)(e)
	})
	wf, err := f.workflow(ctx, epic.ID)
	require.NoError(t, err)
	require.Equal(t, tickets.StageInReview, wf.Stage)
	require.Equal(t, 1, f.openAsks(lead.ID))

	require.NoError(t, f.mgr.Decide(ctx, ident.UserPrincipal(), epic.ID, "approve", "go ahead", f.reviewed(ctx, epic.ID)))
	assert.Equal(t, 1, f.openAsks(lead.ID), "the approval wake does not answer the lead's question")
	assert.Zero(t, f.countMessages(lead.ID, state.KindAnswer), "no answer message is recorded for the wake")
	assert.Contains(t, f.messageText(lead.ID), "approved epic")

	f.tell(lead.ID, "use the new schema")
	assert.Equal(t, 0, f.openAsks(lead.ID), "a genuine user tell answers it")
	assert.Equal(t, 1, f.countMessages(lead.ID, state.KindAnswer))
}

func TestApprovingAChildDoesNotAnswerItsLeadsAsk(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	epic := f.workflowEpic("E")
	f.await(agents.EventSpawned, heldFor(epic.ID))
	f.mgr.WaitStarts()
	s := f.session()
	f.user(s)
	lead := f.agentFor(epic.ID)
	f.roleTurn(s, func() {
		_, err := f.mgr.Ask(ctx, ident.AgentPrincipal(lead.ID, epic.ID), "drop the old table?", nil, "")
		require.NoError(t, err)
	})
	require.Equal(t, 1, f.openAsks(lead.ID))
	child, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "child"})
	require.NoError(t, err)
	_, err = f.tickets.Claim(ctx, ident.UserPrincipal(), child.ID, &tickets.Machine{ID: machine})
	require.NoError(t, err)
	f.importWorkflow(ctx, &tickets.Workflow{Ticket: child.ID, Stage: tickets.StageInReview, Parent: epic.ID, Epic: epic.ID,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: lead.ID, PRs: []tickets.PullRequest{{ID: "pr", Head: "h"}}}})
	require.NoError(t, f.mgr.Decide(ctx, ident.UserPrincipal(), child.ID, "approve", "", map[string]string{"pr": "h"}))
	require.Contains(t, f.messageText(lead.ID), "approved", "the lead was told")
	assert.Equal(t, 1, f.openAsks(lead.ID), "the child's approval does not answer the lead's question")
}

func TestEpicRequestChangesOnALiveLeadDoesNotAnswerItsAsk(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := f.ctx()
	epic := f.workflowEpic("Build auth")
	f.await(agents.EventSpawned, heldFor(epic.ID))
	f.mgr.WaitStarts()
	s := f.session()
	_ = f.user(s)
	lead := f.agentFor(epic.ID)
	f.roleTurn(s, func() {
		f.ask(ident.AgentPrincipal(lead.ID, epic.ID))
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(lead.ID, epic.ID), "submit", "", "plan done"))
	})
	f.await(agents.EventState, func(e *state.Event) bool {
		return e.Agent == lead.ID && toState(state.StateWaitingUser)(e)
	})
	require.Equal(t, 1, f.openAsks(lead.ID))

	require.NoError(t, f.mgr.Decide(ctx, ident.UserPrincipal(), epic.ID, "request-changes", "split the API work", f.reviewed(ctx, epic.ID)))
	assert.Equal(t, 1, f.openAsks(lead.ID), "the request-changes hand-over does not answer the lead's question")
	assert.Zero(t, f.countMessages(lead.ID, state.KindAnswer))
	assert.Contains(t, f.messageText(lead.ID), "split the API work")

	f.tell(lead.ID, "keep the old API")
	assert.Equal(t, 0, f.openAsks(lead.ID), "a genuine user tell answers it")
	assert.Equal(t, 1, f.countMessages(lead.ID, state.KindAnswer))
}

func TestReviewerToDevHandoffDoesNotAnswerTheReviewersAsk(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := f.ctx()
	tk := f.workflowTask("Add export")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s1 := f.session()
	_ = f.user(s1)
	dev := f.agentFor(tk.ID)
	inProgress := tickets.StatusInProgress
	f.roleTurn(s1, func() {
		_, err := f.tickets.Update(ctx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Status: &inProgress})
		require.NoError(t, err)
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(dev.ID, tk.ID), "submit", "https://example.test/pr/1", "ready"))
	})
	f.await(agents.EventFinished, of(dev.ID))
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s2 := f.session()
	_ = f.user(s2)
	reviewer := f.agentFor(tk.ID)
	f.roleTurn(s2, func() { f.ask(ident.AgentPrincipal(reviewer.ID, tk.ID)) })
	f.await(agents.EventState, func(e *state.Event) bool {
		return e.Agent == reviewer.ID && toState(state.StateWaitingUser)(e)
	})
	require.Equal(t, 1, f.openAsks(reviewer.ID))

	require.NoError(t, f.mgr.Decide(ctx, ident.UserPrincipal(), tk.ID, "request-changes", "fix the tests", f.reviewed(ctx, tk.ID)))
	f.await(agents.EventFinished, of(reviewer.ID))
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	dev2 := f.agentFor(tk.ID)
	require.NotEqual(t, reviewer.ID, dev2.ID)
	s3 := f.session()
	assert.Contains(t, f.user(s3).Text, "fix the tests")
	assert.Zero(t, f.countMessages(reviewer.ID, state.KindAnswer), "the hand-over records no answer for the reviewer")
	assert.Zero(t, f.countMessages(dev2.ID, state.KindAnswer), "and none for its successor")
	require.Equal(t, 1, f.openAsks(dev2.ID), "the reviewer's ask is carried over still open")

	closed, err := f.state.Messages.ClosedByEnd(ctx, reviewer.ID)
	require.NoError(t, err)
	require.Len(t, closed, 1)
	assert.Zero(t, closed[0].AnswerID, "the reviewer's ask closed unanswered by its end, not by the hand-over")

	f.tell(dev2.ID, "keep the old format")
	assert.Equal(t, 0, f.openAsks(dev2.ID), "a genuine user tell answers it")
	assert.Equal(t, 1, f.countMessages(dev2.ID, state.KindAnswer))
}

func TestATicketChangeNoticeDoesNotAnswerButAUserCommentDoes(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	f.warnsOfNothing()
	ctx := f.ctx()
	tk := f.workflowTask("Add export")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s := f.session()
	_ = f.user(s)
	dev := f.agentFor(tk.ID)
	f.roleTurn(s, func() { f.ask(ident.AgentPrincipal(dev.ID, tk.ID)) })
	f.await(agents.EventState, toState(state.StateWaitingUser))
	require.Equal(t, 1, f.openAsks(dev.ID))

	f.mgr.NoticeChange(ctx, ident.UserPrincipal(), tk.ID, "title changed")
	assert.Equal(t, 1, f.openAsks(dev.ID), "a ticket change notice does not answer the question")
	assert.Zero(t, f.countMessages(dev.ID, state.KindAnswer))
	assert.Contains(t, f.messageText(dev.ID), "title changed")

	f.mgr.NoticeComment(ctx, ident.UserPrincipal(), tk.ID, "use the new schema")
	assert.Equal(t, 0, f.openAsks(dev.ID), "a genuine user comment answers it")
	assert.Equal(t, 1, f.countMessages(dev.ID, state.KindAnswer))
}

func TestTicketNoticeOutsideWorkflowLeavesAnOpenAskOpen(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	ctx := context.Background()
	s, tk, principal := f.startedAgent("Add export", nil)
	f.turn(s, func() { f.ask(principal) })
	f.await(agents.EventState, toState(state.StateWaitingUser))
	require.Equal(t, 1, f.openAsks(principal.Agent))

	f.mgr.NoticeChange(ctx, ident.UserPrincipal(), tk.ID, "title changed")
	assert.Equal(t, 1, f.openAsks(principal.Agent), "a change notice does not answer the question")
	assert.Zero(t, f.countMessages(principal.Agent, state.KindAnswer))
	assert.Contains(t, f.messageText(principal.Agent), "title changed")

	f.tell(principal.Agent, "use the new schema")
	assert.Equal(t, 0, f.openAsks(principal.Agent), "a genuine user tell answers it")
	assert.Equal(t, 1, f.countMessages(principal.Agent, state.KindAnswer))
}
