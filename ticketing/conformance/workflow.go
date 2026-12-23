package conformance

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var workflowTests = []test{
	{"workflow: task climbs the chart writing a message with each stage", workflowTaskChart},
	{"workflow: epic refuses with open children and records their ids", workflowEpicOpenChildren},
	{"workflow: refusals say why and change nothing", workflowRefusals},
	{"workflow: ensure is idempotent and accepts every stage", workflowEnsure},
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

func workflowTaskChart(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	tk := f.ticket("workflow task")
	f.claimedAgent(tk.ID, "lead")

	_, err := f.sys.GetWorkflow(f.ctx, tk.ID)
	require.ErrorIs(t, err, tickets.ErrNotFound)

	w := f.ensureWorkflow(tk.ID, &tickets.Workflow{
		Stage: tickets.StageDevReady,
		Ctx:   tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead", Dev: "dev", Reviewer: "rev"},
	})
	require.Equal(t, tickets.StageDevReady, w.Stage)

	dev, err := f.sys.EnsureWorkflow(f.ctx, user, &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageDevReady,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead", Dev: "dev", Reviewer: "rev"},
	})
	require.NoError(t, err)
	require.Equal(t, w.Ticket, dev.Ticket)

	// The dev starts, submits a PR, the reviewer starts, approves, the PR
	// merges and the lead closes the task. Every step writes its hand-over.
	res := f.mustChange(tk.ID, ident.AgentPrincipal("dev", tk.ID),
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
	f := newFixture(t, nb)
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
	f := newFixture(t, nb)
	tk := f.ticket("refusal task")
	f.claimedAgent(tk.ID, "dev")
	f.ensureWorkflow(tk.ID, &tickets.Workflow{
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
	f := newFixture(t, nb)
	stages := []tickets.Stage{
		tickets.StageLeadIntake, tickets.StageLeadWorking, tickets.StageInReview, tickets.StageChangesRequested,
		tickets.StageApproved, tickets.StageDone, tickets.StageCancelled,
	}
	for _, stage := range stages {
		epic := f.ticket("epic " + string(stage))
		w := f.ensureWorkflow(epic.ID, &tickets.Workflow{
			Stage: stage, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead"},
		})
		assert.Equal(t, stage, w.Stage)
		again, err := f.sys.EnsureWorkflow(f.ctx, user, &tickets.Workflow{
			Ticket: epic.ID, Stage: tickets.StageLeadIntake,
			Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "someone else"},
		})
		require.NoError(t, err)
		assert.Equal(t, stage, again.Stage, "ensure never overwrites")
		assert.Equal(t, ident.AgentID("lead"), again.Ctx.Lead)
	}
	taskStages := []tickets.Stage{
		tickets.StageDevReady, tickets.StageDevWorking, tickets.StageInReview, tickets.StageReviewing,
		tickets.StageChangesRequested, tickets.StageApproved, tickets.StageMerging, tickets.StageDone,
		tickets.StageCancelled,
	}
	for _, stage := range taskStages {
		tk := f.ticket("task " + string(stage))
		w := f.ensureWorkflow(tk.ID, &tickets.Workflow{
			Stage: stage, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "dev"},
		})
		assert.Equal(t, stage, w.Stage)
	}
	// A workflow needs a real ticket.
	_, err := f.sys.EnsureWorkflow(f.ctx, user, &tickets.Workflow{
		Ticket: missing, Stage: tickets.StageLeadIntake,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic},
	})
	require.ErrorIs(t, err, tickets.ErrNotFound)

	// Validation and missing/unknown rows refuse with ticket rules errors.
	real := f.ticket("ensure errors")
	f.ensureWorkflow(real.ID, &tickets.Workflow{
		Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead"},
	})
	_, err = f.sys.EnsureWorkflow(f.ctx, user, &tickets.Workflow{})
	require.ErrorIs(t, err, tickets.ErrInvalid)
	_, err = f.sys.EnsureWorkflow(f.ctx, ident.Principal{}, &tickets.Workflow{
		Ticket: real.ID, Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic},
	})
	require.ErrorIs(t, err, tickets.ErrInvalidPrincipal)
	_, err = f.sys.EnsureWorkflow(f.ctx, user, &tickets.Workflow{
		Ticket: "not-an-id", Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic},
	})
	if err == nil {
		require.Fail(f.t, "invalid id accepted")
	}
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
	lead := ident.AgentPrincipal("lead", real.ID)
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

var workflowLegacyAndLinks = []test{{name: "workflow: legacy approvals and links", run: workflowLegacyAndLinksRun}}

func workflowLegacyAndLinksRun(t *testing.T, nb NewBackend) {
	f := newFixture(t, nb)
	// A child linked only by its workflow Parent/Epic counts as an open child.
	epic := f.ticket("workflow parent epic")
	f.ensureWorkflow(epic.ID, &tickets.Workflow{
		Stage: tickets.StageLeadWorking,
		Ctx:   tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead"},
	})
	child := f.ticket("workflow parent child")
	f.ensureWorkflow(child.ID, &tickets.Workflow{
		Stage: tickets.StageDevReady, Parent: epic.ID, Epic: epic.ID,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "dev"},
	})
	w, err := f.sys.GetWorkflow(f.ctx, epic.ID)
	require.NoError(t, err)
	require.Contains(t, w.Ctx.OpenChildren, child.ID)
	f.reach(child.ID, tickets.StatusCancelled)
	w, err = f.sys.GetWorkflow(f.ctx, epic.ID)
	require.NoError(t, err)
	require.NotContains(t, w.Ctx.OpenChildren, child.ID)

	// A migrated reviewing PR has no head yet; the reviewer names the commit
	// they reviewed and it becomes the recorded head and approval.
	legacy := f.ticket("legacy reviewing")
	f.ensureWorkflow(legacy.ID, &tickets.Workflow{
		Stage: tickets.StageReviewing,
		Ctx: tickets.WorkflowCtx{
			Kind: tickets.WorkflowTask, Lead: "lead", Dev: "dev", Reviewer: "rev",
			Workers: []ident.AgentID{"dev"}, PRs: []tickets.PullRequest{{ID: "pr1"}},
		},
	})
	res, err := f.change(legacy.ID, ident.AgentPrincipal("rev", legacy.ID), tickets.WorkflowApprove{
		WorkflowEventBase: agentEvent(tickets.WorkflowEventBase{}, "rev"),
		Reviewed:          map[string]string{"pr1": "h1"},
	}, "approve legacy")
	require.NoError(t, err)
	require.Equal(t, tickets.StageApproved, res.Workflow.Stage)
	require.Equal(t, "h1", res.Workflow.Ctx.PRs[0].Head)
	require.Equal(t, "h1", res.Workflow.Ctx.Approved["pr1"])
}
