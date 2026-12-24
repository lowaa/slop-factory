package conformance

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/api"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var workflowTests = []test{
	{"workflow: task climbs the chart writing a message with each stage", workflowTaskChart},
	{"workflow: epic refuses with open children and records their ids", workflowEpicOpenChildren},
	{"workflow: refusals say why and change nothing", workflowRefusals},
	{"workflow: ensure is idempotent and accepts every stage", workflowEnsure},
	{"workflow: ticket status follows the stage and Update refuses terminal moves", workflowTicketStatus},
	{"workflow: ticket status matrix and discussion guard", workflowStatusMatrix},
	{"workflow: every lead row runs through ChangeWorkflow on a child", workflowLeadRows},
	{"workflow: discussion refuses non-user finishing", workflowDiscussionGuard},
	{"workflow: progress is recorded by the claim holder, repeats harmlessly and survives reopening", workflowProgress},
	{"workflow: reviewer replacement state persists across host reads", workflowReviewReplacement},
	{"workflow: create files the ticket and its row in one call", workflowCreateAtomic},
}

func (f *fixture) claimedAgent(ticketID ident.TicketID, agent string) ident.Principal {
	f.t.Helper()
	f.reach(ticketID, tickets.StatusInProgress)
	f.claimed(ticketID)
	return ident.AgentPrincipal(ident.AgentID(agent), ticketID)
}

func (f *fixture) ensureWorkflow(ticketID ident.TicketID, w *tickets.Workflow) *tickets.Workflow {
	f.t.Helper()
	w.Ticket = ticketID
	got, err := f.sys.EnsureWorkflow(f.ctx, user, w)
	require.NoError(f.t, err)
	return got
}

func (f *fixture) importWorkflow(ticketID ident.TicketID, w *tickets.Workflow) *tickets.Workflow {
	f.t.Helper()
	w.Ticket = ticketID
	got, err := f.sys.ImportWorkflow(f.ctx, user, w)
	require.NoError(f.t, err)
	return got
}

func (f *fixture) change(ticketID ident.TicketID, by ident.Principal, ev tickets.WorkflowEvent, msg string) (*tickets.WorkflowResult, error) {
	f.t.Helper()
	ch := &tickets.WorkflowChange{Event: ev}
	if msg != "" {
		ch.Message = &tickets.NewWorkflowMessage{Kind: tickets.WorkflowMessageKindHandover, Body: msg}
	}
	return f.sys.ChangeWorkflow(f.ctx, by, ticketID, ch)
}

func (f *fixture) mustChange(ticketID ident.TicketID, by ident.Principal, ev tickets.WorkflowEvent, msg string) *tickets.WorkflowResult {
	f.t.Helper()
	res, err := f.change(ticketID, by, ev, msg)
	require.NoError(f.t, err)
	if msg != "" {
		require.NotEmpty(f.t, res.Workflow.Messages)
		last := res.Workflow.Messages[len(res.Workflow.Messages)-1]
		assert.Equal(f.t, msg, last.Body)
		assert.Equal(f.t, res.Workflow.Stage, last.Stage)
		assert.Equal(f.t, ev.Kind(), last.Event)
	}
	return res
}

func agentEvent(base tickets.WorkflowEventBase, agent string) tickets.WorkflowEventBase {
	base.Who = tickets.Actor{Kind: tickets.ActorAgent, Agent: ident.AgentID(agent)}
	return base
}

func systemEvent(base tickets.WorkflowEventBase) tickets.WorkflowEventBase {
	base.Who = tickets.Actor{Kind: tickets.ActorSystem}
	return base
}

func userEvent(base tickets.WorkflowEventBase) tickets.WorkflowEventBase {
	base.Who = tickets.Actor{Kind: tickets.ActorUser}
	return base
}

func newWorkflowFixture(t *testing.T, nb NewBackend) *fixture {
	f := newFixture(t, nb)
	if _, err := f.sys.GetWorkflow(f.ctx, missing); errors.Is(err, api.ErrUnsupported) {
		t.Skip("backend predates workflow calls")
	}
	return f
}

func workflowTaskChart(t *testing.T, nb NewBackend) {
	f := newWorkflowFixture(t, nb)
	tk := f.ticket("workflow task")
	f.claimedAgent(tk.ID, "lead")

	_, err := f.sys.GetWorkflow(f.ctx, tk.ID)
	require.ErrorIs(t, err, tickets.ErrNotFound)

	w := f.ensureWorkflow(tk.ID, &tickets.Workflow{
		Stage: tickets.StageDevReady,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead", Dev: "dev", Reviewer: "rev",
			Workers: []ident.AgentID{"dev"}, PRs: []tickets.PullRequest{{ID: "ignored", Head: "x"}}},
	})
	require.Equal(t, tickets.StageDevReady, w.Stage)
	require.Equal(t, ident.AgentID("lead"), w.Ctx.Lead)
	require.Empty(t, w.Ctx.Dev, "creation records only the lead and links")
	require.Empty(t, w.Ctx.Reviewer)
	require.Empty(t, w.Ctx.Workers)
	require.Empty(t, w.Ctx.PRs)

	again, err := f.sys.EnsureWorkflow(f.ctx, user, &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageDevReady,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "someone else"},
	})
	require.NoError(t, err)
	require.Equal(t, w.Ticket, again.Ticket)
	require.Equal(t, ident.AgentID("lead"), again.Ctx.Lead, "ensure never overwrites")

	// The scheduler appoints the dev, who starts, submits a PR; the reviewer
	// starts, approves, the PR merges and the lead closes the task. Every step
	// writes its hand-over.
	res := f.mustChange(tk.ID, user,
		tickets.WorkflowAppoint{WorkflowEventBase: systemEvent(tickets.WorkflowEventBase{}), Role: tickets.RoleDev, Agent: "dev"}, "")
	assert.Equal(t, tickets.StageDevReady, res.Workflow.Stage)
	assert.Equal(t, ident.AgentID("dev"), res.Workflow.Ctx.Dev)

	res = f.mustChange(tk.ID, ident.AgentPrincipal("dev", tk.ID),
		tickets.WorkflowStartWork{WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "dev")}, "dev starts")
	assert.Equal(t, tickets.StageDevWorking, res.Workflow.Stage)

	res = f.mustChange(tk.ID, ident.AgentPrincipal("dev", tk.ID),
		tickets.WorkflowSubmit{WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "dev"),
			PRs: []tickets.PullRequest{{ID: "pr1", Head: "h1"}}}, "dev submits")
	assert.Equal(t, tickets.StageInReview, res.Workflow.Stage)
	require.Len(t, res.Workflow.Ctx.PRs, 1)
	assert.Equal(t, "pr1", res.Workflow.Ctx.PRs[0].ID)

	res = f.mustChange(tk.ID, user,
		tickets.WorkflowAppoint{WorkflowEventBase: systemEvent(tickets.WorkflowEventBase{}), Role: tickets.RoleReviewer, Agent: "rev"}, "appoint reviewer")
	assert.Equal(t, tickets.StageInReview, res.Workflow.Stage)
	assert.Equal(t, ident.AgentID("rev"), res.Workflow.Ctx.Reviewer)

	res = f.mustChange(tk.ID, ident.AgentPrincipal("rev", tk.ID),
		tickets.WorkflowReviewerStart{WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "rev")}, "ev reviews")
	assert.Equal(t, tickets.StageReviewing, res.Workflow.Stage)

	res = f.mustChange(tk.ID, ident.AgentPrincipal("rev", tk.ID),
		tickets.WorkflowApprove{WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "rev"),
			Reviewed: map[string]string{"pr1": "h1"}}, "rev approves")
	assert.Equal(t, tickets.StageApproved, res.Workflow.Stage)
	assert.Equal(t, "h1", res.Workflow.Ctx.Approved["pr1"])

	res = f.mustChange(tk.ID, user,
		tickets.WorkflowPRMerged{WorkflowEventBase: systemEvent(tickets.WorkflowEventBase{}), PR: "pr1", Head: "h1"}, "pr merged")
	assert.Equal(t, tickets.StageMerging, res.Workflow.Stage)
	require.Len(t, res.Workflow.Ctx.PRs, 1)
	assert.True(t, res.Workflow.Ctx.PRs[0].Merged)

	res = f.mustChange(tk.ID, ident.AgentPrincipal("lead", tk.ID),
		tickets.WorkflowMarkDone{WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "lead")}, "task done")
	assert.Equal(t, tickets.StageDone, res.Workflow.Stage)
	assert.Contains(t, res.Effects, tickets.EffectStopLiveAgents)

	// Reopen is a user action and starts a new round.
	res = f.mustChange(tk.ID, user, tickets.WorkflowReopen{WorkflowEventBase: userEvent(tickets.WorkflowEventBase{})}, "reopen")
	assert.Equal(t, tickets.StageDevReady, res.Workflow.Stage)
	assert.True(t, res.Workflow.Ctx.EverStarted)
	assert.Nil(t, res.Workflow.Ctx.Approved)
	assert.Empty(t, res.Workflow.Ctx.PRs)

	got, err := f.sys.GetWorkflow(f.ctx, tk.ID)
	require.NoError(t, err)
	assert.Len(t, got.Messages, 8)
}

func workflowEpicOpenChildren(t *testing.T, nb NewBackend) {
	f := newWorkflowFixture(t, nb)
	epic := f.ticket("workflow epic")
	lead := f.claimedAgent(epic.ID, "lead")
	f.ensureWorkflow(epic.ID, &tickets.Workflow{
		Stage: tickets.StageLeadIntake,
		Ctx:   tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead", OpenChildren: []ident.TicketID{"bogus"}},
	})
	got, err := f.sys.GetWorkflow(f.ctx, epic.ID)
	require.NoError(t, err)
	assert.Empty(t, got.Ctx.OpenChildren, "a stale persisted list is never trusted")

	f.mustChange(epic.ID, lead, tickets.WorkflowStartWork{WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "lead")}, "lead starts")
	f.mustChange(epic.ID, lead, tickets.WorkflowSubmit{WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "lead"),
		PRs: []tickets.PullRequest{{ID: "epr", Head: "eh"}}}, "lead submits")
	f.mustChange(epic.ID, user, tickets.WorkflowApprove{WorkflowEventBase: userEvent(tickets.WorkflowEventBase{})}, "user approves")

	child := f.create(lead, &tickets.NewTicket{Title: "child task"})
	got, err = f.sys.GetWorkflow(f.ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, []ident.TicketID{child.ID}, got.Ctx.OpenChildren)

	_, err = f.change(epic.ID, lead,
		tickets.WorkflowMarkDone{WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "lead")}, "done")
	require.ErrorIs(t, err, tickets.ErrWorkflowRefused)
	assert.Contains(t, err.Error(), "open children")
	assert.Contains(t, err.Error(), string(child.ID))

	_, err = f.change(epic.ID, user, tickets.WorkflowCancel{WorkflowEventBase: userEvent(tickets.WorkflowEventBase{})}, "cancel")
	require.ErrorIs(t, err, tickets.ErrWorkflowRefused)
	assert.Contains(t, err.Error(), string(child.ID))
	assert.Contains(t, err.Error(), "WithChildren")

	// A cancelled child is no longer open, and the stale row left behind by
	// the refusal is not what decides it.
	f.reach(child.ID, tickets.StatusCancelled)
	got, err = f.sys.GetWorkflow(f.ctx, epic.ID)
	require.NoError(t, err)
	assert.Empty(t, got.Ctx.OpenChildren)
	res := f.mustChange(epic.ID, lead,
		tickets.WorkflowMarkDone{WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "lead")}, "epic done")
	assert.Equal(t, tickets.StageDone, res.Workflow.Stage)
	assert.Contains(t, res.Effects, tickets.EffectStopLiveAgents)

	// Cancel with WithChildren emits the child-cancel effect.
	f.mustChange(epic.ID, user, tickets.WorkflowReopen{WorkflowEventBase: userEvent(tickets.WorkflowEventBase{})}, "reopen epic")
	f.create(lead, &tickets.NewTicket{Title: "second child"})
	res = f.mustChange(epic.ID, user,
		tickets.WorkflowCancel{WorkflowEventBase: userEvent(tickets.WorkflowEventBase{}), WithChildren: true}, "cancel epic")
	assert.Equal(t, tickets.StageCancelled, res.Workflow.Stage)
	assert.Contains(t, res.Effects, tickets.EffectCancelChildren)
}

func workflowRefusals(t *testing.T, nb NewBackend) {
	f := newWorkflowFixture(t, nb)
	tk := f.ticket("refusal task")
	f.claimedAgent(tk.ID, "dev")
	f.importWorkflow(tk.ID, &tickets.Workflow{
		Stage: tickets.StageDevReady,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead", Dev: "dev", Reviewer: "rev",
			Workers: []ident.AgentID{"dev", "rev"}},
	})
	before, err := f.sys.GetWorkflow(f.ctx, tk.ID)
	require.NoError(t, err)

	// Wrong dev.
	_, err = f.change(tk.ID, ident.AgentPrincipal("lead", tk.ID),
		tickets.WorkflowStartWork{WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "lead")}, "wrong")
	require.ErrorIs(t, err, tickets.ErrWorkflowRefused)
	refusal := err.Error()
	assert.Contains(t, refusal, "dev_ready")
	assert.Contains(t, refusal, "start_work")
	assert.Contains(t, refusal, "lead")
	assert.Contains(t, refusal, "not the recorded dev")

	after, err := f.sys.GetWorkflow(f.ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, before.Stage, after.Stage)
	assert.Empty(t, after.Messages, "a refused change writes no message")

	// A reviewer in Workers is refused, naming the reason.
	f.mustChange(tk.ID, ident.AgentPrincipal("dev", tk.ID),
		tickets.WorkflowStartWork{WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "dev")}, "start")
	f.mustChange(tk.ID, ident.AgentPrincipal("dev", tk.ID),
		tickets.WorkflowSubmit{WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "dev"),
			PRs: []tickets.PullRequest{{ID: "pr1", Head: "h1"}}}, "submit")
	_, err = f.change(tk.ID, ident.AgentPrincipal("rev", tk.ID),
		tickets.WorkflowReviewerStart{WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "rev")}, "start review")
	require.ErrorIs(t, err, tickets.ErrWorkflowRefused)
	assert.Contains(t, err.Error(), "Workers")
	assert.Contains(t, err.Error(), "rev")

	// A moved or unapproved PR is refused with that reason.
	_, err = f.change(tk.ID, user,
		tickets.WorkflowApprove{WorkflowEventBase: userEvent(tickets.WorkflowEventBase{}),
			Reviewed: map[string]string{"pr1": "old"}}, "approve")
	require.ErrorIs(t, err, tickets.ErrWorkflowRefused)
	assert.Contains(t, err.Error(), "PR moved")
	assert.Contains(t, err.Error(), "not approved")

	// A user may not report an agent's event; an agent may not reopen or claim user/system.
	_, err = f.change(tk.ID, user,
		tickets.WorkflowReopen{WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "dev")}, "user as dev")
	require.ErrorIs(t, err, tickets.ErrInvalidPrincipal)
	_, err = f.change(tk.ID, ident.AgentPrincipal("dev", tk.ID),
		tickets.WorkflowApprove{WorkflowEventBase: userEvent(tickets.WorkflowEventBase{}), Reviewed: map[string]string{"pr1": "h1"}}, "dev as user")
	require.ErrorIs(t, err, tickets.ErrInvalidPrincipal)
	_, err = f.change(tk.ID, ident.AgentPrincipal("dev", tk.ID),
		tickets.WorkflowPRMerged{WorkflowEventBase: systemEvent(tickets.WorkflowEventBase{}), PR: "pr1", Head: "h1"}, "dev as system")
	require.ErrorIs(t, err, tickets.ErrInvalidPrincipal)
	_, err = f.change(tk.ID, ident.AgentPrincipal("dev", tk.ID),
		tickets.WorkflowReopen{WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "dev")}, "reopen")
	require.ErrorIs(t, err, tickets.ErrWorkflowRefused)
	assert.Contains(t, err.Error(), "only the user")
}

func workflowEnsure(t *testing.T, nb NewBackend) {
	f := newWorkflowFixture(t, nb)
	epic := f.ticket("epic initial")
	w := ensureCreation(t, f, epic)
	ensureImports(t, f, w)
	ensurePermissions(t, f)
	ensureValidation(t, f)
}

func ensureCreation(t *testing.T, f *fixture, epic *tickets.Ticket) *tickets.Workflow {
	w := f.ensureWorkflow(epic.ID, &tickets.Workflow{
		Stage: tickets.StageLeadIntake,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead", Dev: "ignored",
			Reviewer: "ignored", Workers: []ident.AgentID{"ignored"}, PRs: []tickets.PullRequest{{ID: "ignored"}},
			Approved: map[string]string{"x": "y"}, EverStarted: true, NoPR: true, MergedWithoutReview: true},
	})
	assert.Equal(t, tickets.StageLeadIntake, w.Stage)
	assert.Equal(t, ident.AgentID("lead"), w.Ctx.Lead)
	assert.Empty(t, w.Ctx.Dev)
	assert.Empty(t, w.Ctx.Reviewer)
	assert.Empty(t, w.Ctx.Workers)
	assert.Empty(t, w.Ctx.PRs)
	assert.Nil(t, w.Ctx.Approved)
	assert.False(t, w.Ctx.EverStarted)
	assert.False(t, w.Ctx.NoPR)
	assert.False(t, w.Ctx.MergedWithoutReview)
	again, err := f.sys.EnsureWorkflow(f.ctx, user, &tickets.Workflow{
		Ticket: epic.ID, Stage: tickets.StageLeadIntake,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "someone else"},
	})
	require.NoError(t, err)
	assert.Equal(t, tickets.StageLeadIntake, again.Stage)
	assert.Equal(t, ident.AgentID("lead"), again.Ctx.Lead, "ensure never overwrites")

	task := f.ticket("task initial")
	w = f.ensureWorkflow(task.ID, &tickets.Workflow{
		Stage: tickets.StageDevReady,
		Ctx:   tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead"},
	})
	assert.Equal(t, tickets.StageDevReady, w.Stage)
	assert.Empty(t, w.Ctx.Dev)
	_, err = f.sys.EnsureWorkflow(f.ctx, user, &tickets.Workflow{
		Ticket: task.ID, Stage: tickets.StageApproved,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead"},
	})
	require.ErrorIs(t, err, tickets.ErrInvalid)
	assert.Contains(t, err.Error(), "ImportWorkflow")
	return w
}

func ensureImports(t *testing.T, f *fixture, _ *tickets.Workflow) {
	epicStages := []tickets.Stage{
		tickets.StageLeadIntake, tickets.StageLeadWorking, tickets.StageInReview, tickets.StageChangesRequested,
		tickets.StageApproved, tickets.StageDone, tickets.StageCancelled,
	}
	for _, stage := range epicStages {
		tk := f.ticket("import epic " + string(stage))
		imported := f.importWorkflow(tk.ID, &tickets.Workflow{
			Stage: stage, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead"},
		})
		assert.Equal(t, stage, imported.Stage)
		again, err := f.sys.EnsureWorkflow(f.ctx, user, &tickets.Workflow{
			Ticket: tk.ID, Stage: tickets.StageLeadIntake,
			Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "someone else"},
		})
		require.NoError(t, err)
		assert.Equal(t, stage, again.Stage, "ensure never overwrites an imported row")
		assert.Equal(t, ident.AgentID("lead"), again.Ctx.Lead)
	}
	taskStages := []tickets.Stage{
		tickets.StageDevReady, tickets.StageDevWorking, tickets.StageInReview, tickets.StageReviewing,
		tickets.StageChangesRequested, tickets.StageApproved, tickets.StageMerging, tickets.StageDone,
		tickets.StageCancelled,
	}
	for _, stage := range taskStages {
		tk := f.ticket("import task " + string(stage))
		imported := f.importWorkflow(tk.ID, &tickets.Workflow{
			Stage: stage, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "dev"},
		})
		assert.Equal(t, stage, imported.Stage)
	}
}

func ensurePermissions(t *testing.T, f *fixture) {
	ownTicket := f.ticket("agent own")
	other := f.ticket("agent other")
	dev := f.claimedAgent(ownTicket.ID, "dev")
	task := func(ticket ident.TicketID, stage tickets.Stage, lead ident.AgentID) *tickets.Workflow {
		return &tickets.Workflow{Ticket: ticket, Stage: stage,
			Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: lead}}
	}
	for _, tc := range []struct {
		ticket ident.TicketID
		call   func() (*tickets.Workflow, error)
	}{
		{ownTicket.ID, func() (*tickets.Workflow, error) {
			return f.sys.EnsureWorkflow(f.ctx, dev, task(ownTicket.ID, tickets.StageDevReady, "lead"))
		}},
		{other.ID, func() (*tickets.Workflow, error) {
			return f.sys.EnsureWorkflow(f.ctx, dev, task(other.ID, tickets.StageDevReady, "lead"))
		}},
		{ownTicket.ID, func() (*tickets.Workflow, error) {
			return f.sys.ImportWorkflow(f.ctx, dev, task(ownTicket.ID, tickets.StageApproved, ""))
		}},
		{other.ID, func() (*tickets.Workflow, error) {
			return f.sys.ImportWorkflow(f.ctx, dev, task(other.ID, tickets.StageApproved, ""))
		}},
	} {
		_, err := tc.call()
		require.ErrorIs(t, err, tickets.ErrUserOnly)
	}
	for _, tc := range []struct {
		call func() (*tickets.Workflow, error)
		want error
	}{
		{func() (*tickets.Workflow, error) {
			return f.sys.ImportWorkflow(f.ctx, ident.Principal{}, task(ownTicket.ID, tickets.StageApproved, ""))
		}, tickets.ErrInvalidPrincipal},
		{func() (*tickets.Workflow, error) { return f.sys.EnsureWorkflow(f.ctx, user, nil) }, tickets.ErrInvalid},
		{func() (*tickets.Workflow, error) {
			return f.sys.ImportWorkflow(f.ctx, user, &tickets.Workflow{})
		}, tickets.ErrInvalid},
		{func() (*tickets.Workflow, error) {
			return f.sys.EnsureWorkflow(f.ctx, user, task(missing, tickets.StageDevReady, ""))
		}, tickets.ErrNotFound},
		{func() (*tickets.Workflow, error) {
			return f.sys.ImportWorkflow(f.ctx, user, task(missing, tickets.StageApproved, ""))
		}, tickets.ErrNotFound},
	} {
		_, err := tc.call()
		require.ErrorIs(t, err, tc.want)
	}
	_, err := f.sys.ImportWorkflow(f.ctx, user, task("not-an-id", tickets.StageApproved, ""))
	require.Error(t, err)
}

func ensureValidation(t *testing.T, f *fixture) {
	real := f.ticket("ensure errors")
	f.ensureWorkflow(real.ID, &tickets.Workflow{
		Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead"},
	})
	_, err := f.sys.EnsureWorkflow(f.ctx, user, &tickets.Workflow{})
	require.ErrorIs(t, err, tickets.ErrInvalid)
	_, err = f.sys.EnsureWorkflow(f.ctx, ident.Principal{}, &tickets.Workflow{
		Ticket: real.ID, Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic},
	})
	require.ErrorIs(t, err, tickets.ErrInvalidPrincipal)
	_, err = f.sys.EnsureWorkflow(f.ctx, user, &tickets.Workflow{
		Ticket: "not-an-id", Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic},
	})
	require.Error(t, err)
	_, err = f.sys.GetWorkflow(f.ctx, missing)
	require.ErrorIs(t, err, tickets.ErrNotFound)
	_, err = f.sys.ChangeWorkflow(f.ctx, user, real.ID, nil)
	require.ErrorIs(t, err, tickets.ErrInvalid)
	_, err = f.sys.ChangeWorkflow(f.ctx, user, real.ID, &tickets.WorkflowChange{})
	require.ErrorIs(t, err, tickets.ErrInvalid)
	_, err = f.sys.ChangeWorkflow(f.ctx, ident.Principal{}, real.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowStartWork{WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "lead")},
	})
	require.ErrorIs(t, err, tickets.ErrInvalidPrincipal)
	lead := f.claimedAgent(real.ID, "lead")
	_, err = f.sys.ChangeWorkflow(f.ctx, lead, missing, &tickets.WorkflowChange{
		Event: tickets.WorkflowStartWork{WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "lead")},
	})
	require.ErrorIs(t, err, tickets.ErrNotFound)
	noWorkflow := f.ticket("no workflow")
	_, err = f.sys.ChangeWorkflow(f.ctx, lead, noWorkflow.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowStartWork{WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "lead")},
	})
	require.ErrorIs(t, err, tickets.ErrNotFound)
}

func workflowBlockedTask(t *testing.T, f *fixture) {
	blocked := f.ticket("blocked workflow task")
	blocker := f.ticket("blocker")
	f.ensureWorkflow(blocked.ID, &tickets.Workflow{
		Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead"},
	})
	f.mustChange(blocked.ID, user,
		tickets.WorkflowAppoint{WorkflowEventBase: systemEvent(tickets.WorkflowEventBase{}), Role: tickets.RoleDev, Agent: "dev"}, "")
	f.claimed(blocked.ID)
	f.mustChange(blocked.ID, ident.AgentPrincipal("dev", blocked.ID),
		tickets.WorkflowStartWork{WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "dev")}, "blocked start")
	f.blockedBy(blocked.ID, blocker.ID)
	_, err := f.change(blocked.ID, user,
		tickets.WorkflowMarkDone{WorkflowEventBase: userEvent(tickets.WorkflowEventBase{})}, "blocked done")
	require.ErrorIs(t, err, tickets.ErrBlocked)
	blockedWf, err := f.sys.GetWorkflow(f.ctx, blocked.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDevWorking, blockedWf.Stage)
	assert.Equal(t, tickets.StatusInProgress, f.get(blocked.ID).Status)
}

func workflowTicketStatus(t *testing.T, nb NewBackend) {
	f := newWorkflowFixture(t, nb)
	tk := f.ticket("status task")
	f.ensureWorkflow(tk.ID, &tickets.Workflow{
		Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead"},
	})
	assert.Equal(t, tickets.StatusOpen, f.get(tk.ID).Status)
	f.mustChange(tk.ID, user,
		tickets.WorkflowAppoint{WorkflowEventBase: systemEvent(tickets.WorkflowEventBase{}), Role: tickets.RoleDev, Agent: "dev"}, "")
	f.claimed(tk.ID)
	dev := ident.AgentPrincipal("dev", tk.ID)
	var err error

	done, cancelled, open, inProgress := tickets.StatusDone, tickets.StatusCancelled, tickets.StatusOpen, tickets.StatusInProgress
	for _, status := range []tickets.Status{done, cancelled} {
		_, err := f.sys.Update(f.ctx, user, tk.ID, &tickets.TicketChange{Status: &status})
		require.ErrorIs(t, err, tickets.ErrNotPermitted)
		assert.Contains(t, err.Error(), "ChangeWorkflow")
	}
	assert.Equal(t, tickets.StatusOpen, f.get(tk.ID).Status)

	// Starting the dev moves the ticket with the stage.
	res := f.mustChange(tk.ID, dev, tickets.WorkflowStartWork{WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "dev")}, "start")
	assert.Equal(t, tickets.StageDevWorking, res.Workflow.Stage)
	assert.Equal(t, tickets.StatusInProgress, f.get(tk.ID).Status)

	workflowBlockedTask(t, f)

	// A workflow done move through the chart moves the ticket and unblocks what waits on it.
	waiting := f.ticket("waiting on workflow")
	f.blockedBy(waiting.ID, tk.ID)
	require.Len(t, f.get(waiting.ID).BlockedBy, 1)
	res = f.mustChange(tk.ID, user, tickets.WorkflowMarkDone{WorkflowEventBase: userEvent(tickets.WorkflowEventBase{})}, "done")
	assert.Equal(t, tickets.StageDone, res.Workflow.Stage)
	assert.Equal(t, tickets.StatusDone, f.get(tk.ID).Status)
	assert.Empty(t, f.get(waiting.ID).BlockedBy, "dependents are unblocked with the status move")

	_, err = f.sys.Update(f.ctx, user, tk.ID, &tickets.TicketChange{Status: &open})
	require.ErrorIs(t, err, tickets.ErrNotPermitted)
	assert.Contains(t, err.Error(), "ChangeWorkflow")
	_, err = f.sys.Update(f.ctx, user, tk.ID, &tickets.TicketChange{Status: &inProgress})
	require.ErrorIs(t, err, tickets.ErrNotPermitted)
	assert.Contains(t, err.Error(), "ChangeWorkflow")

	res = f.mustChange(tk.ID, user, tickets.WorkflowReopen{WorkflowEventBase: userEvent(tickets.WorkflowEventBase{})}, "reopen")
	assert.Equal(t, tickets.StageDevReady, res.Workflow.Stage)
	assert.Equal(t, tickets.StatusOpen, f.get(tk.ID).Status)

	// The chart allows a user to finish from the waiting stage even though the
	// ticket table would not move open straight to done.
	res = f.mustChange(tk.ID, user, tickets.WorkflowMarkDone{WorkflowEventBase: userEvent(tickets.WorkflowEventBase{})}, "done from open")
	assert.Equal(t, tickets.StageDone, res.Workflow.Stage)
	assert.Equal(t, tickets.StatusDone, f.get(tk.ID).Status)
	f.mustChange(tk.ID, user, tickets.WorkflowReopen{WorkflowEventBase: userEvent(tickets.WorkflowEventBase{})}, "reopen again")
	assert.Equal(t, tickets.StatusOpen, f.get(tk.ID).Status)

	_, err = f.sys.RemoveBlocker(f.ctx, user, waiting.ID, tk.ID)
	require.NoError(t, err)
	res = f.mustChange(tk.ID, user, tickets.WorkflowCancel{WorkflowEventBase: userEvent(tickets.WorkflowEventBase{})}, "cancel")
	assert.Equal(t, tickets.StageCancelled, res.Workflow.Stage)
	assert.Equal(t, tickets.StatusCancelled, f.get(tk.ID).Status)

	// A ticket without a workflow keeps its old status moves.
	plain := f.ticket("plain ticket")
	_, err = f.sys.Update(f.ctx, user, plain.ID, &tickets.TicketChange{Status: &inProgress})
	require.NoError(t, err)
	_, err = f.sys.Update(f.ctx, user, plain.ID, &tickets.TicketChange{Status: &done})
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusDone, f.get(plain.ID).Status)
	_, err = f.sys.Update(f.ctx, user, plain.ID, &tickets.TicketChange{Status: &open})
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusOpen, f.get(plain.ID).Status)
}

var workflowLegacyAndLinks = []test{{name: "workflow: unknown PR heads and links", run: workflowLegacyAndLinksRun}}

func workflowLegacyAndLinksRun(t *testing.T, nb NewBackend) {
	f := newWorkflowFixture(t, nb)
	// A child linked only by its workflow Parent/Epic counts as an open child.
	epic := f.ticket("workflow parent epic")
	f.importWorkflow(epic.ID, &tickets.Workflow{
		Stage: tickets.StageLeadWorking,
		Ctx:   tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead"},
	})
	child := f.ticket("workflow parent child")
	f.importWorkflow(child.ID, &tickets.Workflow{
		Stage: tickets.StageDevReady, Parent: epic.ID, Epic: epic.ID,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead", Dev: "dev"},
	})
	lead := f.claimedAgent(epic.ID, "lead")
	w, err := f.sys.GetWorkflow(f.ctx, epic.ID)
	require.NoError(t, err)
	require.Contains(t, w.Ctx.OpenChildren, child.ID)
	res := f.mustChange(child.ID, lead, tickets.WorkflowMarkDone{
		WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "lead"),
	}, "lead closes never-started child")
	assert.Equal(t, tickets.StageDone, res.Workflow.Stage)
	assert.Equal(t, tickets.StatusDone, f.get(child.ID).Status)
	w, err = f.sys.GetWorkflow(f.ctx, epic.ID)
	require.NoError(t, err)
	require.NotContains(t, w.Ctx.OpenChildren, child.ID)

	// A PR with an unknown head refuses verdicts until slop-bot reports the
	// head; the head move fills it in, and then the reviewer can approve.
	legacy := f.ticket("unknown head reviewing")
	rev := f.claimedAgent(legacy.ID, "rev")
	f.importWorkflow(legacy.ID, &tickets.Workflow{
		Stage: tickets.StageReviewing,
		Ctx: tickets.WorkflowCtx{
			Kind: tickets.WorkflowTask, Lead: "lead", Dev: "dev", Reviewer: "rev",
			Workers: []ident.AgentID{"dev"}, PRs: []tickets.PullRequest{{ID: "pr1"}},
		},
	})
	_, err = f.change(legacy.ID, rev, tickets.WorkflowApprove{
		WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "rev"),
		Reviewed:          map[string]string{"pr1": "h1"},
	}, "approve unknown head")
	require.ErrorIs(t, err, tickets.ErrWorkflowRefused)
	assert.Contains(t, err.Error(), "head")
	res = f.mustChange(legacy.ID, user, tickets.WorkflowPRHeadMoved{
		WorkflowEventBase: systemEvent(tickets.WorkflowEventBase{}), PR: "pr1", Head: "h1",
	}, "head moved")
	assert.Equal(t, tickets.StageReviewing, res.Workflow.Stage)
	assert.Equal(t, "h1", res.Workflow.Ctx.PRs[0].Head)
	res = f.mustChange(legacy.ID, rev, tickets.WorkflowApprove{
		WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "rev"),
		Reviewed:          map[string]string{"pr1": "h1"},
	}, "approve known head")
	require.Equal(t, tickets.StageApproved, res.Workflow.Stage)
	require.Equal(t, "h1", res.Workflow.Ctx.Approved["pr1"])
}

func workflowStatusMatrix(t *testing.T, nb NewBackend) {
	f := newWorkflowFixture(t, nb)
	stages := []tickets.Stage{
		tickets.StageDevReady, tickets.StageDevWorking, tickets.StageInReview, tickets.StageReviewing,
		tickets.StageChangesRequested, tickets.StageApproved, tickets.StageMerging,
	}
	statuses := []tickets.Status{
		tickets.StatusPreparing, tickets.StatusOpen, tickets.StatusInProgress, tickets.StatusDiscussion,
	}
	for _, status := range statuses {
		for _, stage := range stages {
			tk := f.ticket("matrix " + string(status) + " " + string(stage))
			f.reach(tk.ID, status)
			f.importWorkflow(tk.ID, &tickets.Workflow{
				Stage: stage,
				Ctx: tickets.WorkflowCtx{
					Kind: tickets.WorkflowTask, Lead: "lead", Dev: "dev", Reviewer: "rev",
					Workers: []ident.AgentID{"dev"}, PRs: []tickets.PullRequest{{ID: "pr1", Head: "h1"}},
					Approved: map[string]string{"pr1": "h1"},
				},
			})
			// An event that stays in the stage never touches the ticket status.
			f.mustChange(tk.ID, user, tickets.WorkflowAppoint{
				WorkflowEventBase: systemEvent(tickets.WorkflowEventBase{}), Role: tickets.RoleLead, Agent: "lead2",
			}, "")
			assert.Equal(t, status, f.get(tk.ID).Status, "stay event %s/%s", status, stage)
			// The user marking done moves the stage and sets the status done.
			f.mustChange(tk.ID, user, tickets.WorkflowMarkDone{
				WorkflowEventBase: userEvent(tickets.WorkflowEventBase{}),
			}, "")
			assert.Equal(t, tickets.StatusDone, f.get(tk.ID).Status, "done event %s/%s", status, stage)
		}
	}

	// Preparing stays preparing on creation:
	preparing := f.ticket("preparing workflow")
	f.reach(preparing.ID, tickets.StatusPreparing)
	f.ensureWorkflow(preparing.ID, &tickets.Workflow{
		Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead"},
	})
	assert.Equal(t, tickets.StatusPreparing, f.get(preparing.ID).Status)

	// Discussion survives a same-stage push and a stage move, until the user
	// marks done or cancels it.
	disc := f.ticket("discussion workflow")
	f.reach(disc.ID, tickets.StatusDiscussion)
	f.importWorkflow(disc.ID, &tickets.Workflow{
		Stage: tickets.StageInReview,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead", Dev: "dev", Reviewer: "rev",
			Workers: []ident.AgentID{"dev"}, PRs: []tickets.PullRequest{{ID: "pr1", Head: "h1"}}},
	})
	f.mustChange(disc.ID, user, tickets.WorkflowPRHeadMoved{
		WorkflowEventBase: systemEvent(tickets.WorkflowEventBase{}), PR: "pr1", Head: "h2",
	}, "")
	assert.Equal(t, tickets.StageInReview, f.workflowStage(disc.ID))
	assert.Equal(t, tickets.StatusDiscussion, f.get(disc.ID).Status, "same-stage push keeps discussion")
	f.mustChange(disc.ID, user, tickets.WorkflowApprove{
		WorkflowEventBase: userEvent(tickets.WorkflowEventBase{}), Reviewed: map[string]string{"pr1": "h2"},
	}, "")
	assert.Equal(t, tickets.StageApproved, f.workflowStage(disc.ID))
	assert.Equal(t, tickets.StatusDiscussion, f.get(disc.ID).Status, "stage move keeps discussion")
	f.mustChange(disc.ID, user, tickets.WorkflowCancel{
		WorkflowEventBase: userEvent(tickets.WorkflowEventBase{}),
	}, "")
	assert.Equal(t, tickets.StageCancelled, f.workflowStage(disc.ID))
	assert.Equal(t, tickets.StatusCancelled, f.get(disc.ID).Status, "user cancel ends discussion")
}

func workflowLeadRows(t *testing.T, nb NewBackend) {
	f := newWorkflowFixture(t, nb)
	epic := f.ticket("lead parent")
	lead := f.claimedAgent(epic.ID, "lead")
	child := func(stage tickets.Stage, ctx tickets.WorkflowCtx, status tickets.Status) ident.TicketID {
		tk := f.ticket("lead child " + string(stage))
		f.reach(tk.ID, status)
		ctx.Kind = tickets.WorkflowTask
		ctx.Lead = "lead"
		f.importWorkflow(tk.ID, &tickets.Workflow{Stage: stage, Parent: epic.ID, Epic: epic.ID, Ctx: ctx})
		return tk.ID
	}
	leadEvent := func() tickets.WorkflowEventBase {
		return agentEvent(tickets.WorkflowEventBase{}, "lead")
	}
	// Every lead row on a task child, through ChangeWorkflow.
	cases := []struct {
		name  string
		stage tickets.Stage
		ctx   tickets.WorkflowCtx
		stat  tickets.Status
		ev    tickets.WorkflowEvent
		want  tickets.Stage
		wantS tickets.Status
	}{
		{"dev_ready done never started", tickets.StageDevReady, tickets.WorkflowCtx{}, tickets.StatusOpen,
			tickets.WorkflowMarkDone{WorkflowEventBase: leadEvent()}, tickets.StageDone, tickets.StatusDone},
		{"dev_ready cancel", tickets.StageDevReady, tickets.WorkflowCtx{}, tickets.StatusOpen,
			tickets.WorkflowCancel{WorkflowEventBase: leadEvent()}, tickets.StageCancelled, tickets.StatusCancelled},
		{"dev_working cancel", tickets.StageDevWorking, tickets.WorkflowCtx{Dev: "dev", Workers: []ident.AgentID{"dev"}}, tickets.StatusInProgress,
			tickets.WorkflowCancel{WorkflowEventBase: leadEvent()}, tickets.StageCancelled, tickets.StatusCancelled},
		{"in_review cancel", tickets.StageInReview, tickets.WorkflowCtx{Dev: "dev", Workers: []ident.AgentID{"dev"}}, tickets.StatusInProgress,
			tickets.WorkflowCancel{WorkflowEventBase: leadEvent()}, tickets.StageCancelled, tickets.StatusCancelled},
		{"reviewing cancel", tickets.StageReviewing, tickets.WorkflowCtx{Dev: "dev", Reviewer: "rev", Workers: []ident.AgentID{"dev"}}, tickets.StatusInProgress,
			tickets.WorkflowCancel{WorkflowEventBase: leadEvent()}, tickets.StageCancelled, tickets.StatusCancelled},
		{"changes_requested cancel", tickets.StageChangesRequested, tickets.WorkflowCtx{Dev: "dev", Workers: []ident.AgentID{"dev"}}, tickets.StatusInProgress,
			tickets.WorkflowCancel{WorkflowEventBase: leadEvent()}, tickets.StageCancelled, tickets.StatusCancelled},
		{"approved cancel", tickets.StageApproved, tickets.WorkflowCtx{Dev: "dev", Workers: []ident.AgentID{"dev"}}, tickets.StatusInProgress,
			tickets.WorkflowCancel{WorkflowEventBase: leadEvent()}, tickets.StageCancelled, tickets.StatusCancelled},
		{"approved request changes", tickets.StageApproved, tickets.WorkflowCtx{Dev: "dev", Workers: []ident.AgentID{"dev"}}, tickets.StatusInProgress,
			tickets.WorkflowRequestChanges{WorkflowEventBase: leadEvent(), Reason: "fix"}, tickets.StageChangesRequested, tickets.StatusInProgress},
		{"approved no-PR done", tickets.StageApproved, tickets.WorkflowCtx{Dev: "dev", Workers: []ident.AgentID{"dev"}, NoPR: true}, tickets.StatusInProgress,
			tickets.WorkflowMarkDone{WorkflowEventBase: leadEvent()}, tickets.StageDone, tickets.StatusDone},
		{"merging done", tickets.StageMerging, tickets.WorkflowCtx{Dev: "dev", Workers: []ident.AgentID{"dev"},
			PRs: []tickets.PullRequest{{ID: "pr1", Head: "h1", Merged: true, MergedHead: "h1"}}}, tickets.StatusInProgress,
			tickets.WorkflowMarkDone{WorkflowEventBase: leadEvent()}, tickets.StageDone, tickets.StatusDone},
		{"merging done unreviewed with reason", tickets.StageMerging, tickets.WorkflowCtx{Dev: "dev", Workers: []ident.AgentID{"dev"},
			PRs: []tickets.PullRequest{{ID: "pr1", Head: "h1", Merged: true, MergedHead: "h1"}}, MergedWithoutReview: true}, tickets.StatusInProgress,
			tickets.WorkflowMarkDone{WorkflowEventBase: leadEvent(), Reason: "merged by hand"}, tickets.StageDone, tickets.StatusDone},
	}
	for _, tc := range cases {
		id := child(tc.stage, tc.ctx, tc.stat)
		res, err := f.change(id, lead, tc.ev, tc.name)
		require.NoError(t, err, tc.name)
		assert.Equal(t, tc.want, res.Workflow.Stage, tc.name)
		assert.Equal(t, tc.wantS, f.get(id).Status, tc.name)
	}
}

func (f *fixture) workflowStage(id ident.TicketID) tickets.Stage {
	f.t.Helper()
	w, err := f.sys.GetWorkflow(f.ctx, id)
	require.NoError(f.t, err)
	return w.Stage
}

func workflowDiscussionGuard(t *testing.T, nb NewBackend) {
	f := newWorkflowFixture(t, nb)
	epic := f.ticket("discussion parent")
	lead := f.claimedAgent(epic.ID, "lead")
	makeChild := func(stage tickets.Stage, ctx tickets.WorkflowCtx, withLead bool) ident.TicketID {
		tk := f.ticket("discussion child " + string(stage))
		f.reach(tk.ID, tickets.StatusDiscussion)
		ctx.Kind = tickets.WorkflowTask
		if withLead {
			ctx.Lead = "lead"
		}
		f.importWorkflow(tk.ID, &tickets.Workflow{Stage: stage, Parent: epic.ID, Epic: epic.ID, Ctx: ctx})
		return tk.ID
	}
	leadAgent := func() tickets.Actor {
		return tickets.Actor{Kind: tickets.ActorAgent, Agent: "lead"}
	}
	merged := tickets.WorkflowCtx{Dev: "dev", Workers: []ident.AgentID{"dev"},
		PRs: []tickets.PullRequest{{ID: "pr1", Head: "h1", Merged: true, MergedHead: "h1"}}}

	// Lead close and system close are refused while in discussion.
	for _, tc := range []struct {
		name     string
		by       ident.Principal
		who      tickets.Actor
		withLead bool
	}{
		{"lead close", lead, leadAgent(), true},
		{"system close", user, tickets.Actor{Kind: tickets.ActorSystem}, false},
	} {
		id := makeChild(tickets.StageMerging, cloneWorkflowCtx(merged), tc.withLead)
		_, err := f.change(id, tc.by, tickets.WorkflowMarkDone{
			WorkflowEventBase: tickets.WorkflowEventBase{Who: tc.who},
		}, tc.name)
		require.ErrorIs(t, err, tickets.ErrWorkflowRefused, tc.name)
		assert.Contains(t, err.Error(), "waiting for the user's decision", tc.name)
		assert.Equal(t, tickets.StageMerging, f.workflowStage(id), tc.name)
		assert.Equal(t, tickets.StatusDiscussion, f.get(id).Status, tc.name)
	}
	// The user can close it.
	id := makeChild(tickets.StageMerging, cloneWorkflowCtx(merged), true)
	_, err := f.change(id, user, tickets.WorkflowMarkDone{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}},
	}, "user close")
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDone, f.workflowStage(id))
	assert.Equal(t, tickets.StatusDone, f.get(id).Status)

	// Lead cancel of a working child is refused; user cancel is accepted.
	working := tickets.WorkflowCtx{Dev: "dev", Workers: []ident.AgentID{"dev"}}
	id = makeChild(tickets.StageDevWorking, cloneWorkflowCtx(working), true)
	_, err = f.change(id, lead, tickets.WorkflowCancel{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: leadAgent()},
	}, "lead cancel")
	require.ErrorIs(t, err, tickets.ErrWorkflowRefused)
	assert.Contains(t, err.Error(), "waiting for the user's decision")
	assert.Equal(t, tickets.StageDevWorking, f.workflowStage(id))
	assert.Equal(t, tickets.StatusDiscussion, f.get(id).Status)

	id = makeChild(tickets.StageDevWorking, cloneWorkflowCtx(working), true)
	_, err = f.change(id, user, tickets.WorkflowCancel{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}},
	}, "user cancel")
	require.NoError(t, err)
	assert.Equal(t, tickets.StageCancelled, f.workflowStage(id))
	assert.Equal(t, tickets.StatusCancelled, f.get(id).Status)
}

func cloneWorkflowCtx(c tickets.WorkflowCtx) tickets.WorkflowCtx {
	return *c.Clone()
}

// Progress (the highest delivered message id and applied effect keys) lives
// on the workflow row so a moved ticket doesn't repeat old hand-overs or
// effects. Only the claim holder writes it through slop-tickets, while a
// direct local store may write an unclaimed ticket; repeating, going
// backwards or sending an older id changes nothing; applying a subset of keys
// adds to the union; and a reopened store sees what the last one wrote.
func workflowProgress(t *testing.T, nb NewBackend) {
	f := newWorkflowFixture(t, nb)
	tk := f.ticket("workflow progress")
	f.claimedAgent(tk.ID, "dev")
	f.ensureWorkflow(tk.ID, &tickets.Workflow{Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}})
	workflowProgressUnclaimed(t, f)
	workflowProgressRefused(t, f, tk.ID)
	workflowProgressWrites(t, f, tk.ID)
	workflowProgressReopens(t, f, tk.ID)
}

func (f *fixture) recordWorkflowProgress(sys tickets.TicketingSystem, id ident.TicketID, by ident.Principal, m ident.MachineID, p *tickets.WorkflowProgress) (*tickets.Workflow, error) {
	f.t.Helper()
	return sys.RecordWorkflowProgress(f.ctx, by, id, m, p)
}

func workflowProgressUnclaimed(t *testing.T, f *fixture) {
	t.Helper()
	loose := f.ticket("unclaimed workflow")
	f.ensureWorkflow(loose.ID, &tickets.Workflow{Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}})
	if lm, ok := f.sys.(tickets.LocalMode); ok && lm.LocalMode() {
		w, err := f.recordWorkflowProgress(f.sys, loose.ID, user, "", &tickets.WorkflowProgress{DeliveredMessageID: 1, AppliedEffects: []string{"local"}})
		require.NoError(t, err, "a local store records progress on an unclaimed ticket")
		assert.Equal(t, int64(1), w.DeliveredMessageID)
		assert.Equal(t, []string{"local"}, w.AppliedEffects)
		w, err = f.recordWorkflowProgress(f.sys, loose.ID, user, "m1", &tickets.WorkflowProgress{DeliveredMessageID: 2, AppliedEffects: []string{"local2"}})
		require.NoError(t, err)
		assert.Equal(t, int64(2), w.DeliveredMessageID)
		assert.Equal(t, []string{"local", "local2"}, w.AppliedEffects)
		return
	}
	_, err := f.recordWorkflowProgress(f.sys, loose.ID, user, "m1", &tickets.WorkflowProgress{DeliveredMessageID: 1})
	require.ErrorIs(t, err, tickets.ErrClaimed)
}

func workflowProgressRefused(t *testing.T, f *fixture, id ident.TicketID) {
	t.Helper()
	// m1 holds id's claim; m2 does not.
	_, err := f.recordWorkflowProgress(f.sys, id, user, "m2", &tickets.WorkflowProgress{DeliveredMessageID: 4, AppliedEffects: []string{"b"}})
	require.ErrorIs(t, err, tickets.ErrClaimed)
	got, err := f.sys.GetWorkflow(f.ctx, id)
	require.NoError(t, err)
	assert.Zero(t, got.DeliveredMessageID, "a refused update changes nothing")
	assert.Empty(t, got.AppliedEffects)

	// Missing machine and invalid arguments are refused.
	_, err = f.recordWorkflowProgress(f.sys, id, user, "", &tickets.WorkflowProgress{DeliveredMessageID: 1})
	require.ErrorIs(t, err, tickets.ErrInvalid)
	_, err = f.recordWorkflowProgress(f.sys, id, user, "m1", nil)
	require.ErrorIs(t, err, tickets.ErrInvalid)
	_, err = f.recordWorkflowProgress(f.sys, id, user, "m1", &tickets.WorkflowProgress{DeliveredMessageID: -1})
	require.ErrorIs(t, err, tickets.ErrInvalid)
	_, err = f.recordWorkflowProgress(f.sys, id, ident.Principal{}, "m1", &tickets.WorkflowProgress{DeliveredMessageID: 1})
	require.ErrorIs(t, err, tickets.ErrInvalidPrincipal)
	_, err = f.recordWorkflowProgress(f.sys, missing, user, "m1", &tickets.WorkflowProgress{DeliveredMessageID: 1})
	require.ErrorIs(t, err, tickets.ErrNotFound)
	_, err = f.recordWorkflowProgress(f.sys, id, user, "m1", &tickets.WorkflowProgress{DeliveredMessageID: 1, AppliedEffects: []string{" "}})
	require.ErrorIs(t, err, tickets.ErrInvalid)

	// A claimed ticket with no workflow has nowhere to record progress.
	blank := f.ticket("workflow missing")
	_, err = f.sys.Claim(f.ctx, user, blank.ID, &tickets.Machine{ID: "m1"})
	require.NoError(t, err)
	_, err = f.recordWorkflowProgress(f.sys, blank.ID, user, "m1", &tickets.WorkflowProgress{DeliveredMessageID: 1})
	require.ErrorIs(t, err, tickets.ErrNotFound)
}

func workflowProgressWrites(t *testing.T, f *fixture, id ident.TicketID) {
	t.Helper()
	// The claim holder records progress.
	w, err := f.recordWorkflowProgress(f.sys, id, user, "m1", &tickets.WorkflowProgress{DeliveredMessageID: 5, AppliedEffects: []string{"b", "a"}})
	require.NoError(t, err)
	assert.Equal(t, int64(5), w.DeliveredMessageID)
	assert.Equal(t, []string{"a", "b"}, w.AppliedEffects)

	// Repeating it is idempotent.
	w, err = f.recordWorkflowProgress(f.sys, id, user, "m1", &tickets.WorkflowProgress{DeliveredMessageID: 5, AppliedEffects: []string{"b", "a"}})
	require.NoError(t, err)
	assert.Equal(t, int64(5), w.DeliveredMessageID)
	assert.Equal(t, []string{"a", "b"}, w.AppliedEffects)

	// An older id doesn't move the marker back, and new effects join the set.
	w, err = f.recordWorkflowProgress(f.sys, id, user, "m1", &tickets.WorkflowProgress{DeliveredMessageID: 3, AppliedEffects: []string{"c", "a"}})
	require.NoError(t, err)
	assert.Equal(t, int64(5), w.DeliveredMessageID, "delivered id advances monotonically")
	assert.Equal(t, []string{"a", "b", "c"}, w.AppliedEffects, "applied effects are unioned")

	// A newer id advances it without dropping the effects.
	w, err = f.recordWorkflowProgress(f.sys, id, user, "m1", &tickets.WorkflowProgress{DeliveredMessageID: 9})
	require.NoError(t, err)
	assert.Equal(t, int64(9), w.DeliveredMessageID)
	assert.Equal(t, []string{"a", "b", "c"}, w.AppliedEffects)
}

func workflowProgressReopens(t *testing.T, f *fixture, id ident.TicketID) {
	t.Helper()
	// Reopening the store (a restarted daemon) sees the same row.
	reopened := f.backend.Open(t)
	got, err := reopened.GetWorkflow(f.ctx, id)
	require.NoError(t, err)
	assert.Equal(t, int64(9), got.DeliveredMessageID)
	assert.Equal(t, []string{"a", "b", "c"}, got.AppliedEffects)
	w, err := f.recordWorkflowProgress(reopened, id, user, "m1", &tickets.WorkflowProgress{DeliveredMessageID: 2, AppliedEffects: []string{"d"}})
	require.NoError(t, err)
	assert.Equal(t, int64(9), w.DeliveredMessageID)
	assert.Equal(t, []string{"a", "b", "c", "d"}, w.AppliedEffects)
}

func workflowReviewReplacement(t *testing.T, nb NewBackend) {
	f := newWorkflowFixture(t, nb)
	tk := f.ticket("review replacement")
	f.claimedAgent(tk.ID, "lead")
	f.ensureWorkflow(tk.ID, &tickets.Workflow{
		Stage: tickets.StageDevReady,
		Ctx:   tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead"},
	})
	sys := func() tickets.WorkflowEventBase { return systemEvent(tickets.WorkflowEventBase{}) }
	dev := ident.AgentPrincipal("dev", tk.ID)
	f.mustChange(tk.ID, user, tickets.WorkflowAppoint{WorkflowEventBase: sys(), Role: tickets.RoleDev, Agent: "dev"}, "")
	f.mustChange(tk.ID, dev, tickets.WorkflowStartWork{WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "dev")}, "start")
	f.mustChange(tk.ID, dev, tickets.WorkflowSubmit{WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "dev"),
		PRs: []tickets.PullRequest{{ID: "pr1", Head: "h1"}}}, "submit")
	res := f.mustChange(tk.ID, user, tickets.WorkflowAppoint{WorkflowEventBase: sys(), Role: tickets.RoleReviewer, Agent: "rev1"}, "first reviewer")
	assert.Equal(t, 1, res.Workflow.Ctx.ReviewAttempts)
	rev1 := ident.AgentPrincipal("rev1", tk.ID)
	res = f.mustChange(tk.ID, rev1, tickets.WorkflowReviewerStart{WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "rev1")}, "reviewing")
	assert.Equal(t, tickets.StageReviewing, res.Workflow.Stage)

	res = f.mustChange(tk.ID, user, tickets.WorkflowAppoint{WorkflowEventBase: sys(), Role: tickets.RoleReviewer, Agent: "rev2"}, "replacement")
	assert.Equal(t, 2, res.Workflow.Ctx.ReviewAttempts)
	// The server returns the attempt state to another host's read.
	got, err := f.sys.GetWorkflow(f.ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, got.Ctx.ReviewAttempts)
	assert.Equal(t, ident.AgentID("rev2"), got.Ctx.Reviewer)
	// A third reviewer is refused, already at the bound.
	_, err = f.change(tk.ID, user, tickets.WorkflowAppoint{WorkflowEventBase: sys(), Role: tickets.RoleReviewer, Agent: "rev3"}, "")
	require.ErrorIs(t, err, tickets.ErrWorkflowRefused)
	res = f.mustChange(tk.ID, user, tickets.WorkflowReviewAbandon{WorkflowEventBase: sys()}, "abandon")
	assert.True(t, res.Workflow.Ctx.ReviewAbandoned)
	got, err = f.sys.GetWorkflow(f.ctx, tk.ID)
	require.NoError(t, err)
	assert.True(t, got.Ctx.ReviewAbandoned)
	assert.Equal(t, tickets.StageReviewing, got.Stage)
	assert.Equal(t, tickets.StatusInProgress, f.get(tk.ID).Status)
	// A person's comment opens another round in the shared row.
	res = f.mustChange(tk.ID, user, tickets.WorkflowReviewAgain{WorkflowEventBase: userEvent(tickets.WorkflowEventBase{})}, "comment again")
	assert.Zero(t, res.Workflow.Ctx.ReviewAttempts)
	assert.False(t, res.Workflow.Ctx.ReviewAbandoned)
	got, err = f.sys.GetWorkflow(f.ctx, tk.ID)
	require.NoError(t, err)
	assert.Zero(t, got.Ctx.ReviewAttempts)
	assert.False(t, got.Ctx.ReviewAbandoned)
	// The new round can appoint a reviewer, and a verdict still clears it.
	res = f.mustChange(tk.ID, user, tickets.WorkflowAppoint{WorkflowEventBase: sys(), Role: tickets.RoleReviewer, Agent: "rev3"}, "another reviewer")
	assert.Equal(t, 1, res.Workflow.Ctx.ReviewAttempts)
	res = f.mustChange(tk.ID, ident.AgentPrincipal("rev3", tk.ID), tickets.WorkflowRequestChanges{
		WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "rev3"), Reason: "no",
	}, "changes")
	assert.Zero(t, res.Workflow.Ctx.ReviewAttempts)
	assert.False(t, res.Workflow.Ctx.ReviewAbandoned)
}

func workflowCreateAtomic(t *testing.T, nb NewBackend) {
	f := newWorkflowFixture(t, nb)
	// A person files an epic: the row is on the ticket from the first read.
	epic, err := f.sys.Create(f.ctx, user, &tickets.NewTicket{
		Title: "atomic epic", Status: tickets.StatusOpen,
		Workflow: &tickets.Workflow{Stage: tickets.StageLeadIntake,
			Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead"}},
	})
	require.NoError(t, err)
	wf, err := f.sys.GetWorkflow(f.ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageLeadIntake, wf.Stage)
	assert.Equal(t, tickets.WorkflowEpic, wf.Ctx.Kind)
	assert.Equal(t, ident.AgentID("lead"), wf.Ctx.Lead)

	// An agent files a task under its own ticket in one call too.
	agent := f.agent("dev")
	child, err := f.sys.Create(f.ctx, agent, &tickets.NewTicket{
		Title: "atomic task",
		Workflow: &tickets.Workflow{Stage: tickets.StageDevReady, Parent: agent.Ticket,
			Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead"}},
	})
	require.NoError(t, err)
	assert.Equal(t, agent.Ticket, child.Parent)
	wf, err = f.sys.GetWorkflow(f.ctx, child.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDevReady, wf.Stage)
	assert.Equal(t, agent.Ticket, tickets.WorkflowParent(wf))

	// An agent can't file an epic, and an invalid row files no ticket.
	before, err := f.list(&tickets.Query{})
	require.NoError(t, err)
	_, err = f.sys.Create(f.ctx, agent, &tickets.NewTicket{
		Title: "not allowed",
		Workflow: &tickets.Workflow{Stage: tickets.StageLeadIntake,
			Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead"}},
	})
	require.ErrorIs(t, err, tickets.ErrNotPermitted)
	_, err = f.sys.Create(f.ctx, user, &tickets.NewTicket{
		Title: "bad stage",
		Workflow: &tickets.Workflow{Stage: "bogus",
			Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead"}},
	})
	require.Error(t, err)
	after, err := f.list(&tickets.Query{})
	require.NoError(t, err)
	assert.Equal(t, len(before), len(after), "a refused create files nothing")
}
