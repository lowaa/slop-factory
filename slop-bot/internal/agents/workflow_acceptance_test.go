package agents_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/briefing"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func (f *fixture) workflowEpic(title string) *tickets.Ticket {
	f.t.Helper()
	tk, err := f.tickets.Create(context.Background(), ident.UserPrincipal(), &tickets.NewTicket{
		Title: title, Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusOpen,
	})
	require.NoError(f.t, err)
	_, err = f.state.Workflow.Ensure(context.Background(), &state.Workflow{
		TicketID: tk.ID, Kind: "epic", Role: briefing.RoleLead, Stage: "lead_intake",
	})
	require.NoError(f.t, err)
	f.mgr.Kick()
	return tk
}

func (f *fixture) messageText(agent ident.AgentID) string {
	f.t.Helper()
	msgs, err := f.state.Messages.Log(context.Background(), &state.LogQuery{Party: state.AgentParty(agent), Limit: 500})
	require.NoError(f.t, err)
	out := ""
	for _, m := range msgs {
		out += m.Body + "\n"
	}
	return out
}

func TestAnEpicIsSubmittedForHumanReviewAndApprovedToDone(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	epic := f.workflowEpic("Build auth")
	f.await(agents.EventSpawned, heldFor(epic.ID))
	f.mgr.WaitStarts()
	s := f.session()
	k := f.user(s)
	assert.Contains(t, k.Text, "You are the lead for epic ticket")
	lead := f.agentFor(epic.ID)
	assert.Equal(t, state.PoolLead, lead.Pool)
	wf, err := f.state.Workflow.Get(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, "lead_working", wf.Stage, "the lead's start moves the epic to In Progress")

	// Lead submits for human review: it stays live and parked.
	f.roleTurn(s, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(lead.ID, epic.ID), "submit", "", "plan done, ready to build"))
	})
	f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == lead.ID && toState(state.StateWaitingMerge)(e) })
	wf, err = f.state.Workflow.Get(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, "in_review", wf.Stage)
	assert.Equal(t, briefing.RoleLead, wf.Role)
	still, err := f.state.Agents.LiveForTicket(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, lead.ID, still.ID, "the lead stays alive through human review")

	// Human requests changes: the lead is woken.
	require.NoError(t, f.mgr.Decide(ctx, ident.UserPrincipal(), epic.ID, "request-changes", "split the API work"))
	f.await(agents.EventDelivered, of(lead.ID))
	assert.Contains(t, f.messageText(lead.ID), "split the API work")
	wf, err = f.state.Workflow.Get(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, "changes_requested", wf.Stage)
	assert.Equal(t, briefing.RoleLead, wf.Role)

	// Lead acts and resubmits.
	r := f.user(s)
	assert.Contains(t, r.Text, "requested changes")
	f.roleTurn(s, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(lead.ID, epic.ID), "submit", "", "revised plan"))
	})
	f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == lead.ID && toState(state.StateWaitingMerge)(e) })

	// Human approves; lead is woken and closes the epic done.
	require.NoError(t, f.mgr.Decide(ctx, ident.UserPrincipal(), epic.ID, "approve", "go ahead"))
	f.await(agents.EventDelivered, of(lead.ID))
	assert.Contains(t, f.messageText(lead.ID), "approved epic")
	wf, err = f.state.Workflow.Get(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, "approved", wf.Stage)
	r = f.user(s)
	assert.Contains(t, r.Text, "approved epic")
	f.roleTurn(s, func() {
		require.NoError(t, f.mgr.Done(ctx, ident.AgentPrincipal(lead.ID, epic.ID), "epic delivered"))
	})
	f.await(agents.EventFinished, nil)
	tk, err := f.tickets.Get(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusDone, tk.Status)
	wf, err = f.state.Workflow.Get(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, "done", wf.Stage)
	assert.Equal(t, "", wf.Role)
}

func TestCommentOnATaskGoesToTheDevOwnerNotTheReviewer(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	tk := f.workflowTask("Add export")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s1 := f.session()
	f.user(s1)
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
	sReviewer := f.session()
	f.user(sReviewer)
	reviewer := f.agentFor(tk.ID)
	require.Equal(t, state.PoolReview, reviewer.Pool)

	// A human comment while the reviewer is live must revive the dev owner,
	// never go to the reviewer.
	f.do(sReviewer, fake.Command{Cmd: fake.CmdTurnStart})
	f.mgr.NoticeComment(ctx, ident.UserPrincipal(), tk.ID, "please also export JSON")
	f.do(sReviewer, fake.Command{Cmd: fake.CmdTurnEnd})
	f.await(agents.EventFinished, of(reviewer.ID))
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	revived := f.agentFor(tk.ID)
	assert.NotEqual(t, reviewer.ID, revived.ID)
	wf, err := f.state.Workflow.Get(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, briefing.RoleDev, wf.Role)
	assert.Equal(t, state.PoolDev, revived.Pool)
	assert.NotContains(t, f.messageText(reviewer.ID), "please also export JSON", "reviewer never receives the owner's comment")
	sBack := f.session()
	assert.Contains(t, f.user(sBack).Text, "please also export JSON")
}

func TestCommentOnADoneTicketRevivesItsOwner(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	epic := f.workflowEpic("Ship it")
	f.await(agents.EventSpawned, heldFor(epic.ID))
	f.mgr.WaitStarts()
	s := f.session()
	f.user(s)
	lead := f.agentFor(epic.ID)
	f.roleTurn(s, func() {
		require.NoError(t, f.mgr.Done(ctx, ident.AgentPrincipal(lead.ID, epic.ID), "done"))
	})
	f.await(agents.EventFinished, of(lead.ID))
	tk, err := f.tickets.Get(ctx, epic.ID)
	require.NoError(t, err)
	require.Equal(t, tickets.StatusDone, tk.Status)

	f.mgr.NoticeComment(ctx, ident.UserPrincipal(), epic.ID, "one small follow-up")
	f.await(agents.EventSpawned, heldFor(epic.ID))
	f.mgr.WaitStarts()
	revived := f.agentFor(epic.ID)
	assert.Equal(t, state.PoolLead, revived.Pool)
	s2 := f.session()
	assert.Contains(t, f.user(s2).Text, "one small follow-up")
	tk, err = f.tickets.Get(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusInProgress, tk.Status, "the finished ticket reopens for the revived owner")
	wf, err := f.state.Workflow.Get(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, briefing.RoleLead, wf.Role)
	assert.Equal(t, "lead_working", wf.Stage)

}

func TestHumanRequestChangesOnATaskGoesToItsDevOwner(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	tk := f.workflowTask("Add export")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s1 := f.session()
	f.user(s1)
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
	f.user(s2)
	reviewer := f.agentFor(tk.ID)
	require.Equal(t, state.PoolReview, reviewer.Pool)

	f.roleTurn(s2, func() {
		require.NoError(t, f.mgr.Decide(ctx, ident.UserPrincipal(), tk.ID, "request-changes", "cover the empty case"))
	})
	f.await(agents.EventFinished, of(reviewer.ID))
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	revived := f.agentFor(tk.ID)
	assert.Equal(t, state.PoolDev, revived.Pool)
	wf, err := f.state.Workflow.Get(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, briefing.RoleDev, wf.Role)
	assert.Equal(t, "dev_working", wf.Stage)
	s3 := f.session()
	assert.Contains(t, f.user(s3).Text, "cover the empty case")
}

func TestCommentOnAnApprovedTaskRevivesTheDevOwner(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	tk := f.workflowTask("Add export")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s1 := f.session()
	f.user(s1)
	dev := f.agentFor(tk.ID)
	f.roleTurn(s1, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(dev.ID, tk.ID), "submit", "https://example.test/pr/1", "ready"))
	})
	f.await(agents.EventFinished, of(dev.ID))
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s2 := f.session()
	f.user(s2)
	reviewer := f.agentFor(tk.ID)
	require.Equal(t, state.PoolReview, reviewer.Pool)
	f.roleTurn(s2, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(reviewer.ID, tk.ID), "approve", "", "looks good"))
	})
	f.await(agents.EventFinished, of(reviewer.ID))

	f.mgr.NoticeComment(ctx, ident.UserPrincipal(), tk.ID, "one more thing")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	revived := f.agentFor(tk.ID)
	assert.Equal(t, state.PoolDev, revived.Pool, "the revived owner is a dev, never the reviewer")
	assert.NotEqual(t, reviewer.ID, revived.ID)
	wf, err := f.state.Workflow.Get(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, briefing.RoleDev, wf.Role)
	s3 := f.session()
	assert.Contains(t, f.user(s3).Text, "one more thing")
}

func TestHumanApprovalOfATaskEndsTheReviewerAndRecordsTheDecision(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	tk := f.workflowTask("Add export")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s1 := f.session()
	f.user(s1)
	dev := f.agentFor(tk.ID)
	f.roleTurn(s1, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(dev.ID, tk.ID), "submit", "https://example.test/pr/1", "ready"))
	})
	f.await(agents.EventFinished, of(dev.ID))
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s2 := f.session()
	f.user(s2)
	reviewer := f.agentFor(tk.ID)
	require.Equal(t, state.PoolReview, reviewer.Pool)

	f.roleTurn(s2, func() {
		require.NoError(t, f.mgr.Decide(ctx, ident.UserPrincipal(), tk.ID, "approve", "ship it"))
	})
	f.await(agents.EventFinished, of(reviewer.ID))
	wf, err := f.state.Workflow.Get(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, "approved", wf.Stage)
	assert.Equal(t, "", wf.Role)
	assert.Equal(t, reviewer.ID, wf.ReviewAgent)

	_, err = f.state.Agents.LiveForTicket(ctx, tk.ID)
	assert.ErrorIs(t, err, state.ErrNotFound, "human approval ends the reviewer")
	got, err := f.tickets.Get(ctx, tk.ID)
	require.NoError(t, err)
	require.NotEmpty(t, got.Comments)
	assert.Equal(t, "ship it", got.Comments[len(got.Comments)-1].Body)
}

func TestDecideRefusesBadPrincipalWorkflowAndStage(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	tk, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "plain", Status: tickets.StatusOpen})
	require.NoError(t, err)

	assert.ErrorIs(t, f.mgr.Decide(ctx, ident.AgentPrincipal("a1", tk.ID), tk.ID, "approve", ""), agents.ErrUserOnly)
	assert.ErrorIs(t, f.mgr.Decide(ctx, ident.UserPrincipal(), tk.ID, "approve", ""), agents.ErrNoWorkflow)

	_, err = f.state.Workflow.Ensure(ctx, &state.Workflow{TicketID: tk.ID, Kind: "task", Role: briefing.RoleDev, Stage: "dev_ready"})
	require.NoError(t, err)
	assert.ErrorIs(t, f.mgr.Decide(ctx, ident.UserPrincipal(), tk.ID, "approve", ""), agents.ErrNotInReview)
	assert.ErrorIs(t, f.mgr.Decide(ctx, ident.UserPrincipal(), tk.ID, "reject", ""), agents.ErrUnknownAction)

	off := newFixture(t, "harnesses: {claude-code: {}}\n")
	assert.ErrorIs(t, off.mgr.Decide(ctx, ident.UserPrincipal(), tk.ID, "approve", ""), agents.ErrWorkflowOff)
}

func TestWorkflowDevStartAdvancesPreparingTaskToInProgress(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := f.ctx()
	tk, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{
		Title: "Agent task", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusPreparing,
	})
	require.NoError(t, err)
	_, err = f.state.Workflow.Ensure(ctx, &state.Workflow{
		TicketID: tk.ID, Kind: "task", Role: briefing.RoleDev, Stage: "dev_ready",
	})
	require.NoError(t, err)
	f.mgr.Kick()
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	assert.Equal(t, tickets.StatusInProgress, f.ticket(tk.ID).Status)
	wf, err := f.state.Workflow.Get(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, "dev_working", wf.Stage)
}

func TestBlockedWorkflowTaskDoesNotSpawnOrAdvance(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := f.ctx()
	blocker, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "blocker", Assignee: "", Repos: []string{"app"}})
	require.NoError(t, err)
	tk, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{
		Title: "Blocked task", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusPreparing,
		BlockedOn: []ident.TicketID{blocker.ID},
	})
	require.NoError(t, err)
	_, err = f.state.Workflow.Ensure(ctx, &state.Workflow{
		TicketID: tk.ID, Kind: "task", Role: briefing.RoleDev, Stage: "dev_ready",
	})
	require.NoError(t, err)
	f.mgr.Kick()
	f.mgr.WaitStarts()
	_, err = f.state.Agents.LiveForTicket(ctx, tk.ID)
	assert.ErrorIs(t, err, state.ErrNotFound, "a blocked preparing task starts no agent")
	assert.Equal(t, tickets.StatusPreparing, f.ticket(tk.ID).Status, "and holds no slot or advance")
	// Unblocking starts it and advances the ticket.
	_, err = f.tickets.RemoveBlocker(ctx, ident.UserPrincipal(), tk.ID, blocker.ID)
	require.NoError(t, err)
	f.mgr.Kick()
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	assert.Equal(t, tickets.StatusInProgress, f.ticket(tk.ID).Status)
}

func TestWorkflowRolesUseTheirConfiguredModels(t *testing.T) {
	t.Parallel()
	cfg := "harnesses: {claude-code: {}}\nagents: {move_grace: 1m}\nworkflow: {enabled: true, roles: {lead: {model: lead-model}, dev: {model: dev-model}, review: {model: review-model}}}\n"
	f := newFixture(t, cfg)
	ctx := context.Background()
	epic := f.workflowEpic("Configured models")
	f.await(agents.EventSpawned, heldFor(epic.ID))
	f.mgr.WaitStarts()
	lead := f.agentFor(epic.ID)
	assert.Equal(t, "lead-model", lead.Model)
	_ = f.session() // the lead's fake session; left idle

	tk := f.workflowTask("Dev role model")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	dev := f.agentFor(tk.ID)
	assert.Equal(t, "dev-model", dev.Model)
	s := f.session()
	_ = f.user(s)
	f.roleTurn(s, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(dev.ID, tk.ID), "submit", "https://example.test/pr/1", "ready"))
	})
	f.await(agents.EventFinished, of(dev.ID))
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	reviewer := f.agentFor(tk.ID)
	assert.Equal(t, "review-model", reviewer.Model)
}
