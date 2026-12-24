package tickets

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

func whyBase(k ActorKind, agent string) WorkflowEventBase {
	return WorkflowEventBase{Who: Actor{Kind: k, Agent: ident.AgentID(agent)}}
}

type unknownWorkflowEvent struct {
	who  Actor
	kind WorkflowEventKind
}

func (e unknownWorkflowEvent) Kind() WorkflowEventKind { return e.kind }
func (e unknownWorkflowEvent) Caller() Actor           { return e.who }

func TestWorkflowRefusalReasons(t *testing.T) {
	t.Parallel()
	userBase := whyBase(ActorUser, "")
	leadBase := whyBase(ActorAgent, "lead")
	devBase := whyBase(ActorAgent, "dev")
	revBase := whyBase(ActorAgent, "rev")
	sysBase := whyBase(ActorSystem, "")
	lead := &WorkflowCtx{Kind: WorkflowEpic, Lead: "lead"}
	dev := &WorkflowCtx{Kind: WorkflowTask, Lead: "lead", Dev: "dev", Reviewer: "rev"}
	workerRev := &WorkflowCtx{Kind: WorkflowTask, Lead: "lead", Dev: "dev", Reviewer: "rev", Workers: []ident.AgentID{"rev"}}
	prCtx := &WorkflowCtx{Kind: WorkflowTask, Lead: "lead", Dev: "dev", Reviewer: "rev",
		PRs: []PullRequest{{ID: "pr1", Head: "h1"}, {ID: "pr2", Head: "h2"}}}

	cases := []struct {
		name   string
		kind   WorkflowKind
		stage  Stage
		c      *WorkflowCtx
		ev     WorkflowEvent
		reason string
	}{
		{"no event", WorkflowTask, StageDevReady, dev, nil, "no event"},
		{"start epic user", WorkflowEpic, StageLeadIntake, lead, WorkflowStartWork{WorkflowEventBase: userBase}, "not the recorded lead"},
		{"start epic wrong agent", WorkflowEpic, StageLeadIntake, lead, WorkflowStartWork{WorkflowEventBase: devBase}, "not the recorded lead"},
		{"start epic no lead", WorkflowEpic, StageLeadIntake, &WorkflowCtx{Kind: WorkflowEpic}, WorkflowStartWork{WorkflowEventBase: leadBase}, "not the recorded lead"},
		{"start epic wrong stage", WorkflowEpic, StageDone, lead, WorkflowStartWork{WorkflowEventBase: leadBase}, "not allowed"},
		{"start epic ok", WorkflowEpic, StageLeadIntake, lead, WorkflowStartWork{WorkflowEventBase: leadBase}, "refused"},
		{"start task user", WorkflowTask, StageDevReady, dev, WorkflowStartWork{WorkflowEventBase: userBase}, "not the recorded dev"},
		{"start task wrong agent", WorkflowTask, StageDevReady, dev, WorkflowStartWork{WorkflowEventBase: leadBase}, "not the recorded dev"},
		{"start task no dev", WorkflowTask, StageDevReady, &WorkflowCtx{Kind: WorkflowTask}, WorkflowStartWork{WorkflowEventBase: devBase}, "not the recorded dev"},
		{"start task wrong stage", WorkflowTask, StageDone, dev, WorkflowStartWork{WorkflowEventBase: devBase}, "not allowed"},
		{"start task ok", WorkflowTask, StageDevReady, dev, WorkflowStartWork{WorkflowEventBase: devBase}, "refused"},

		{"submit epic wrong", WorkflowEpic, StageLeadWorking, lead, WorkflowSubmit{WorkflowEventBase: userBase}, "not the recorded lead"},
		{"submit epic stage", WorkflowEpic, StageLeadIntake, lead, WorkflowSubmit{WorkflowEventBase: leadBase}, "not allowed"},
		{"submit epic ok", WorkflowEpic, StageLeadWorking, lead, WorkflowSubmit{WorkflowEventBase: leadBase}, "refused"},
		{"submit task wrong", WorkflowTask, StageDevWorking, dev, WorkflowSubmit{WorkflowEventBase: leadBase}, "not the recorded dev"},
		{"submit task stage", WorkflowTask, StageDevReady, dev, WorkflowSubmit{WorkflowEventBase: devBase}, "not allowed"},
		{"submit task invalid", WorkflowTask, StageDevWorking, dev, WorkflowSubmit{WorkflowEventBase: devBase}, "submit needs PRs"},
		{"submit task ok", WorkflowTask, StageDevWorking, dev, WorkflowSubmit{WorkflowEventBase: devBase, PRs: []PullRequest{{ID: "pr1", Head: "h1"}}}, "refused"},

		{"reviewer start stage", WorkflowTask, StageDevReady, dev, WorkflowReviewerStart{WorkflowEventBase: revBase}, "not allowed"},
		{"reviewer start wrong", WorkflowTask, StageInReview, dev, WorkflowReviewerStart{WorkflowEventBase: devBase}, "not the recorded reviewer"},
		{"reviewer start none", WorkflowTask, StageInReview, &WorkflowCtx{Kind: WorkflowTask}, WorkflowReviewerStart{WorkflowEventBase: revBase}, "not the recorded reviewer"},
		{"reviewer start worker", WorkflowTask, StageInReview, workerRev, WorkflowReviewerStart{WorkflowEventBase: revBase}, "in Workers"},
		{"reviewer start ok", WorkflowTask, StageInReview, dev, WorkflowReviewerStart{WorkflowEventBase: revBase}, "refused"},

		{"approve user epic stage", WorkflowEpic, StageLeadIntake, lead, WorkflowApprove{WorkflowEventBase: userBase}, "not allowed"},
		{"approve user epic moved", WorkflowEpic, StageInReview, lead, WorkflowApprove{WorkflowEventBase: userBase, Reviewed: map[string]string{"pr1": "old"}}, "PR moved"},
		{"approve user epic ok", WorkflowEpic, StageInReview, lead, WorkflowApprove{WorkflowEventBase: userBase}, "refused"},
		{"approve user task stage", WorkflowTask, StageDevReady, dev, WorkflowApprove{WorkflowEventBase: userBase}, "not allowed"},
		{"approve user task moved", WorkflowTask, StageInReview, prCtx, WorkflowApprove{WorkflowEventBase: userBase, Reviewed: map[string]string{"pr1": "old"}}, "PR moved"},
		{"approve user task ok", WorkflowTask, StageReviewing, dev, WorkflowApprove{WorkflowEventBase: userBase}, "refused"},
		{"approve user task unnamed commits", WorkflowTask, StageInReview, prCtx, WorkflowApprove{WorkflowEventBase: userBase}, "approve was refused"},
		{"approve agent epic", WorkflowEpic, StageInReview, lead, WorkflowApprove{WorkflowEventBase: leadBase}, "only the user"},
		{"approve agent task stage", WorkflowTask, StageInReview, dev, WorkflowApprove{WorkflowEventBase: revBase}, "not the recorded reviewer"},
		{"approve agent task reviewer", WorkflowTask, StageReviewing, dev, WorkflowApprove{WorkflowEventBase: devBase}, "not the recorded reviewer"},
		{"approve agent task worker", WorkflowTask, StageReviewing, workerRev, WorkflowApprove{WorkflowEventBase: revBase}, "in Workers"},
		{"approve agent task moved", WorkflowTask, StageReviewing, prCtx, WorkflowApprove{WorkflowEventBase: revBase, Reviewed: map[string]string{"pr1": "old"}}, "PR moved"},
		{"approve agent task ok", WorkflowTask, StageReviewing, prCtx, WorkflowApprove{WorkflowEventBase: revBase, Reviewed: map[string]string{"pr1": "h1", "pr2": "h2"}}, "refused"},

		{"changes user epic stage", WorkflowEpic, StageLeadWorking, lead, WorkflowRequestChanges{WorkflowEventBase: userBase}, "not allowed"},
		{"changes user epic ok", WorkflowEpic, StageInReview, lead, WorkflowRequestChanges{WorkflowEventBase: userBase}, "refused"},
		{"changes user task stage", WorkflowTask, StageDevWorking, dev, WorkflowRequestChanges{WorkflowEventBase: userBase}, "not allowed"},
		{"changes user task ok", WorkflowTask, StageInReview, dev, WorkflowRequestChanges{WorkflowEventBase: userBase}, "refused"},
		{"changes user approved reason", WorkflowTask, StageApproved, dev, WorkflowRequestChanges{WorkflowEventBase: userBase}, "needs a reason"},
		{"changes user approved ok", WorkflowTask, StageApproved, dev, WorkflowRequestChanges{WorkflowEventBase: userBase, Reason: "no"}, "refused"},
		{"changes agent epic", WorkflowEpic, StageInReview, lead, WorkflowRequestChanges{WorkflowEventBase: leadBase}, "only the user"},
		{"changes agent reviewing wrong", WorkflowTask, StageReviewing, dev, WorkflowRequestChanges{WorkflowEventBase: devBase}, "not the recorded reviewer"},
		{"changes agent reviewing worker", WorkflowTask, StageReviewing, workerRev, WorkflowRequestChanges{WorkflowEventBase: revBase}, "in Workers"},
		{"changes agent reviewing ok", WorkflowTask, StageReviewing, dev, WorkflowRequestChanges{WorkflowEventBase: revBase}, "refused"},
		{"changes agent approved wrong", WorkflowTask, StageApproved, dev, WorkflowRequestChanges{WorkflowEventBase: devBase}, "not the recorded lead"},
		{"changes agent approved reason", WorkflowTask, StageApproved, dev, WorkflowRequestChanges{WorkflowEventBase: leadBase}, "needs a reason"},
		{"changes agent approved ok", WorkflowTask, StageApproved, dev, WorkflowRequestChanges{WorkflowEventBase: leadBase, Reason: "no"}, "refused"},
		{"changes agent wrong stage", WorkflowTask, StageDevReady, dev, WorkflowRequestChanges{WorkflowEventBase: leadBase}, "not allowed"},

		{"done epic children", WorkflowEpic, StageApproved, &WorkflowCtx{Kind: WorkflowEpic, Lead: "lead", OpenChildren: []ident.TicketID{"2"}}, WorkflowMarkDone{WorkflowEventBase: userBase}, "open children"},
		{"done epic user", WorkflowEpic, StageApproved, lead, WorkflowMarkDone{WorkflowEventBase: userBase}, "refused"},
		{"done epic wrong", WorkflowEpic, StageApproved, lead, WorkflowMarkDone{WorkflowEventBase: devBase}, "not the recorded lead"},
		{"done epic lead stage", WorkflowEpic, StageLeadWorking, lead, WorkflowMarkDone{WorkflowEventBase: leadBase}, "not allowed"},
		{"done task user", WorkflowTask, StageDone, dev, WorkflowMarkDone{WorkflowEventBase: userBase}, "not allowed"},
		{"done task wrong lead", WorkflowTask, StageMerging, dev, WorkflowMarkDone{WorkflowEventBase: revBase}, "not the recorded lead"},
		{"done task lead started", WorkflowTask, StageDevReady, &WorkflowCtx{Kind: WorkflowTask, Lead: "lead", EverStarted: true}, WorkflowMarkDone{WorkflowEventBase: leadBase}, "already started"},
		{"done task lead ready ok", WorkflowTask, StageDevReady, &WorkflowCtx{Kind: WorkflowTask, Lead: "lead"}, WorkflowMarkDone{WorkflowEventBase: leadBase}, "refused"},
		{"done task lead approved prs", WorkflowTask, StageApproved, &WorkflowCtx{Kind: WorkflowTask, Lead: "lead", PRs: []PullRequest{{ID: "p"}}}, WorkflowMarkDone{WorkflowEventBase: leadBase}, "until they are merged"},
		{"done task lead approved nopr prs", WorkflowTask, StageApproved, &WorkflowCtx{Kind: WorkflowTask, Lead: "lead", NoPR: true, PRs: []PullRequest{{ID: "p"}}}, WorkflowMarkDone{WorkflowEventBase: leadBase}, "until they are merged"},
		{"done task lead approved ok", WorkflowTask, StageApproved, &WorkflowCtx{Kind: WorkflowTask, Lead: "lead", NoPR: true}, WorkflowMarkDone{WorkflowEventBase: leadBase}, "refused"},
		{"done task lead merging open", WorkflowTask, StageMerging, &WorkflowCtx{Kind: WorkflowTask, Lead: "lead", PRs: []PullRequest{{ID: "p"}}}, WorkflowMarkDone{WorkflowEventBase: leadBase}, "not all PRs"},
		{"done task lead merging reason", WorkflowTask, StageMerging, &WorkflowCtx{Kind: WorkflowTask, Lead: "lead", PRs: []PullRequest{{ID: "p", Merged: true}}, MergedWithoutReview: true}, WorkflowMarkDone{WorkflowEventBase: leadBase}, "needs a reason"},
		{"done task lead merging ok", WorkflowTask, StageMerging, &WorkflowCtx{Kind: WorkflowTask, Lead: "lead", PRs: []PullRequest{{ID: "p", Merged: true}}}, WorkflowMarkDone{WorkflowEventBase: leadBase}, "refused"},
		{"done task lead bad stage", WorkflowTask, StageDevWorking, &WorkflowCtx{Kind: WorkflowTask, Lead: "lead"}, WorkflowMarkDone{WorkflowEventBase: leadBase}, "not allowed"},
		{"done task system approved prs", WorkflowTask, StageApproved, &WorkflowCtx{Kind: WorkflowTask, PRs: []PullRequest{{ID: "p"}}}, WorkflowMarkDone{WorkflowEventBase: sysBase}, "until they are merged"},
		{"done task system approved ok", WorkflowTask, StageApproved, &WorkflowCtx{Kind: WorkflowTask, NoPR: true}, WorkflowMarkDone{WorkflowEventBase: sysBase}, "refused"},
		{"done task system merging open", WorkflowTask, StageMerging, &WorkflowCtx{Kind: WorkflowTask, PRs: []PullRequest{{ID: "p"}}}, WorkflowMarkDone{WorkflowEventBase: sysBase}, "not all PRs"},
		{"done task system merging noreview", WorkflowTask, StageMerging, &WorkflowCtx{Kind: WorkflowTask, PRs: []PullRequest{{ID: "p", Merged: true}}, MergedWithoutReview: true}, WorkflowMarkDone{WorkflowEventBase: sysBase}, "without review"},
		{"done task system merging ok", WorkflowTask, StageMerging, &WorkflowCtx{Kind: WorkflowTask, PRs: []PullRequest{{ID: "p", Merged: true}}}, WorkflowMarkDone{WorkflowEventBase: sysBase}, "refused"},
		{"done task system bad stage", WorkflowTask, StageDevWorking, &WorkflowCtx{Kind: WorkflowTask}, WorkflowMarkDone{WorkflowEventBase: sysBase}, "not allowed"},
		{"done task system with lead", WorkflowTask, StageMerging, dev, WorkflowMarkDone{WorkflowEventBase: sysBase}, "not the recorded lead"},

		{"cancel epic children", WorkflowEpic, StageApproved, &WorkflowCtx{Kind: WorkflowEpic, OpenChildren: []ident.TicketID{"2"}}, WorkflowCancel{WorkflowEventBase: userBase}, "WithChildren"},
		{"cancel epic user ok", WorkflowEpic, StageApproved, lead, WorkflowCancel{WorkflowEventBase: userBase}, "refused"},
		{"cancel epic agent", WorkflowEpic, StageApproved, lead, WorkflowCancel{WorkflowEventBase: leadBase}, "only the user"},
		{"cancel task user", WorkflowTask, StageDevWorking, dev, WorkflowCancel{WorkflowEventBase: userBase}, "refused"},
		{"cancel task wrong", WorkflowTask, StageDevWorking, dev, WorkflowCancel{WorkflowEventBase: revBase}, "not the recorded dev or lead"},
		{"cancel task ok", WorkflowTask, StageDevWorking, dev, WorkflowCancel{WorkflowEventBase: devBase}, "not allowed"},
		{"cancel task lead ok", WorkflowTask, StageDevWorking, &WorkflowCtx{Kind: WorkflowTask, Lead: "lead"}, WorkflowCancel{WorkflowEventBase: leadBase}, "not allowed"},

		{"reopen agent", WorkflowTask, StageDone, dev, WorkflowReopen{WorkflowEventBase: devBase}, "only the user"},
		{"reopen user", WorkflowTask, StageDone, dev, WorkflowReopen{WorkflowEventBase: userBase}, "not allowed"},

		{"appoint wrong actor", WorkflowTask, StageDevWorking, dev, WorkflowAppoint{WorkflowEventBase: userBase, Role: RoleDev, Agent: "dev2"}, "only the system"},
		{"appoint no agent", WorkflowTask, StageDevWorking, dev, WorkflowAppoint{WorkflowEventBase: sysBase, Role: RoleDev}, "needs an agent"},
		{"appoint reviewer worker", WorkflowTask, StageDevWorking, workerRev, WorkflowAppoint{WorkflowEventBase: sysBase, Role: RoleReviewer, Agent: "rev"}, "in Workers"},
		{"appoint bad role", WorkflowTask, StageDevWorking, dev, WorkflowAppoint{WorkflowEventBase: sysBase, Role: Role("wat"), Agent: "a"}, "unknown role"},
		{"appoint dev epic", WorkflowEpic, StageLeadWorking, lead, WorkflowAppoint{WorkflowEventBase: sysBase, Role: RoleDev, Agent: "a"}, "cannot appoint a dev"},
		{"appoint ok", WorkflowTask, StageDevWorking, dev, WorkflowAppoint{WorkflowEventBase: sysBase, Role: RoleDev, Agent: "dev2"}, "not allowed"},

		{"review prompt epic", WorkflowEpic, StageReviewing, lead, WorkflowReviewPrompt{WorkflowEventBase: sysBase, Agent: "rev", Count: 1}, "only for tasks"},
		{"review prompt user", WorkflowTask, StageReviewing, dev, WorkflowReviewPrompt{WorkflowEventBase: userBase, Agent: "rev", Count: 1}, "only the system"},
		{"review prompt missing", WorkflowTask, StageReviewing, dev, WorkflowReviewPrompt{WorkflowEventBase: sysBase}, "needs an agent and a positive count"},
		{"review prompt stage", WorkflowTask, StageDevReady, dev, WorkflowReviewPrompt{WorkflowEventBase: sysBase, Agent: "rev", Count: 1}, "not allowed"},
		{"review prompt other reviewer", WorkflowTask, StageReviewing, dev, WorkflowReviewPrompt{WorkflowEventBase: sysBase, Agent: "dev", Count: 1}, "not the recorded reviewer"},
		{"review prompt old count", WorkflowTask, StageReviewing, &WorkflowCtx{Kind: WorkflowTask, Lead: "lead", Dev: "dev", Reviewer: "rev", ReviewPromptAgent: "rev", ReviewPrompts: 2}, WorkflowReviewPrompt{WorkflowEventBase: sysBase, Agent: "rev", Count: 2}, "not past the recorded"},
		{"review prompt ok", WorkflowTask, StageReviewing, dev, WorkflowReviewPrompt{WorkflowEventBase: sysBase, Agent: "rev", Count: 1}, "was refused"},

		{"pr epic", WorkflowEpic, StageInReview, lead, WorkflowPRMerged{WorkflowEventBase: sysBase, PR: "pr1", Head: "h1"}, "tasks only"},
		{"pr wrong actor", WorkflowTask, StageInReview, prCtx, WorkflowPRMerged{WorkflowEventBase: userBase, PR: "pr1", Head: "h1"}, "only the system"},
		{"pr no head", WorkflowTask, StageInReview, prCtx, WorkflowPRMerged{WorkflowEventBase: sysBase, PR: "pr1"}, "needs a pr and head"},
		{"pr no pr", WorkflowTask, StageInReview, prCtx, WorkflowPRClosed{WorkflowEventBase: sysBase}, "needs a pr and head"},
		{"pr unknown", WorkflowTask, StageInReview, prCtx, WorkflowPRClosed{WorkflowEventBase: sysBase, PR: "nope"}, "not recorded"},
		{"pr already merged", WorkflowTask, StageInReview, &WorkflowCtx{Kind: WorkflowTask, PRs: []PullRequest{{ID: "pr1", Merged: true}}}, WorkflowPRClosed{WorkflowEventBase: sysBase, PR: "pr1"}, "already merged"},
		{"pr already closed", WorkflowTask, StageInReview, &WorkflowCtx{Kind: WorkflowTask, PRs: []PullRequest{{ID: "pr1", Closed: true}}}, WorkflowPRHeadMoved{WorkflowEventBase: sysBase, PR: "pr1", Head: "h2"}, "already merged"},
		{"pr head same", WorkflowTask, StageInReview, prCtx, WorkflowPRHeadMoved{WorkflowEventBase: sysBase, PR: "pr1", Head: "h1"}, "already has head"},
		{"pr head moved", WorkflowTask, StageInReview, prCtx, WorkflowPRHeadMoved{WorkflowEventBase: sysBase, PR: "pr1", Head: "h2"}, "not allowed"},
		{"pr merge done stage", WorkflowTask, StageDone, prCtx, WorkflowPRMerged{WorkflowEventBase: sysBase, PR: "pr1", Head: "h1"}, "not allowed in stage"},
		{"pr merge ok", WorkflowTask, StageInReview, &WorkflowCtx{Kind: WorkflowTask, PRs: []PullRequest{{ID: "pr1", Head: "h1"}}}, WorkflowPRMerged{WorkflowEventBase: sysBase, PR: "pr1", Head: "h1"}, "not allowed in stage"},
		{"pr close ok", WorkflowTask, StageInReview, prCtx, WorkflowPRClosed{WorkflowEventBase: sysBase, PR: "pr1"}, "close was refused"},
		{"pr opened epic", WorkflowEpic, StageInReview, lead, WorkflowPROpened{WorkflowEventBase: sysBase, PR: "pr9", Head: "h9"}, "epic has no pull request"},
		{"pr opened wrong actor", WorkflowTask, StageInReview, prCtx, WorkflowPROpened{WorkflowEventBase: userBase, PR: "pr9", Head: "h9"}, "only the system"},
		{"pr opened no id", WorkflowTask, StageInReview, prCtx, WorkflowPROpened{WorkflowEventBase: sysBase, Head: "h9"}, "needs an id and head"},
		{"pr opened known", WorkflowTask, StageInReview, prCtx, WorkflowPROpened{WorkflowEventBase: sysBase, PR: "pr1", Head: "h9"}, "already recorded"},
		{"pr opened bad stage", WorkflowTask, StageDevReady, prCtx, WorkflowPROpened{WorkflowEventBase: sysBase, PR: "pr9", Head: "h9"}, "not allowed in stage"},
		{"unknown event", WorkflowTask, StageDevReady, dev, unknownWorkflowEvent{who: userBase.Who, kind: WorkflowEventKind(99)}, "not allowed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := workflowRefusalReason(tc.kind, tc.stage, tc.c, tc.ev)
			assert.Contains(t, got, tc.reason)
		})
	}
}

func TestGuardsRefuseUnnamedApproveAndOpenedWithoutHead(t *testing.T) {
	t.Parallel()
	ctx := &WorkflowCtx{Kind: WorkflowTask, PRs: []PullRequest{{ID: "pr1", Head: "h1"}}}
	_, err := StepWorkflow(WorkflowTask, StageInReview, ctx.Clone(), WorkflowApprove{WorkflowEventBase: whyBase(ActorUser, "")})
	require.ErrorIs(t, err, ErrWorkflowRefused)
	_, err = StepWorkflow(WorkflowTask, StageInReview, ctx.Clone(), WorkflowPROpened{
		WorkflowEventBase: whyBase(ActorSystem, ""), PR: "", Head: "h2",
	})
	require.ErrorIs(t, err, ErrWorkflowRefused)
	_, err = StepWorkflow(WorkflowTask, StageInReview, ctx.Clone(), WorkflowPROpened{
		WorkflowEventBase: whyBase(ActorSystem, ""), PR: "pr2", Head: "h2",
	})
	require.NoError(t, err)
}

func TestStepWorkflowErrorsAndRefusals(t *testing.T) {
	t.Parallel()
	dev := &WorkflowCtx{Kind: WorkflowTask, Lead: "lead", Dev: "dev", Reviewer: "rev"}
	start := WorkflowStartWork{WorkflowEventBase: whyBase(ActorAgent, "dev")}
	_, err := StepWorkflow(WorkflowTask, StageDevReady, dev, nil)
	require.ErrorIs(t, err, ErrInvalid)
	_, err = StepWorkflow(WorkflowTask, StageDevReady, nil, start)
	require.ErrorIs(t, err, ErrInvalid)
	_, err = StepWorkflow(WorkflowKind("bad"), StageDevReady, dev, start)
	require.ErrorIs(t, err, ErrInvalid)
	_, err = StepWorkflow(WorkflowTask, Stage("bad"), dev, start)
	require.ErrorIs(t, err, ErrInvalid)

	step, err := StepWorkflow(WorkflowTask, StageDevReady, dev, start)
	require.NoError(t, err)
	assert.Equal(t, StageDevWorking, step.Stage)

	// An event with no transition in this stage is still a refusal with a reason.
	_, err = StepWorkflow(WorkflowTask, StageDone, dev, WorkflowStartWork{WorkflowEventBase: whyBase(ActorAgent, "dev")})
	require.ErrorIs(t, err, ErrWorkflowRefused)
	var ref *WorkflowRefusal
	require.ErrorAs(t, err, &ref)
	assert.Equal(t, StageDone, ref.Stage)
	assert.Equal(t, WorkflowEventStartWork, ref.Event)
	assert.Equal(t, ident.AgentID("dev"), ref.Caller.Agent)
	assert.Contains(t, ref.Reason, "not allowed")

	// A refused guard is also a refusal, preserving stage/event/caller/reason.
	_, err = StepWorkflow(WorkflowTask, StageDevReady, dev, WorkflowStartWork{WorkflowEventBase: whyBase(ActorAgent, "lead")})
	require.ErrorIs(t, err, ErrWorkflowRefused)
	assert.Contains(t, err.Error(), "not the recorded dev")

	assert.Contains(t, fireRefusalReason(errors.New("boom"), WorkflowTask, StageDevReady, dev, start), "boom")
	assert.Contains(t, fireRefusalReason(nil, WorkflowTask, StageDevReady, dev, start), "refused")
	for k := WorkflowEventStartWork; k <= WorkflowEventReviewPrompt; k++ {
		parsed, ok := ParseWorkflowEventKind(k.String())
		require.True(t, ok)
		assert.Equal(t, k, parsed)
	}
	_, ok := ParseWorkflowEventKind("nope")
	assert.False(t, ok)
	for _, k := range []ActorKind{ActorUser, ActorAgent, ActorSystem, ActorUnknown} {
		assert.NotEmpty(t, (&WorkflowRefusal{Caller: Actor{Kind: k}, Reason: "r"}).Error())
	}
	// An event that only the observer drops (ignore) still refuses.
	_, err = StepWorkflow(WorkflowTask, StageDone, dev, WorkflowStartWork{WorkflowEventBase: whyBase(ActorAgent, "dev")})
	require.ErrorIs(t, err, ErrWorkflowRefused)
	(&workflowDropObserver{}).Microstep(nil)
	(&workflowDropObserver{}).Dropped(nil)
	assert.True(t, withChildren(WorkflowCancel{WorkflowEventBase: whyBase(ActorUser, ""), WithChildren: true}))
}

func TestWorkflowValidation(t *testing.T) {
	t.Parallel()
	require.ErrorIs(t, CheckWorkflow(nil), ErrInvalid)
	require.ErrorIs(t, CheckWorkflow(&Workflow{}), ErrInvalid)
	require.ErrorIs(t, CheckWorkflow(&Workflow{Ticket: "1", Stage: StageDevReady, Ctx: WorkflowCtx{Kind: "bad"}}), ErrInvalid)
	require.ErrorIs(t, CheckWorkflow(&Workflow{Ticket: "1", Stage: StageDevReady, Ctx: WorkflowCtx{Kind: WorkflowEpic}}), ErrInvalid)
	require.NoError(t, CheckWorkflow(&Workflow{Ticket: "1", Stage: StageDevReady, Ctx: WorkflowCtx{Kind: WorkflowTask}}))

	require.ErrorIs(t, CheckWorkflowChange(nil), ErrInvalid)
	require.ErrorIs(t, CheckWorkflowChange(&WorkflowChange{}), ErrInvalid)
	require.ErrorIs(t, CheckWorkflowChange(&WorkflowChange{
		Event: unknownWorkflowEvent{kind: WorkflowEventKind(99)},
	}), ErrInvalid)
	ch := &WorkflowChange{
		Event:   WorkflowStartWork{WorkflowEventBase: whyBase(ActorAgent, "dev")},
		Message: &NewWorkflowMessage{Body: "  "},
	}
	require.ErrorIs(t, CheckWorkflowChange(ch), ErrInvalid)
	ch.Message = &NewWorkflowMessage{Body: "go"}
	require.NoError(t, CheckWorkflowChange(ch))
	assert.Equal(t, WorkflowMessageKindHandover, ch.Message.Kind)
	ch.Message = &NewWorkflowMessage{Kind: "outbox", Body: "go"}
	require.NoError(t, CheckWorkflowChange(ch))
	assert.Equal(t, "outbox", ch.Message.Kind)
	ch.Message = nil
	require.NoError(t, CheckWorkflowChange(ch))
}

func TestUnknownHeadRefusedUntilHeadMove(t *testing.T) {
	t.Parallel()
	ctx := taskBase()
	ctx.PRs = []PullRequest{{ID: "pr1"}}
	tm := machineAt(t, WorkflowTask, StageReviewing, ctx)
	refused(t, tm.fire(t, approve("rev", map[string]string{"pr1": "h1"})))
	got := allowed(t, tm.fire(t, moved("pr1", "h1")), StageReviewing)
	assert.Equal(t, "h1", got.ctx.PRs[0].Head)
	got = allowed(t, tm.fire(t, approve("rev", map[string]string{"pr1": "h1"})), StageApproved)
	assert.Equal(t, "h1", got.ctx.Approved["pr1"])

	ctx = taskBase()
	ctx.PRs = []PullRequest{{ID: "pr1"}}
	tm = machineAt(t, WorkflowTask, StageInReview, ctx)
	refused(t, tm.fire(t, approve("user", nil)))
	refused(t, tm.fire(t, approve("user", map[string]string{"pr1": "h1"})))
	got = allowed(t, tm.fire(t, moved("pr1", "h1")), StageInReview)
	assert.Equal(t, "h1", got.ctx.PRs[0].Head)
	refused(t, tm.fire(t, approve("user", nil)))
	refused(t, tm.fire(t, approve("user", map[string]string{"pr1": "h2"})))
	got = allowed(t, tm.fire(t, approve("user", map[string]string{"pr1": "h1"})), StageApproved)
	assert.Equal(t, "h1", got.ctx.Approved["pr1"])
}

func TestCheckWorkflowCaller(t *testing.T) {
	t.Parallel()
	ev := WorkflowReopen{WorkflowEventBase: whyBase(ActorUser, "")}
	require.ErrorIs(t, CheckWorkflowCaller(ident.Principal{}, "1", "", "", ev), ErrInvalidPrincipal)
	require.ErrorIs(t, CheckWorkflowCaller(ident.UserPrincipal(), "1", "", "", nil), ErrInvalid)
	require.NoError(t, CheckWorkflowCaller(ident.UserPrincipal(), "1", "", "", ev))
	agentEv := WorkflowReopen{WorkflowEventBase: whyBase(ActorAgent, "dev")}
	require.ErrorIs(t, CheckWorkflowCaller(ident.UserPrincipal(), "1", "", "", agentEv), ErrInvalidPrincipal)
	systemEv := WorkflowReopen{WorkflowEventBase: whyBase(ActorSystem, "")}
	require.NoError(t, CheckWorkflowCaller(ident.UserPrincipal(), "1", "", "", systemEv))
	dev := ident.AgentPrincipal("dev", "1")
	require.NoError(t, CheckWorkflowCaller(dev, "1", "", "", agentEv))
	require.ErrorIs(t, CheckWorkflowCaller(dev, "1", "", "", ev), ErrInvalidPrincipal)
	require.ErrorIs(t, CheckWorkflowCaller(dev, "1", "", "", systemEv), ErrInvalidPrincipal)
	require.ErrorIs(t, CheckWorkflowCaller(dev, "1", "", "", WorkflowReopen{WorkflowEventBase: whyBase(ActorAgent, "rev")}), ErrInvalidPrincipal)
	require.NoError(t, CheckWorkflowCaller(dev, "1", "1", "lead", agentEv))
	require.ErrorIs(t, CheckWorkflowCaller(dev, "2", "", "", agentEv), ErrInvalidPrincipal)
	lead := ident.AgentPrincipal("lead", "1")
	require.NoError(t, CheckWorkflowCaller(lead, "2", "1", "lead", WorkflowReopen{WorkflowEventBase: whyBase(ActorAgent, "lead")}))
	require.ErrorIs(t, CheckWorkflowCaller(lead, "2", "3", "lead", WorkflowReopen{WorkflowEventBase: whyBase(ActorAgent, "lead")}), ErrInvalidPrincipal)
	unknown := WorkflowReopen{WorkflowEventBase: WorkflowEventBase{Who: Actor{Kind: ActorUnknown}}}
	require.ErrorIs(t, CheckWorkflowCaller(dev, "1", "", "", unknown), ErrInvalidPrincipal)
	assert.Equal(t, "unknown", callerString(Actor{Kind: ActorUnknown}))
	assert.Equal(t, "user", callerString(Actor{Kind: ActorUser}))
	assert.Equal(t, "system", callerString(Actor{Kind: ActorSystem}))
	assert.Equal(t, "agent dev", callerString(Actor{Kind: ActorAgent, Agent: "dev"}))
}

func TestPREventFieldsFallback(t *testing.T) {
	t.Parallel()
	pr, head := prEventFields(WorkflowStartWork{WorkflowEventBase: whyBase(ActorUser, "")})
	assert.Empty(t, pr)
	assert.Empty(t, head)
}

func TestTicketStatusForStageAndUpdateGate(t *testing.T) {
	t.Parallel()
	for stage, want := range map[Stage]Status{
		StageDevReady: StatusOpen, StageLeadIntake: StatusOpen,
		StageDevWorking: StatusInProgress, StageLeadWorking: StatusInProgress,
		StageInReview: StatusInProgress, StageReviewing: StatusInProgress,
		StageChangesRequested: StatusInProgress, StageApproved: StatusInProgress, StageMerging: StatusInProgress,
		StageDone: StatusDone, StageCancelled: StatusCancelled,
	} {
		got, err := TicketStatusForStage(stage)
		require.NoError(t, err)
		assert.Equal(t, want, got, string(stage))
	}
	_, err := TicketStatusForStage(Stage("bogus"))
	require.ErrorIs(t, err, ErrInvalid)

	cur := &Ticket{ID: "1", Status: StatusInProgress}
	done, cancelled, open := StatusDone, StatusCancelled, StatusOpen
	require.NoError(t, CheckWorkflowUpdate(cur, nil))
	require.NoError(t, CheckWorkflowUpdate(cur, &TicketChange{}))
	require.NoError(t, CheckWorkflowUpdate(cur, &TicketChange{Status: &open}))
	for _, to := range []Status{done, cancelled} {
		err := CheckWorkflowUpdate(cur, &TicketChange{Status: &to})
		require.ErrorIs(t, err, ErrNotPermitted)
		assert.Contains(t, err.Error(), "ChangeWorkflow")
	}
	finished := &Ticket{ID: "2", Status: StatusDone}
	for _, to := range []Status{open, StatusInProgress, cancelled} {
		err := CheckWorkflowUpdate(finished, &TicketChange{Status: &to})
		require.ErrorIs(t, err, ErrNotPermitted)
		assert.Contains(t, err.Error(), "ChangeWorkflow")
	}

	for _, status := range []Status{StatusPreparing, StatusOpen} {
		got, err := NextWorkflowTicketStatus(status, StageDevWorking, StageDevReady, nil)
		require.NoError(t, err)
		assert.Equal(t, status, got, "waiting stage keeps %s", status)
	}
	disc, err := NextWorkflowTicketStatus(StatusDiscussion, StageInReview, StageApproved, nil)
	require.NoError(t, err)
	assert.Equal(t, StatusDiscussion, disc)
	disc, err = NextWorkflowTicketStatus(StatusDiscussion, StageInReview, StageDone, WorkflowMarkDone{WorkflowEventBase: whyBase(ActorUser, "")})
	require.NoError(t, err)
	assert.Equal(t, StatusDone, disc)
	blocked := &Ticket{ID: "3", Status: StatusOpen, BlockedBy: []TicketRef{{ID: "9"}}}
	require.ErrorIs(t, CheckWorkflowStatusBlockers(blocked, StatusInProgress), ErrBlocked)
	require.ErrorIs(t, CheckWorkflowStatusBlockers(blocked, StatusDone), ErrBlocked)
	require.NoError(t, CheckWorkflowStatusBlockers(blocked, StatusCancelled))
	_, _, err = PlanWorkflowStatus(blocked, StageDevReady, StageDevWorking, nil)
	require.ErrorIs(t, err, ErrBlocked)
	next, changed, err := PlanWorkflowStatus(&Ticket{ID: "4", Status: StatusOpen}, StageDevReady, StageDevWorking, nil)
	require.NoError(t, err)
	require.True(t, changed)
	assert.Equal(t, StatusInProgress, next.Status)
	_, changed, err = PlanWorkflowStatus(&Ticket{ID: "5", Status: StatusOpen}, StageDevReady, StageDevReady, nil)
	require.NoError(t, err)
	assert.False(t, changed)
	_, _, err = PlanWorkflowStatus(&Ticket{ID: "6", Status: StatusOpen}, StageDevReady, Stage("bogus"), nil)
	require.ErrorIs(t, err, ErrInvalid)

	discTicket := &Ticket{ID: "7", Status: StatusDiscussion}
	leadDone := WorkflowMarkDone{WorkflowEventBase: whyBase(ActorAgent, "lead")}
	_, _, err = PlanWorkflowStatus(discTicket, StageMerging, StageDone, leadDone)
	require.ErrorIs(t, err, ErrWorkflowRefused)
	assert.Contains(t, err.Error(), "waiting for the user's decision")
	_, _, err = PlanWorkflowStatus(discTicket, StageDevWorking, StageCancelled, WorkflowCancel{WorkflowEventBase: whyBase(ActorSystem, "")})
	require.ErrorIs(t, err, ErrWorkflowRefused)
	next, changed, err = PlanWorkflowStatus(discTicket, StageMerging, StageDone, WorkflowMarkDone{WorkflowEventBase: whyBase(ActorUser, "")})
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, StatusDone, next.Status)

	unknown := &WorkflowCtx{Kind: WorkflowTask, PRs: []PullRequest{{ID: "pr1"}}}
	why := userApproveReason(WorkflowTask, StageInReview, unknown, WorkflowApprove{WorkflowEventBase: whyBase(ActorUser, "")})
	assert.Contains(t, why, "head is unknown")
}

func TestCheckWorkflowProgress(t *testing.T) {
	t.Parallel()
	cur := &Ticket{ID: "1", ClaimedBy: "m1"}
	ok := &WorkflowProgress{DeliveredMessageID: 2, AppliedEffects: []string{"stop"}}
	require.ErrorIs(t, CheckWorkflowProgress(ident.Principal{}, cur, "m1", ok), ErrInvalidPrincipal)
	require.ErrorIs(t, CheckWorkflowProgress(ident.UserPrincipal(), cur, "m1", nil), ErrInvalid)
	require.ErrorIs(t, CheckWorkflowProgress(ident.UserPrincipal(), cur, "m1", &WorkflowProgress{DeliveredMessageID: -1}), ErrInvalid)
	require.ErrorIs(t, CheckWorkflowProgress(ident.UserPrincipal(), cur, "m1", &WorkflowProgress{AppliedEffects: []string{" "}}), ErrInvalid)
	require.ErrorIs(t, CheckWorkflowProgress(ident.UserPrincipal(), cur, "", ok), ErrInvalid)
	require.ErrorIs(t, CheckWorkflowProgress(ident.UserPrincipal(), &Ticket{ID: "1"}, "m1", ok), ErrClaimed)
	require.ErrorIs(t, CheckWorkflowProgress(ident.UserPrincipal(), cur, "m2", ok), ErrClaimed)
	require.NoError(t, CheckWorkflowProgress(ident.UserPrincipal(), cur, "m1", ok))

	loose := &Ticket{ID: "2"}
	require.NoError(t, CheckLocalWorkflowProgress(ident.UserPrincipal(), loose, "", ok))
	require.NoError(t, CheckLocalWorkflowProgress(ident.UserPrincipal(), loose, "m1", ok))
	require.NoError(t, CheckLocalWorkflowProgress(ident.UserPrincipal(), cur, "m1", ok))
	require.ErrorIs(t, CheckLocalWorkflowProgress(ident.UserPrincipal(), cur, "m2", ok), ErrClaimed)
	require.ErrorIs(t, CheckLocalWorkflowProgress(ident.Principal{}, loose, "", ok), ErrInvalidPrincipal)
}
