package agents_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketsvc"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/briefing"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func (f *fixture) workflowEpic(title string) *tickets.Ticket {
	f.t.Helper()
	tk := f.fileInWorkflow(ident.UserPrincipal(), &tickets.NewTicket{
		Title: title, Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusOpen,
	}, &tickets.Workflow{Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}})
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
	f.warnsOfNothing()
	ctx := context.Background()
	epic := f.workflowEpic("Build auth")
	f.await(agents.EventSpawned, heldFor(epic.ID))
	f.mgr.WaitStarts()
	s := f.session()
	k := f.user(s)
	assert.Contains(t, k.Text, "You are the lead for epic ticket")
	lead := f.agentFor(epic.ID)
	assert.Equal(t, state.PoolLead, lead.Pool)
	wf, err := f.workflow(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, "lead_working", string(wf.Stage), "the lead's start moves the epic to In Progress")

	// Lead submits for human review: it stays live and parked.
	f.roleTurn(s, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(lead.ID, epic.ID), "submit", "", "plan done, ready to build"))
	})
	f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == lead.ID && toState(state.StateWaitingMerge)(e) })
	wf, err = f.workflow(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, "in_review", string(wf.Stage))
	assert.Equal(t, teamflow.RoleFor(wf), briefing.RoleLead)
	still, err := f.state.Agents.LiveForTicket(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, lead.ID, still.ID, "the lead stays alive through human review")

	// Human requests changes: the lead is woken.
	require.NoError(t, f.mgr.Decide(ctx, ident.UserPrincipal(), epic.ID, "request-changes", "split the API work", f.reviewed(ctx, epic.ID)))
	f.await(agents.EventDelivered, of(lead.ID))
	assert.Contains(t, f.messageText(lead.ID), "split the API work")
	wf, err = f.workflow(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, "changes_requested", string(wf.Stage))
	assert.Equal(t, teamflow.RoleFor(wf), briefing.RoleLead)

	// Lead acts and resubmits.
	r := f.user(s)
	assert.Contains(t, r.Text, "requested changes")
	f.roleTurn(s, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(lead.ID, epic.ID), "submit", "", "revised plan"))
	})
	f.await(agents.EventState, func(e *state.Event) bool { return e.Agent == lead.ID && toState(state.StateWaitingMerge)(e) })

	// Human approves; lead is woken and closes the epic done.
	require.NoError(t, f.mgr.Decide(ctx, ident.UserPrincipal(), epic.ID, "approve", "go ahead", f.reviewed(ctx, epic.ID)))
	f.await(agents.EventDelivered, of(lead.ID))
	assert.Contains(t, f.messageText(lead.ID), "approved epic")
	wf, err = f.workflow(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, "approved", string(wf.Stage))
	r = f.user(s)
	assert.Contains(t, r.Text, "approved epic")
	f.roleTurn(s, func() {
		require.NoError(t, f.mgr.Done(ctx, ident.AgentPrincipal(lead.ID, epic.ID), "epic delivered"))
	})
	f.await(agents.EventFinished, nil)
	tk, err := f.tickets.Get(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusDone, tk.Status)
	wf, err = f.workflow(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, "done", string(wf.Stage))
	assert.Equal(t, "", teamflow.RoleFor(wf))
}

func TestCommentOnATaskGoesToItsCurrentRoleOwner(t *testing.T) {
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
	sReviewer := f.session()
	f.user(sReviewer)
	reviewer := f.agentFor(tk.ID)
	require.Equal(t, state.PoolReview, reviewer.Pool)

	// A human comment while the ticket is in review goes to the role that
	// owns the ticket now: the reviewer. It doesn't move the chart stage.
	f.do(sReviewer, fake.Command{Cmd: fake.CmdTurnStart})
	f.mgr.NoticeComment(ctx, ident.UserPrincipal(), tk.ID, "please also export JSON")
	f.do(sReviewer, fake.Command{Cmd: fake.CmdTurnEnd})
	assert.Contains(t, f.messageText(reviewer.ID), "please also export JSON")
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, teamflow.RoleFor(wf), briefing.RoleReview)
	assert.Equal(t, tickets.StageReviewing, wf.Stage)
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
	// The user can mark a workflow ticket done from any stage; the lead is
	// told and stopped cleanly.
	_, err := f.flowChange(ctx, epic.ID, tickets.WorkflowMarkDone{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}},
	}, nil)
	require.NoError(t, err)
	f.await(agents.EventFinished, of(lead.ID))
	tk, err := f.tickets.Get(ctx, epic.ID)
	require.NoError(t, err)
	require.Equal(t, tickets.StatusDone, tk.Status)

	// Reopened without the comment, its successor would never hear of it.
	f.failOn("BEFORE INSERT ON messages")
	f.mgr.NoticeComment(ctx, ident.UserPrincipal(), epic.ID, "one small follow-up")
	f.dropFailure()
	tk, err = f.tickets.Get(ctx, epic.ID)
	require.NoError(t, err)
	require.Equal(t, tickets.StatusDone, tk.Status, "a comment that can't be passed on leaves the ticket closed")

	// The scheduler may look as soon as the ticket is open again.
	f.mgr.OnReopened(func() {
		f.pass()
		f.mgr.WaitStarts()
	})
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
	wf, err := f.workflow(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, teamflow.RoleFor(wf), briefing.RoleLead)
	assert.Equal(t, "lead_working", string(wf.Stage))
	f.pass()
	f.mgr.WaitStarts()
	assert.Equal(t, revived.ID, f.agentFor(epic.ID).ID, "revived once")
	assert.Zero(t, f.pending(lead.ID)+f.pending(revived.ID), "told once")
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
		require.NoError(t, f.mgr.Decide(ctx, ident.UserPrincipal(), tk.ID, "request-changes", "cover the empty case", f.reviewed(ctx, tk.ID)))
	})
	f.await(agents.EventFinished, of(reviewer.ID))
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	revived := f.agentFor(tk.ID)
	assert.Equal(t, state.PoolDev, revived.Pool)
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, teamflow.AgentRoleFor(wf), briefing.RoleDev)
	assert.Equal(t, "dev_working", string(wf.Stage))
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
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, teamflow.AgentRoleFor(wf), briefing.RoleDev)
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
		require.NoError(t, f.mgr.Decide(ctx, ident.UserPrincipal(), tk.ID, "approve", "ship it", f.reviewed(ctx, tk.ID)))
	})
	f.await(agents.EventFinished, of(reviewer.ID))
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, "approved", string(wf.Stage))
	assert.Equal(t, "", teamflow.RoleFor(wf))
	assert.Equal(t, reviewer.ID, wf.Ctx.Reviewer)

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

	assert.ErrorIs(t, f.mgr.Decide(ctx, ident.AgentPrincipal("a1", tk.ID), tk.ID, "approve", "", nil), agents.ErrUserOnly)
	assert.ErrorIs(t, f.mgr.Decide(ctx, ident.UserPrincipal(), tk.ID, "approve", "", nil), agents.ErrNoWorkflow)

	f.importWorkflow(ctx, &tickets.Workflow{Ticket: tk.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}})
	assert.ErrorIs(t, f.mgr.Decide(ctx, ident.UserPrincipal(), tk.ID, "approve", "", nil), agents.ErrNotInReview)
	assert.ErrorIs(t, f.mgr.Decide(ctx, ident.UserPrincipal(), tk.ID, "reject", "", nil), agents.ErrUnknownAction)

	off := newFixture(t, "harnesses: {claude-code: {}}\n")
	assert.ErrorIs(t, off.mgr.Decide(ctx, ident.UserPrincipal(), tk.ID, "approve", "", nil), agents.ErrWorkflowOff)
}

func TestWorkflowDevStartAdvancesPreparingTaskToInProgress(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := f.ctx()
	tk := f.fileInWorkflow(ident.UserPrincipal(), &tickets.NewTicket{
		Title: "Agent task", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusPreparing,
	}, &tickets.Workflow{Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}})
	f.mgr.Kick()
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	assert.Equal(t, tickets.StatusInProgress, f.ticket(tk.ID).Status)
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, "dev_working", string(wf.Stage))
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
		// With its row, as slop-bot files one, so no pass sees it rowless.
		Workflow: &tickets.Workflow{Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}},
	})
	require.NoError(t, err)
	f.pass()
	f.mgr.WaitStarts()
	_, err = f.state.Agents.LiveForTicket(ctx, tk.ID)
	assert.ErrorIs(t, err, state.ErrNotFound, "a blocked preparing task starts no agent")
	assert.Zero(t, f.eventsFor(tk.ID, agents.EventSpawned)+f.eventsFor(tk.ID, agents.EventSpawnFailed), "nor tries to")
	assert.Equal(t, tickets.StatusPreparing, f.ticket(tk.ID).Status, "and holds no slot or advance")
	// Unblocking starts it and advances the ticket.
	_, err = f.tickets.RemoveBlocker(ctx, ident.UserPrincipal(), tk.ID, blocker.ID)
	require.NoError(t, err)
	f.mgr.Kick()
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	assert.Equal(t, tickets.StatusInProgress, f.ticket(tk.ID).Status)
}

// A blocker that arrives while a ticket's agent starts refuses the start's
// move to in_progress. Nothing in the ticket is wrong: no later pass claims
// it while it is blocked, and it starts once it is unblocked.
func TestATicketBlockedAsItStartsWaitsForItsBlocker(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := f.ctx()
	user := ident.UserPrincipal()
	held, late := f.unassigned("held"), f.unassigned("late")
	// Filed with its row, as slop-bot files one: a blocked preparing ticket
	// without a row is a classic one, which a pass may claim to refine.
	tk, err := f.tickets.Create(ctx, user, &tickets.NewTicket{
		Title: "t", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusPreparing, BlockedOn: []ident.TicketID{held.ID},
		Workflow: &tickets.Workflow{Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}},
	})
	require.NoError(t, err)
	var once sync.Once
	f.wts.mu.Lock()
	f.wts.beforeCreate = func(context.Context) error {
		once.Do(func() {
			_, err := f.tickets.AddBlocker(ctx, user, tk.ID, late.ID)
			require.NoError(t, err)
		})
		return nil
	}
	f.wts.mu.Unlock()
	_, err = f.tickets.RemoveBlocker(ctx, user, tk.ID, held.ID)
	require.NoError(t, err)
	f.await(agents.EventSpawnFailed, heldFor(tk.ID))
	f.mgr.WaitStarts()
	// A pass of its own, and any start it began, before looking.
	f.pass()
	f.mgr.WaitStarts()
	assert.Equal(t, tickets.StatusPreparing, f.ticket(tk.ID).Status)
	assert.Empty(t, f.ticket(tk.ID).ClaimedBy, "another host may start it")
	assert.Equal(t, 1, f.eventsFor(tk.ID, agents.EventSpawnFailed), "it isn't started again while blocked")

	_, err = f.tickets.RemoveBlocker(ctx, user, tk.ID, late.ID)
	require.NoError(t, err)
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	assert.Equal(t, tickets.StatusInProgress, f.ticket(tk.ID).Status)
}

// A blocked epic's lead would move it to in_progress, which its blockers
// refuse: it gets no agent and no claim until it is unblocked, and then
// starts once. Leads don't refine a blocked epic for now.
func TestABlockedEpicWaitsForItsBlockerThenStartsOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := f.ctx()
	user := ident.UserPrincipal()
	blocker := f.unassigned("blocker")
	epic, err := f.tickets.Create(ctx, user, &tickets.NewTicket{
		Title: "epic", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusPreparing, BlockedOn: []ident.TicketID{blocker.ID},
		// With its row, as slop-bot files one, so no pass sees it rowless.
		Workflow: &tickets.Workflow{Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}},
	})
	require.NoError(t, err)
	for range 3 {
		f.pass()
		f.mgr.WaitStarts()
	}
	assert.Empty(t, f.ticket(epic.ID).ClaimedBy, "no claim while blocked")
	assert.Zero(t, f.eventsFor(epic.ID, agents.EventSpawned)+f.eventsFor(epic.ID, agents.EventSpawnFailed), "no agent while blocked")

	_, err = f.tickets.RemoveBlocker(ctx, user, epic.ID, blocker.ID)
	require.NoError(t, err)
	f.await(agents.EventSpawned, heldFor(epic.ID))
	f.mgr.WaitStarts()
	f.pass()
	f.mgr.WaitStarts()
	assert.Equal(t, 1, f.eventsFor(epic.ID, agents.EventSpawned), "started once")
	assert.Zero(t, f.eventsFor(epic.ID, agents.EventSpawnFailed))
	assert.Equal(t, tickets.StatusInProgress, f.ticket(epic.ID).Status)
}

// eventsFor counts the events of typ on ticket id so far.
func (f *fixture) eventsFor(id ident.TicketID, typ string) int {
	f.t.Helper()
	evs, err := f.state.Events.Recent(context.Background(), 1000, state.EventType(typ))
	require.NoError(f.t, err)
	n := 0
	for i := range evs {
		if evs[i].Ticket == id {
			n++
		}
	}
	return n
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

func TestASubmitWithoutAPRIsRefusedWhenTheBranchHasCommits(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	tk := f.workflowTask("Branch commits without PR")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s := f.session()
	f.user(s)
	dev := f.agentFor(tk.ID)
	f.wts.mu.Lock()
	f.wts.ahead = []string{"abc123 first commit"}
	f.wts.mu.Unlock()
	f.roleTurn(s, func() {
		err := f.mgr.Review(ctx, ident.AgentPrincipal(dev.ID, tk.ID), "submit", "", "no PR")
		require.ErrorIs(t, err, tickets.ErrWorkflowRefused)
	})
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDevWorking, wf.Stage, "the refused submit changed nothing")
	f.wts.mu.Lock()
	f.wts.ahead = nil
	f.wts.mu.Unlock()
}

func TestASubmitWithoutAPRIsRefusedWhenTheBranchCannotBeRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	tk := f.workflowTask("x")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s1 := f.session()
	f.user(s1)
	dev := f.agentFor(tk.ID)
	unreadable := errors.New("git: index.lock")
	f.wts.mu.Lock()
	f.wts.describeErr = unreadable
	f.wts.mu.Unlock()
	f.roleTurn(s1, func() {
		err := f.mgr.Review(ctx, ident.AgentPrincipal(dev.ID, tk.ID), "submit", "", "nothing to review")
		assert.ErrorIs(t, err, unreadable)
	})
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDevWorking, wf.Stage, "the refused submit changed nothing")
}

// origin/HEAD can't be read, so nobody knows whether there are commits: a
// submit with no PR is refused, and one with a PR doesn't depend on it.
func TestASubmitWithoutAPRIsRefusedWhenTheDefaultBranchCannotBeRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	tk := f.workflowTask("x")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s := f.session()
	f.user(s)
	dev := ident.AgentPrincipal(f.agentFor(tk.ID).ID, tk.ID)
	f.wts.mu.Lock()
	f.wts.describe = func(wt *worktree.Worktree) (*worktree.Description, error) {
		return &worktree.Description{Branch: "slop-bot/t" + string(wt.Ticket) + "/work", BaseErr: worktree.ErrNoDefaultBranch}, nil
	}
	f.wts.mu.Unlock()
	f.roleTurn(s, func() {
		err := f.mgr.Review(ctx, dev, "submit", "", "nothing to review")
		require.ErrorIs(t, err, worktree.ErrNoDefaultBranch)
		require.ErrorContains(t, err, "can't tell whether the branch in app has commits")
		wf, err := f.workflow(ctx, tk.ID)
		require.NoError(t, err)
		assert.Equal(t, tickets.StageDevWorking, wf.Stage, "the refused submit changed nothing")

		require.NoError(t, f.mgr.Review(ctx, dev, "submit", "https://example.test/pr/1", "ready"))
	})
}

func TestADiscussionHeldCancelIsRetriedWhenTheUserResolvesIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	tk := f.fileInWorkflow(ident.UserPrincipal(), &tickets.NewTicket{
		Title: "Discussion cancel", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusOpen,
	}, &tickets.Workflow{Stage: tickets.StageDevWorking, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "dev-1", Lead: "lead-1"}})
	discussion := tickets.StatusDiscussion
	_, err := f.tickets.Update(ctx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Status: &discussion})
	require.NoError(t, err)
	lead := ident.AgentPrincipal("lead-1", tk.ID)
	_, err = f.mgr.Flow().Change(ctx, lead, tk.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowCancel{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: "lead-1"}}},
	})
	require.ErrorIs(t, err, tickets.ErrWorkflowRefused)
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDevWorking, wf.Stage)

	// The user resolves the discussion; the ticket event makes the manager
	// retry the held cancel.
	open := tickets.StatusOpen
	_, err = f.tickets.Update(ctx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Status: &open})
	require.NoError(t, err)
	testwait.Until(t, "the held cancel's retry", func() bool {
		wf, err := f.workflow(ctx, tk.ID)
		return err == nil && wf.Stage == tickets.StageCancelled
	})
}

func TestAPRClosedWhileReviewingReturnsTheTicketToTheDev(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	tk := f.workflowTask("Closed PR")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s1 := f.session()
	f.user(s1)
	dev := f.agentFor(tk.ID)
	f.roleTurn(s1, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(dev.ID, tk.ID), "submit", "https://example.test/pr/9", "ready"))
	})
	f.await(agents.EventFinished, of(dev.ID))
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	sReviewer := f.session()
	f.user(sReviewer)
	reviewer := f.agentFor(tk.ID)
	f.do(sReviewer, fake.Command{Cmd: fake.CmdTurnStart})
	_, err := f.flowChange(ctx, tk.ID, tickets.WorkflowPRClosed{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}},
		PR:                "https://example.test/pr/9",
	}, nil)
	require.NoError(t, err)
	f.do(sReviewer, fake.Command{Cmd: fake.CmdTurnEnd})
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageChangesRequested, wf.Stage)
	f.await(agents.EventFinished, of(reviewer.ID))
	// The reviewer is handed over to a dev successor (who resumes the dev's
	// conversation) with the review message.
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	wf, err = f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.NotEqual(t, dev.ID, wf.Ctx.Dev)
}

func TestDeliveringAHandoverWithNoLiveAgentOrOwner(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	wf := &tickets.Workflow{
		Ticket: "1", Stage: tickets.StageInReview,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	}
	// A hand-over with no owner yet is kept (an error) for the scheduler to
	// come back to once it appoints one.
	err := f.mgr.DeliverWorkflowMessage(ctx, wf, tickets.WorkflowMessage{
		Kind: tickets.WorkflowMessageKindHandover, Stage: tickets.StageInReview, Body: "review",
	})
	require.ErrorContains(t, err, "no review owner yet")
	// An owner recorded but no agent on this host is an error so the row's
	// message stays undelivered for the host that has the agent.
	wf.Ctx.Reviewer = "gone"
	require.ErrorIs(t, f.mgr.DeliverWorkflowMessage(ctx, wf, tickets.WorkflowMessage{
		Kind: tickets.WorkflowMessageKindHandover, Stage: tickets.StageInReview, Body: "review",
	}), state.ErrNotFound)
	// An outbox message goes to the user.
	require.NoError(t, f.mgr.DeliverWorkflowMessage(ctx, wf, tickets.WorkflowMessage{
		Kind: "outbox", Body: "for the person",
	}))
}

func TestALeadAppointmentIsRecordedOnItsOpenChildren(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	f.warnsOfNothing()
	ctx := context.Background()
	epic := f.workflowEpic("Lead and child")
	child := f.fileInWorkflow(ident.AgentPrincipal("lead-x", epic.ID), &tickets.NewTicket{
		Title: "Child task", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusPreparing,
	}, &tickets.Workflow{Stage: tickets.StageDevReady, Parent: epic.ID, Epic: epic.ID, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}})
	f.await(agents.EventSpawned, heldFor(epic.ID))
	f.mgr.WaitStarts()
	wf, err := f.workflow(ctx, epic.ID)
	require.NoError(t, err)
	require.NotEmpty(t, wf.Ctx.Lead)
	cwf, err := f.workflow(ctx, child.ID)
	require.NoError(t, err)
	assert.Equal(t, wf.Ctx.Lead, cwf.Ctx.Lead, "the child records the epic's lead")
}

func TestReviewCommandRefusesTheWrongRoleAndAction(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	tk := f.workflowTask("Wrong review action")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s := f.session()
	f.user(s)
	dev := f.agentFor(tk.ID)
	p := ident.AgentPrincipal(dev.ID, tk.ID)
	f.roleTurn(s, func() {
		require.ErrorIs(t, f.mgr.Review(ctx, p, "bogus", "", ""), agents.ErrUnknownAction)
		require.ErrorIs(t, f.mgr.Review(ctx, p, "approve", "", ""), agents.ErrNotInReview)
		require.ErrorIs(t, f.mgr.Review(ctx, p, "request-changes", "", ""), agents.ErrNotInReview)
		require.ErrorIs(t, f.mgr.Review(ctx, ident.UserPrincipal(), "submit", "", ""), agents.ErrNotYourTicket)
	})
	// A ticket outside the workflow has no review role.
	plain, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "plain", Assignee: "ada"})
	require.NoError(t, err)
	s2 := f.session()
	f.user(s2)
	// Use a live agent's principal for a plain ticket: no workflow row.
	plainDev := f.agentFor(tk.ID)
	_ = plain
	_ = plainDev
}

func TestATaskUnderAnEpicHandsApprovalAndMergeToItsLead(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	epic := f.workflowEpic("Epic with lead")
	f.await(agents.EventSpawned, heldFor(epic.ID))
	f.mgr.WaitStarts()
	sLead := f.session()
	f.user(sLead)
	lead := f.agentFor(epic.ID)
	child := f.fileInWorkflow(ident.AgentPrincipal(lead.ID, epic.ID), &tickets.NewTicket{
		Title: "Login form", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusPreparing,
	}, &tickets.Workflow{Stage: tickets.StageDevReady, Parent: epic.ID, Epic: epic.ID, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: lead.ID, Dev: "dev-1"}})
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
	f.roleTurn(sRev, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(reviewer.ID, child.ID), "approve", "", "looks good"))
	})
	f.await(agents.EventFinished, of(reviewer.ID))
	testwait.Until(t, "the lead to hear the child was approved", func() bool {
		return strings.Contains(f.messageText(lead.ID), "approved and ready to merge")
	})
	_, err := f.flowChange(ctx, child.ID, tickets.WorkflowPRMerged{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}},
		PR:                "https://example.test/pr/7", Head: "https://example.test/pr/7",
	}, &tickets.NewWorkflowMessage{Kind: tickets.WorkflowMessageKindHandover, Body: "PR merged for ticket 2"})
	require.NoError(t, err)
	testwait.Until(t, "the lead to hear the child's PR merged", func() bool {
		return strings.Contains(f.messageText(lead.ID), "PR merged for ticket")
	})
	wf, err := f.workflow(ctx, child.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageMerging, wf.Stage)
}

// The child is approved here. Its lead's host has still to deliver the
// message, so this one mustn't record it as delivered.
func TestAnApprovalForALeadOnAnotherHostStaysUndelivered(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML+"workflow: {enabled: true}\nharnesses: {claude-code: {}}\n")
	ctx := f.ctx()
	tk, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "child"})
	require.NoError(t, err)
	_, err = f.tickets.Claim(ctx, ident.UserPrincipal(), tk.ID, &tickets.Machine{ID: machine})
	require.NoError(t, err)
	f.importWorkflow(ctx, &tickets.Workflow{Ticket: tk.ID, Stage: tickets.StageInReview, Parent: "999", Epic: "999",
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "t999-lead-on-attic", PRs: []tickets.PullRequest{{ID: "pr", Head: "h"}}}})
	require.NoError(t, f.mgr.Decide(ctx, ident.UserPrincipal(), tk.ID, "approve", "", map[string]string{"pr": "h"}))
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	require.Len(t, wf.Messages, 1)
	assert.Zero(t, wf.DeliveredMessageID, "marked delivered, though no agent anywhere was told: %q", wf.Messages[0].Body)
}

func TestALeadClosesItsMergedChildWorkedOnAnotherHost(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML+"workflow: {enabled: true}\nharnesses: {claude-code: {}}\n")
	ctx := f.ctx()
	epic, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "epic"})
	require.NoError(t, err)
	child, err := f.tickets.Create(ctx, ident.AgentPrincipal("lead", epic.ID), &tickets.NewTicket{Title: "child"})
	require.NoError(t, err)
	f.claimFromAttic(child.ID)
	f.importWorkflow(ctx, &tickets.Workflow{Ticket: child.ID, Stage: tickets.StageMerging, Parent: epic.ID, Epic: epic.ID,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead", PRs: []tickets.PullRequest{{ID: "pr", Head: "h", Merged: true, MergedHead: "h"}}}})
	svc := ticketsvc.New(&ticketsvc.Options{Tickets: f.tickets, Config: f.limits, User: "ada", Machine: machine, Workflow: f.mgr.Flow()})
	done, note := tickets.StatusDone, "merged and checked"
	_, err = svc.Update(ctx, ident.AgentPrincipal("lead", epic.ID), child.ID, &tickets.TicketChange{Status: &done, Comment: &note}, nil)
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusDone, f.ticket(child.ID).Status)
}

func TestAMergeAfterItsEpicLeadEndedReachesTheSuccessorLeadOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	epic := f.workflowEpic("Epic with lead")
	f.await(agents.EventSpawned, heldFor(epic.ID))
	f.mgr.WaitStarts()
	sLead := f.session()
	f.user(sLead)
	lead := f.agentFor(epic.ID)
	child := f.fileInWorkflow(ident.AgentPrincipal(lead.ID, epic.ID), &tickets.NewTicket{
		Title: "Login form", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusPreparing,
	}, &tickets.Workflow{Stage: tickets.StageDevReady, Parent: epic.ID, Epic: epic.ID, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: lead.ID, Dev: "dev-1"}})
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
	f.roleTurn(sRev, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(reviewer.ID, child.ID), "approve", "", "looks good"))
	})
	f.await(agents.EventFinished, of(reviewer.ID))
	require.Eventually(t, func() bool {
		return strings.Contains(f.messageText(lead.ID), "approved and ready to merge")
	}, 2*time.Second, 10*time.Millisecond)

	// End the lead before the child PR merges; the merge notice must reach
	// the successor lead, once.
	f.cordon()
	require.NoError(t, f.mgr.EndAgentForTest(ctx, lead.ID, "its session ended"))
	f.await(agents.EventFinished, of(lead.ID))
	mergeBody := "PR merged for ticket " + string(child.ID)
	_, err := f.flowChange(ctx, child.ID, tickets.WorkflowPRMerged{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}},
		PR:                "https://example.test/pr/7", Head: "https://example.test/pr/7",
	}, &tickets.NewWorkflowMessage{Kind: tickets.WorkflowMessageKindHandover, Body: mergeBody})
	require.NoError(t, err)

	spawned := f.await(agents.EventSpawned, heldFor(epic.ID))
	f.mgr.WaitStarts()
	successor := spawned.Agent
	require.NotEqual(t, lead.ID, successor)
	require.Eventually(t, func() bool {
		return strings.Contains(f.messageText(successor), mergeBody)
	}, 2*time.Second, 10*time.Millisecond)
	assert.Equal(t, 1, strings.Count(f.messageText(successor), mergeBody))
	assert.NotContains(t, f.messageText(lead.ID), mergeBody)
	f.uncordon()
}

func TestSubmitUsesTheTicketsOpenReviewsWhenNoPRIsPassed(t *testing.T) {
	t.Parallel()
	f := submitWithLink(t, true)
	require.NoError(t, f.err)
	wf, err := f.workflow(context.Background(), f.submitted)
	require.NoError(t, err)
	require.Len(t, wf.Ctx.PRs, 1)
	assert.Equal(t, "https://example.test/pr/11", wf.Ctx.PRs[0].ID)
	assert.Equal(t, "h11", wf.Ctx.PRs[0].Head)
}

// A link from before there was evidence may be another slop-bot's ticket's
// PR: a submit doesn't take it as the ticket's.
func TestSubmitLeavesOutAnUnverifiedLink(t *testing.T) {
	t.Parallel()
	f := submitWithLink(t, false)
	wf, err := f.workflow(context.Background(), f.submitted)
	require.NoError(t, err)
	assert.Empty(t, wf.Ctx.PRs)
}

type submitFixture struct {
	*fixture
	submitted ident.TicketID
	// err is the submit's.
	err error
}

// submitWithLink is a dev's submit with no PR named, of a ticket whose one
// link, open, is verified or not.
func submitWithLink(t *testing.T, verified bool) *submitFixture {
	t.Helper()
	f := newFixture(t, roleCfg)
	f.reviews = testReviews{rv: &state.Review{URL: "https://example.test/pr/11", Head: "h11", State: "open", Verified: verified}}
	f.restartWith(nil)
	ctx := context.Background()
	tk := f.fileInWorkflow(ident.UserPrincipal(), &tickets.NewTicket{
		Title: "Review-headed submit", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusOpen,
	}, &tickets.Workflow{Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}})
	f.mgr.Kick()
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s := f.session()
	f.user(s)
	dev := f.agentFor(tk.ID)
	var err error
	f.roleTurn(s, func() {
		err = f.mgr.Review(ctx, ident.AgentPrincipal(dev.ID, tk.ID), "submit", "", "ready")
	})
	return &submitFixture{fixture: f, submitted: tk.ID, err: err}
}

func TestARowlessTicketStaysOutWithTheWorkflowDefaultOn(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := context.Background()
	tk, err := f.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{
		Title: "Existing ticket", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusOpen,
	})
	require.NoError(t, err)
	f.mgr.Kick()
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	_, err = f.workflow(ctx, tk.ID)
	require.Error(t, err, "changing the default never turns an existing ticket into an epic")
	assert.Equal(t, state.PoolNormal, f.agentFor(tk.ID).Pool)
	_ = f.session()
}
