package agents_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestAnEndedEpicLeadIsWokenOnceWhenAChildIsApproved(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	epic := f.workflowEpic("Epic with lead")
	f.await(agents.EventSpawned, heldFor(epic.ID))
	f.mgr.WaitStarts()
	sLead := f.session()
	f.user(sLead)
	lead := f.agentFor(epic.ID)
	child, err := f.tickets.Create(ctx, ident.AgentPrincipal(lead.ID, epic.ID), &tickets.NewTicket{
		Title: "Login form", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusPreparing,
	})
	require.NoError(t, err)
	f.importWorkflow(ctx, &tickets.Workflow{
		Ticket: child.ID, Stage: tickets.StageDevReady, Parent: epic.ID, Epic: epic.ID,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: lead.ID},
	})
	f.mgr.Kick()
	f.await(agents.EventSpawned, heldFor(child.ID))
	f.mgr.WaitStarts()
	sDev := f.session()
	f.user(sDev)
	dev := f.agentFor(child.ID)
	f.roleTurn(sDev, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(dev.ID, child.ID), "submit", "https://example.test/pr/7", "ready"))
	})
	f.await(agents.EventFinished, of(dev.ID))
	f.await(agents.EventSpawned, heldFor(child.ID))
	f.mgr.WaitStarts()
	sRev := f.session()
	f.user(sRev)
	reviewer := f.agentFor(child.ID)
	// Prevent the scheduler from restarting the lead on its own; the child's
	// approval is what wakes it.
	f.cordon()
	require.NoError(t, f.mgr.EndAgentForTest(ctx, lead.ID, "its session ended"))
	f.await(agents.EventFinished, of(lead.ID))
	f.roleTurn(sRev, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(reviewer.ID, child.ID), "approve", "", "looks good"))
	})
	spawned := f.await(agents.EventSpawned, heldFor(epic.ID))
	f.mgr.WaitStarts()
	newLead := spawned.Agent
	require.NotEqual(t, lead.ID, newLead)
	require.Eventually(t, func() bool {
		return strings.Contains(f.messageText(newLead), "approved and ready to merge")
	}, 2*time.Second, 10*time.Millisecond)
	assert.Equal(t, 1, strings.Count(f.messageText(newLead), "approved and ready to merge"))
	f.uncordon()
}

func TestANoticeForDevWhileReviewerIsLiveHandsOffAndStopsReviewer(t *testing.T) {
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
	// Move stage to changes_requested without a message, leaving reviewer live.
	_, err := f.flowChange(ctx, tk.ID, tickets.WorkflowRequestChanges{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}},
		Reason:            "fix it",
	}, nil)
	require.NoError(t, err)

	f.roleTurn(s2, func() {
		f.mgr.NoticeComment(ctx, ident.UserPrincipal(), tk.ID, "please fix the tests")
	})
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	revived := f.agentFor(tk.ID)
	assert.Equal(t, state.PoolDev, revived.Pool)
	assert.NotEqual(t, reviewer.ID, revived.ID)
	require.Eventually(t, func() bool {
		old, err := f.state.Agents.Get(ctx, reviewer.ID)
		return err == nil && old.EndedAt != nil
	}, 2*time.Second, 10*time.Millisecond)
	s3 := f.session()
	require.Eventually(t, func() bool {
		return strings.Contains(f.user(s3).Text, "please fix the tests")
	}, 2*time.Second, 10*time.Millisecond)
}

func TestAHandoverForDevGoesToTheLiveDevAndStopsReviewer(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	// A dev is live on its own ticket.
	other := f.workflowTask("Other task")
	f.await(agents.EventSpawned, heldFor(other.ID))
	f.mgr.WaitStarts()
	sOther := f.session()
	f.user(sOther)
	dev := f.agentFor(other.ID)
	// A reviewer is live on this ticket, whose recorded dev is that live dev.
	tk, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{
		Title: "Add export", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusPreparing,
	})
	require.NoError(t, err)
	f.importWorkflow(ctx, &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageInReview,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: dev.ID},
	})
	f.mgr.Kick()
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s2 := f.session()
	f.user(s2)
	reviewer := f.agentFor(tk.ID)
	_, err = f.flowChange(ctx, tk.ID, tickets.WorkflowRequestChanges{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}},
		Reason:            "fix it",
	}, nil)
	require.NoError(t, err)
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	require.Equal(t, dev.ID, wf.Ctx.Dev)
	f.roleTurn(s2, func() {
		require.NoError(t, f.mgr.DeliverWorkflowMessage(ctx, wf, tickets.WorkflowMessage{
			Kind: tickets.WorkflowMessageKindHandover, Stage: tickets.StageChangesRequested, Body: "fix the review",
		}))
	})
	require.Eventually(t, func() bool {
		return strings.Contains(f.user(sOther).Text, "fix the review")
	}, 2*time.Second, 10*time.Millisecond)
	require.Eventually(t, func() bool {
		old, err := f.state.Agents.Get(ctx, reviewer.ID)
		return err == nil && old.EndedAt != nil
	}, 2*time.Second, 10*time.Millisecond, "the other role's agent is stopped")
}

func TestAnEpicAlreadyDoneLeavesItsClosingCommentOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	epic := f.workflowEpic("Epic")
	f.await(agents.EventSpawned, heldFor(epic.ID))
	f.mgr.WaitStarts()
	s := f.session()
	f.user(s)
	lead := f.agentFor(epic.ID)
	f.roleTurn(s, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(lead.ID, epic.ID), "submit", "", "plan"))
	})
	f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == lead.ID && toState(state.StateWaitingMerge)(e) })
	require.NoError(t, f.mgr.Decide(ctx, ident.UserPrincipal(), epic.ID, "approve", "go ahead", f.reviewed(ctx, epic.ID)))
	f.await(agents.EventDelivered, of(lead.ID))
	f.roleTurn(s, func() {
		require.NoError(t, f.mgr.Done(ctx, ident.AgentPrincipal(lead.ID, epic.ID), "epic delivered"))
	})
	f.await(agents.EventFinished, of(lead.ID))
	done, err := f.workflow(ctx, epic.ID)
	require.NoError(t, err)
	require.Equal(t, tickets.StageDone, done.Stage)
	tk, err := f.tickets.Get(ctx, epic.ID)
	require.NoError(t, err)
	count := func() int {
		tk, err := f.tickets.Get(ctx, epic.ID)
		require.NoError(t, err)
		n := 0
		for _, c := range tk.Comments {
			if strings.Contains(c.Body, "epic delivered") {
				n++
			}
		}
		return n
	}
	require.Equal(t, 1, count())
	require.NoError(t, f.mgr.AdvanceToWithCommentForTest(ctx, ident.AgentPrincipal(lead.ID, epic.ID), epic.ID, tickets.StatusDone, "epic delivered"))
	again, err := f.workflow(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, done.Stage, again.Stage)
	after, err := f.tickets.Get(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, tk.Status, after.Status)
	assert.Equal(t, 1, count(), "the closing comment is left once")
}

func TestAWaitingLeadRecordsItsNoteAndParks(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	epic := f.workflowEpic("Epic")
	f.await(agents.EventSpawned, heldFor(epic.ID))
	f.mgr.WaitStarts()
	s := f.session()
	f.user(s)
	lead := f.agentFor(epic.ID)
	f.roleTurn(s, func() {
		require.NoError(t, f.mgr.Wait(ctx, ident.AgentPrincipal(lead.ID, epic.ID), "waiting for the child PR"))
	})
	f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == lead.ID && toState(state.StateWaitingMerge)(e) })
	a, err := f.state.Agents.Get(ctx, lead.ID)
	require.NoError(t, err)
	assert.Equal(t, "waiting for the child PR", a.ProgressNote)
}

func TestATaskApprovalFallsBackToTheLeadSessionRecord(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	epic := f.workflowEpic("Epic")
	f.await(agents.EventSpawned, heldFor(epic.ID))
	f.mgr.WaitStarts()
	sLead := f.session()
	f.user(sLead)
	lead := f.agentFor(epic.ID)
	child, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{
		Title: "Follow up", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusPreparing,
	})
	require.NoError(t, err)
	wf := &tickets.Workflow{Ticket: child.ID, Stage: tickets.StageApproved, Parent: epic.ID, Epic: epic.ID,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}}
	f.importWorkflow(ctx, wf)
	require.NoError(t, f.state.WorkflowSessions.Add(ctx, lead.ID, child.ID, "lead"))
	require.NoError(t, f.mgr.DeliverWorkflowMessage(ctx, wf, tickets.WorkflowMessage{
		Kind: tickets.WorkflowMessageKindHandover, Stage: tickets.StageApproved, Body: "approved, no lead recorded",
	}))
	require.Eventually(t, func() bool {
		return strings.Contains(f.messageText(lead.ID), "approved, no lead recorded")
	}, 2*time.Second, 10*time.Millisecond)
	orphan, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{
		Title: "Orphan", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusPreparing,
	})
	require.NoError(t, err)
	owf := &tickets.Workflow{Ticket: orphan.ID, Stage: tickets.StageApproved, Parent: epic.ID, Epic: epic.ID,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}}
	f.importWorkflow(ctx, owf)
	require.NoError(t, f.mgr.DeliverWorkflowMessage(ctx, owf, tickets.WorkflowMessage{
		Kind: tickets.WorkflowMessageKindHandover, Stage: tickets.StageApproved, Body: "no owner at all",
	}))
}

func TestAPRClosedNoticeGoesToAnOwnerOnAnotherTicket(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	other := f.workflowTask("Other")
	f.await(agents.EventSpawned, heldFor(other.ID))
	f.mgr.WaitStarts()
	sOther := f.session()
	f.user(sOther)
	dev := f.agentFor(other.ID)
	tk, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{
		Title: "Owner on another ticket", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusPreparing,
	})
	require.NoError(t, err)
	wf := &tickets.Workflow{Ticket: tk.ID, Stage: tickets.StageChangesRequested,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: dev.ID}}
	f.importWorkflow(ctx, wf)
	require.NoError(t, f.mgr.DeliverWorkflowMessage(ctx, wf, tickets.WorkflowMessage{
		Kind: tickets.WorkflowMessageKindHandover, Event: tickets.WorkflowEventPRClosed,
		Stage: tickets.StageChangesRequested, Body: "PR closed on the other ticket",
	}))
	require.Eventually(t, func() bool {
		return strings.Contains(f.messageText(dev.ID), "PR closed on the other ticket")
	}, 2*time.Second, 10*time.Millisecond)
}

func TestANoticeForDevHandsOffFromAnUntrackedLiveReviewer(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	tk := f.workflowTask("Untracked reviewer")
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
	f.roleTurn(s2, func() {})
	// Stop the scheduler replacing the reviewer while we model an untracked
	// live record of the other role, as after another host's takeover.
	f.cordon()
	defer f.uncordon()
	require.NoError(t, f.mgr.EndAgentForTest(ctx, reviewer.ID, "left the host"))
	f.await(agents.EventFinished, of(reviewer.ID))
	_, err := f.state.Agents.Create(ctx, &state.NewAgent{
		ID: "ghost", Ticket: tk.ID, Harness: "claude-code", Driver: "rpc", Pool: state.PoolReview,
		State: state.StateIdle, Reason: "test untracked", TokenHash: strings.Repeat("a", 64),
	})
	require.NoError(t, err)
	_, err = f.flowChange(ctx, tk.ID, tickets.WorkflowRequestChanges{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}},
		Reason:            "fix it",
	}, nil)
	require.NoError(t, err)
	f.mgr.NoticeComment(ctx, ident.UserPrincipal(), tk.ID, "go back to dev")
	require.Eventually(t, func() bool {
		pending, err := f.state.Messages.Pending(ctx, state.AgentParty("ghost"))
		return err == nil && len(pending) == 1 && strings.Contains(pending[0].Body, "go back to dev")
	}, 2*time.Second, 10*time.Millisecond)
}

func TestPRClosedEffectsOnEpicAndUnknownRole(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	epic := f.workflowEpic("Epic")
	f.await(agents.EventSpawned, heldFor(epic.ID))
	f.mgr.WaitStarts()
	sLead := f.session()
	f.user(sLead)
	wf, err := f.workflow(ctx, epic.ID)
	require.NoError(t, err)
	require.NoError(t, f.mgr.WorkflowEffect(ctx, epic.ID, tickets.WorkflowPRClosed{PR: "7"}, wf, tickets.EffectTellOwnerPRClosed, nil))
	plain, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{
		Title: "Plain", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusPreparing,
	})
	require.NoError(t, err)
	require.NoError(t, f.mgr.WorkflowEffect(ctx, plain.ID, tickets.WorkflowPRClosed{PR: "8"}, nil, tickets.EffectTellOwnerPRClosed, nil))
	require.NoError(t, f.mgr.WorkflowEffect(ctx, "999", tickets.WorkflowPRClosed{PR: "9"}, wf, tickets.EffectTellOwnerPRClosed, nil))
}

func TestAdvanceWorkflowInProgressAndUserDone(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	epic := f.workflowEpic("Epic")
	f.await(agents.EventSpawned, heldFor(epic.ID))
	f.mgr.WaitStarts()
	s := f.session()
	f.user(s)
	lead := f.agentFor(epic.ID)
	require.NoError(t, f.mgr.AdvanceTo(ctx, ident.AgentPrincipal(lead.ID, epic.ID), epic.ID, tickets.StatusInProgress))
	require.NoError(t, f.mgr.AdvanceToWithCommentForTest(ctx, ident.UserPrincipal(), epic.ID, tickets.StatusDone, "closed by the user"))
	wf, err := f.workflow(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDone, wf.Stage)
	tk, err := f.tickets.Get(ctx, epic.ID)
	require.NoError(t, err)
	require.Equal(t, tickets.StatusDone, tk.Status)
	require.NoError(t, f.mgr.AdvanceTo(ctx, ident.AgentPrincipal(lead.ID, epic.ID), epic.ID, tickets.StatusOpen))
}

func TestApprovingANoPRTaskWithoutALeadClosesIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	tk, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{
		Title: "No PR change", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusPreparing,
	})
	require.NoError(t, err)
	f.importWorkflow(ctx, &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageInReview,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, NoPR: true},
	})
	f.mgr.Kick()
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s := f.session()
	f.user(s)
	rev := f.agentFor(tk.ID)
	f.roleTurn(s, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(rev.ID, tk.ID), "approve", "", "fine"))
	})
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDone, wf.Stage)
}

func TestWorkflowDoneIsHeldWhileTheEpicIsInDiscussion(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	epic := f.workflowEpic("Epic")
	f.await(agents.EventSpawned, heldFor(epic.ID))
	f.mgr.WaitStarts()
	s := f.session()
	f.user(s)
	lead := f.agentFor(epic.ID)
	f.roleTurn(s, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(lead.ID, epic.ID), "submit", "", "plan"))
	})
	f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == lead.ID && toState(state.StateWaitingMerge)(e) })
	require.NoError(t, f.mgr.Decide(ctx, ident.UserPrincipal(), epic.ID, "approve", "go ahead", f.reviewed(ctx, epic.ID)))
	f.await(agents.EventDelivered, of(lead.ID))
	f.roleTurn(s, func() {
		require.NoError(t, f.mgr.Discuss(ctx, ident.AgentPrincipal(lead.ID, epic.ID), "Ship now?", []string{"yes", "no"}, "yes"))
	})
	err := f.mgr.AdvanceToWithCommentForTest(ctx, ident.AgentPrincipal(lead.ID, epic.ID), epic.ID, tickets.StatusDone, "epic delivered")
	require.Error(t, err)
	tk, err := f.tickets.Get(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusDiscussion, tk.Status)
}

func TestResolveDiscussionWithoutLiveAgent(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	s, tk, agent := f.startedAgent("t", nil)
	f.turn(s, func() { require.NoError(t, f.mgr.Discuss(f.ctx(), agent, "Drop the column?", nil, "")) })
	f.await(agents.EventState, toState(state.StateDiscussion))
	assert.ErrorIs(t, f.mgr.ResolveCurrentDiscussion(f.ctx(), ident.UserPrincipal(), tk.ID, "", "keep it"), state.ErrConflict)
	require.NoError(t, f.mgr.EndAgentForTest(f.ctx(), agent.Agent, "gone"))
	f.await(agents.EventFinished, of(agent.Agent))
	require.NoError(t, f.mgr.ResolveCurrentDiscussion(f.ctx(), ident.UserPrincipal(), tk.ID, f.ticket(tk.ID).Version, "keep it"))
	got := f.ticket(tk.ID)
	assert.Equal(t, tickets.StatusOpen, got.Status)
}

func TestUserRequestChangesOnAnEpicWithoutLead(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	epic, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{
		Title: "Epic", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusPreparing,
	})
	require.NoError(t, err)
	f.importWorkflow(ctx, &tickets.Workflow{Ticket: epic.ID, Stage: tickets.StageInReview,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}})
	require.NoError(t, f.mgr.Decide(ctx, ident.UserPrincipal(), epic.ID, "request-changes", "redo the plan", nil))
	wf, err := f.workflow(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageChangesRequested, wf.Stage)
}
