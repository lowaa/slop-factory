package tickets

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-statechart"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

type workflowMachine = statechart.Machine[Stage, WorkflowEventKind, WorkflowEvent, *WorkflowCtx, Effect]

type testMachine struct {
	m   *workflowMachine
	obs *dropRecorder
}

func machineAt(t *testing.T, kind WorkflowKind, stage Stage, ctx *WorkflowCtx) *testMachine {
	t.Helper()
	def, err := WorkflowDefinition(kind)
	require.NoError(t, err)
	snap, err := def.Complete(&statechart.Snapshot[Stage]{Leaves: []Stage{stage}})
	require.NoError(t, err)
	obs := &dropRecorder{}
	m, err := def.Restore(ctx.Clone(), snap, &statechart.Options[Stage, WorkflowEvent]{Observer: obs})
	require.NoError(t, err)
	return &testMachine{m: m, obs: obs}
}

func (tm *testMachine) fire(t *testing.T, ev WorkflowEvent) fired {
	t.Helper()
	tm.obs.drops = nil
	res, err := tm.m.Fire(context.Background(), ev)
	require.NoError(t, err)
	require.Empty(t, res.Unprocessed)
	require.LessOrEqual(t, len(tm.obs.drops), 1)
	leaves := tm.m.Configuration()
	require.Len(t, leaves, 1)
	return fired{stage: leaves[0], ctx: tm.m.Context(), effects: res.Effects, dropped: len(tm.obs.drops) > 0}
}

func allowed(t *testing.T, got fired, stage Stage) fired {
	t.Helper()
	require.False(t, got.dropped, "event was refused")
	require.Equal(t, stage, got.stage)
	return got
}

func refused(t *testing.T, got fired) {
	t.Helper()
	assert.True(t, got.dropped, "event was not refused")
}

var (
	userActor   = Actor{Kind: ActorUser}
	systemActor = Actor{Kind: ActorSystem}
)

func actorFor(who string) Actor {
	switch who {
	case "user":
		return userActor
	case "system":
		return systemActor
	case "other":
		return Actor{Kind: ActorAgent, Agent: "other1"}
	case "dev":
		return Actor{Kind: ActorAgent, Agent: "dev1"}
	case "reviewer", "rev":
		return Actor{Kind: ActorAgent, Agent: "rev1"}
	case "lead":
		return Actor{Kind: ActorAgent, Agent: "lead1"}
	default:
		return Actor{Kind: ActorAgent, Agent: ident.AgentID(who)}
	}
}

func base(who string) WorkflowEventBase    { return WorkflowEventBase{Who: actorFor(who)} }
func startEv(who string) WorkflowStartWork { return WorkflowStartWork{base(who)} }
func submitPRs(who string, prs ...PullRequest) WorkflowSubmit {
	return WorkflowSubmit{WorkflowEventBase: base(who), PRs: prs}
}
func submitNoPR(who, reason string, reported, commits bool) WorkflowSubmit {
	return WorkflowSubmit{WorkflowEventBase: base(who), NoPRReason: reason, ReportedPR: reported, CommitsOnBranch: commits}
}
func revStart(who string) WorkflowReviewerStart { return WorkflowReviewerStart{base(who)} }
func approve(who string, reviewed map[string]string) WorkflowApprove {
	return WorkflowApprove{WorkflowEventBase: base(who), Reviewed: reviewed}
}
func changes(who, reason string) WorkflowRequestChanges {
	return WorkflowRequestChanges{WorkflowEventBase: base(who), Reason: reason}
}
func done(who, reason string) WorkflowMarkDone {
	return WorkflowMarkDone{WorkflowEventBase: base(who), Reason: reason}
}
func cancel(who string, withChildren bool) WorkflowCancel {
	return WorkflowCancel{WorkflowEventBase: base(who), WithChildren: withChildren}
}
func reopen(who string) WorkflowReopen { return WorkflowReopen{base(who)} }
func merged(pr, head string) WorkflowPRMerged {
	return WorkflowPRMerged{WorkflowEventBase: base("system"), PR: pr, Head: head}
}
func moved(pr, head string) WorkflowPRHeadMoved {
	return WorkflowPRHeadMoved{WorkflowEventBase: base("system"), PR: pr, Head: head}
}
func closed(pr string) WorkflowPRClosed {
	return WorkflowPRClosed{WorkflowEventBase: base("system"), PR: pr}
}
func appoint(role Role, id ident.AgentID) WorkflowAppoint {
	return WorkflowAppoint{WorkflowEventBase: base("system"), Role: role, Agent: id}
}

func taskBase() *WorkflowCtx {
	return &WorkflowCtx{
		Kind: WorkflowTask, Lead: "lead1", Dev: "dev1", Reviewer: "rev1",
		Workers: []ident.AgentID{"dev1"}, PRs: []PullRequest{{ID: "pr1", Head: "h1"}},
	}
}
func epicBase() *WorkflowCtx { return &WorkflowCtx{Kind: WorkflowEpic, Lead: "lead1"} }

func TestChartsStartAtTheirInitialStage(t *testing.T) {
	for kind, want := range map[WorkflowKind]Stage{WorkflowTask: StageDevReady, WorkflowEpic: StageLeadIntake} {
		def, err := WorkflowDefinition(kind)
		require.NoError(t, err)
		ctx := taskBase()
		if kind == WorkflowEpic {
			ctx = epicBase()
		}
		m := def.New(ctx, nil)
		_, err = m.Start(context.Background(), startEv("user"))
		require.NoError(t, err)
		assert.Equal(t, []Stage{want}, m.Configuration())
	}
	_, err := WorkflowDefinition("mystery")
	require.Error(t, err)
	assert.Equal(t, "unknown", WorkflowEventKind(99).String())
}

func TestNoPRFlowNeedsReviewAndAClose(t *testing.T) {
	tm := machineAt(t, WorkflowTask, StageDevReady, &WorkflowCtx{Kind: WorkflowTask, Lead: "lead1", Dev: "dev1", Reviewer: "rev1"})
	got := allowed(t, tm.fire(t, startEv("dev")), StageDevWorking)
	assert.True(t, got.ctx.EverStarted)
	assert.Contains(t, got.ctx.Workers, ident.AgentID("dev1"))
	got = allowed(t, tm.fire(t, submitNoPR("dev", "docs only", false, false)), StageInReview)
	assert.True(t, got.ctx.NoPR)
	assert.Nil(t, got.ctx.PRs)
	allowed(t, tm.fire(t, revStart("rev")), StageReviewing)
	got = allowed(t, tm.fire(t, approve("rev", nil)), StageApproved)
	assert.Nil(t, got.ctx.Approved)
	got = allowed(t, tm.fire(t, done("lead", "")), StageDone)
	assert.Contains(t, got.effects, EffectStopLiveAgents)
}

func TestReviewerCannotApproveOwnOrMovedWork(t *testing.T) {
	tm := machineAt(t, WorkflowTask, StageReviewing, taskBase())
	refused(t, tm.fire(t, approve("rev", map[string]string{"pr1": "old"})))

	for _, mutate := range []func(*WorkflowCtx){
		func(c *WorkflowCtx) { c.Workers = []ident.AgentID{"dev1", "rev1"} },
		func(c *WorkflowCtx) {
			c.Workers = []ident.AgentID{"dev1", "lead1"}
			c.Reviewer = "lead1"
		},
	} {
		ctx := taskBase()
		mutate(ctx)
		tm = machineAt(t, WorkflowTask, StageReviewing, ctx)
		who := "rev"
		if ctx.Reviewer == "lead1" {
			who = "lead"
		}
		refused(t, tm.fire(t, approve(who, map[string]string{"pr1": "h1"})))
	}
}

func TestCommitsAfterApprovalGoBackToReview(t *testing.T) {
	ctx := taskBase()
	ctx.Approved = map[string]string{"pr1": "h1"}
	tm := machineAt(t, WorkflowTask, StageApproved, ctx)
	got := allowed(t, tm.fire(t, moved("pr1", "h2")), StageInReview)
	assert.Nil(t, got.ctx.Approved)
	assert.Equal(t, "h2", got.ctx.PRs[0].Head)
	allowed(t, tm.fire(t, revStart("rev")), StageReviewing)
	refused(t, tm.fire(t, approve("rev", map[string]string{"pr1": "h1"})))
	got = allowed(t, tm.fire(t, approve("rev", map[string]string{"pr1": "h2"})), StageApproved)
	assert.Equal(t, map[string]string{"pr1": "h2"}, got.ctx.Approved)
}

func TestMergeChecksApprovedCommitAndTellsUser(t *testing.T) {
	ctx := taskBase()
	ctx.Approved = map[string]string{"pr1": "h1"}
	got := allowed(t, machineAt(t, WorkflowTask, StageApproved, ctx).fire(t, merged("pr1", "h1")), StageMerging)
	assert.False(t, got.ctx.MergedWithoutReview)
	assert.NotContains(t, got.effects, EffectTellUserMergedWithoutReview)

	ctx = taskBase()
	ctx.Approved = map[string]string{"pr1": "old"}
	got = allowed(t, machineAt(t, WorkflowTask, StageApproved, ctx).fire(t, merged("pr1", "h1")), StageMerging)
	assert.True(t, got.ctx.MergedWithoutReview)
	assert.Contains(t, got.effects, EffectTellUserMergedWithoutReview)

	got = allowed(t, machineAt(t, WorkflowTask, StageDevWorking, taskBase()).fire(t, merged("pr1", "h1")), StageMerging)
	assert.True(t, got.ctx.MergedWithoutReview)
	assert.Contains(t, got.effects, EffectTellUserMergedWithoutReview)

	ctx = taskBase()
	ctx.PRs = []PullRequest{{ID: "pr1", Head: "h1", Merged: true, MergedHead: "h1"}}
	ctx.MergedWithoutReview = true
	tm := machineAt(t, WorkflowTask, StageMerging, ctx)
	refused(t, tm.fire(t, done("lead", "")))
	refused(t, tm.fire(t, done("system", "")))
	allowed(t, tm.fire(t, done("lead", "merged by hand")), StageDone)
	allowed(t, machineAt(t, WorkflowTask, StageMerging, ctx).fire(t, done("user", "")), StageDone)
}

func TestMultiplePRsAllReviewedAndMerged(t *testing.T) {
	ctx := &WorkflowCtx{Kind: WorkflowTask, Lead: "lead1", Dev: "dev1", Reviewer: "rev1", Workers: []ident.AgentID{"dev1"}}
	tm := machineAt(t, WorkflowTask, StageDevWorking, ctx)
	allowed(t, tm.fire(t, submitPRs("dev", PullRequest{ID: "pr1", Head: "h1"}, PullRequest{ID: "pr2", Head: "h2"})), StageInReview)
	allowed(t, tm.fire(t, revStart("rev")), StageReviewing)
	refused(t, tm.fire(t, approve("rev", map[string]string{"pr1": "h1"})))
	allowed(t, tm.fire(t, approve("rev", map[string]string{"pr1": "h1", "pr2": "h2"})), StageApproved)
	got := allowed(t, tm.fire(t, merged("pr1", "h1")), StageApproved)
	assert.False(t, got.ctx.MergedWithoutReview)
	got = allowed(t, tm.fire(t, merged("pr2", "h2")), StageMerging)
	assert.False(t, got.ctx.MergedWithoutReview)
	assert.NotContains(t, got.effects, EffectTellUserMergedWithoutReview)

	ctx = &WorkflowCtx{
		Kind: WorkflowTask, Lead: "lead1", Dev: "dev1", Reviewer: "rev1", Workers: []ident.AgentID{"dev1"},
		PRs: []PullRequest{{ID: "pr1", Head: "h1"}, {ID: "pr2", Head: "h2"}},
	}
	tm = machineAt(t, WorkflowTask, StageDevWorking, ctx)
	got = allowed(t, tm.fire(t, merged("pr1", "h1")), StageDevWorking)
	assert.True(t, got.ctx.MergedWithoutReview)
	assert.Contains(t, got.effects, EffectTellUserMergedWithoutReview)
	got = allowed(t, tm.fire(t, merged("pr2", "h2")), StageMerging)
	assert.Contains(t, got.effects, EffectTellUserMergedWithoutReview)
}

func TestClosedPRAndChangesRequestedClearApproval(t *testing.T) {
	ctx := taskBase()
	ctx.Approved = map[string]string{"pr1": "h1"}
	got := allowed(t, machineAt(t, WorkflowTask, StageApproved, ctx).fire(t, closed("pr1")), StageChangesRequested)
	assert.Nil(t, got.ctx.Approved)
	assert.True(t, got.ctx.PRs[0].Closed)
	assert.Contains(t, got.effects, EffectTellOwnerPRClosed)

	tm := machineAt(t, WorkflowTask, StageApproved, ctx)
	refused(t, tm.fire(t, changes("user", "")))
	got = allowed(t, tm.fire(t, changes("user", "conflict")), StageChangesRequested)
	assert.Nil(t, got.ctx.Approved)

	tm = machineAt(t, WorkflowTask, StageReviewing, ctx)
	refused(t, tm.fire(t, changes("dev", "why")))
	allowed(t, tm.fire(t, changes("rev", "why")), StageChangesRequested)
}

func TestReopenStartsNewRoundAndKeepsHistory(t *testing.T) {
	ctx := taskBase()
	ctx.Workers = []ident.AgentID{"dev1", "lead1"}
	ctx.EverStarted = true
	ctx.Approved = map[string]string{"pr1": "h1"}
	ctx.PRs = []PullRequest{{ID: "pr1", Head: "h1", Merged: true, MergedHead: "h1"}}
	ctx.MergedWithoutReview = true
	tm := machineAt(t, WorkflowTask, StageDone, ctx)
	refused(t, tm.fire(t, reopen("lead")))
	got := allowed(t, tm.fire(t, reopen("user")), StageDevReady)
	assert.Empty(t, got.ctx.Reviewer)
	assert.Nil(t, got.ctx.PRs)
	assert.Nil(t, got.ctx.Approved)
	assert.False(t, got.ctx.NoPR)
	assert.False(t, got.ctx.MergedWithoutReview)
	assert.Equal(t, []ident.AgentID{"dev1", "lead1"}, got.ctx.Workers)
	assert.True(t, got.ctx.EverStarted)
	assert.Equal(t, ident.AgentID("lead1"), got.ctx.Lead)
	assert.Equal(t, ident.AgentID("dev1"), got.ctx.Dev)
	refused(t, tm.fire(t, done("lead", "")))
}

func TestAppointMovesOwnerAndKeepsWorkerSet(t *testing.T) {
	ctx := &WorkflowCtx{Kind: WorkflowTask, Lead: "lead1", Dev: "dev1", Workers: []ident.AgentID{"dev1"}}
	tm := machineAt(t, WorkflowTask, StageDevWorking, ctx)
	refused(t, tm.fire(t, WorkflowAppoint{WorkflowEventBase: base("user"), Role: RoleDev, Agent: "dev2"}))
	got := allowed(t, tm.fire(t, appoint(RoleDev, "dev2")), StageDevWorking)
	assert.Equal(t, ident.AgentID("dev2"), got.ctx.Dev)
	assert.Equal(t, []ident.AgentID{"dev1", "dev2"}, got.ctx.Workers, "an appointed dev is working from then")
	refused(t, tm.fire(t, submitPRs("dev", PullRequest{ID: "pr1", Head: "h1"})))
	got = allowed(t, tm.fire(t, submitPRs("dev2", PullRequest{ID: "pr1", Head: "h1"})), StageInReview)
	assert.Equal(t, []ident.AgentID{"dev1", "dev2"}, got.ctx.Workers)
	got = allowed(t, tm.fire(t, appoint(RoleReviewer, "rev2")), StageInReview)
	assert.Equal(t, ident.AgentID("rev2"), got.ctx.Reviewer)
	refused(t, tm.fire(t, revStart("rev")))
	allowed(t, tm.fire(t, revStart("rev2")), StageReviewing)
}

func TestEPICNeedsPersonAndNoOpenChildren(t *testing.T) {
	tm := machineAt(t, WorkflowEpic, StageLeadIntake, epicBase())
	allowed(t, tm.fire(t, startEv("lead")), StageLeadWorking)
	allowed(t, tm.fire(t, submitPRs("lead")), StageInReview)
	refused(t, tm.fire(t, approve("lead", nil)))
	allowed(t, tm.fire(t, approve("user", nil)), StageApproved)

	ctx := epicBase()
	ctx.OpenChildren = []ident.TicketID{"t1"}
	tm = machineAt(t, WorkflowEpic, StageApproved, ctx)
	refused(t, tm.fire(t, done("lead", "")))
	refused(t, tm.fire(t, cancel("user", false)))
	got := allowed(t, tm.fire(t, cancel("user", true)), StageCancelled)
	assert.Empty(t, got.ctx.OpenChildren)
	assert.Contains(t, got.effects, EffectCancelChildren)

	allowed(t, machineAt(t, WorkflowEpic, StageApproved, epicBase()).fire(t, done("lead", "")), StageDone)
}

func TestNoPRSubmitRefusesHiddenWork(t *testing.T) {
	for _, ev := range []WorkflowSubmit{
		submitNoPR("dev", "why", true, false),
		submitNoPR("dev", "why", false, true),
		submitNoPR("dev", "", false, false),
		{WorkflowEventBase: base("dev"), NoPRReason: "why", PRs: []PullRequest{{ID: "pr1", Head: "h1"}}},
	} {
		tm := machineAt(t, WorkflowTask, StageDevWorking, &WorkflowCtx{Kind: WorkflowTask, Lead: "lead1", Dev: "dev1"})
		refused(t, tm.fire(t, ev))
	}
	ctx := &WorkflowCtx{Kind: WorkflowTask, Lead: "lead1", Dev: "dev1", PRs: []PullRequest{{ID: "pr1", Head: "h1"}}}
	refused(t, machineAt(t, WorkflowTask, StageDevWorking, ctx).fire(t, submitNoPR("dev", "why", false, false)))
}

func TestClosedEnoughRefusals(t *testing.T) {
	ctx := taskBase()
	ctx.EverStarted = true
	refused(t, machineAt(t, WorkflowTask, StageDevReady, ctx).fire(t, done("lead", "")))
	refused(t, machineAt(t, WorkflowTask, StageApproved, taskBase()).fire(t, done("lead", "")))
	ctx = taskBase()
	ctx.Lead = ""
	refused(t, machineAt(t, WorkflowTask, StageMerging, ctx).fire(t, done("system", "")))
	refused(t, machineAt(t, WorkflowEpic, StageLeadIntake, epicBase()).fire(t, appoint(RoleDev, "dev1")))
	refused(t, machineAt(t, WorkflowEpic, StageLeadIntake, epicBase()).fire(t, appoint(RoleReviewer, "rev1")))
	ctx = taskBase()
	ctx.Reviewer = "rev2"
	refused(t, machineAt(t, WorkflowTask, StageInReview, ctx).fire(t, revStart("rev")))
	ctx.Workers = []ident.AgentID{"dev1", "rev1"}
	refused(t, machineAt(t, WorkflowTask, StageInReview, ctx).fire(t, revStart("rev")))
	ctx.Reviewer = ""
	refused(t, machineAt(t, WorkflowTask, StageInReview, ctx).fire(t, revStart("rev")))
	ctx = taskBase()
	ctx.Workers = []ident.AgentID{"dev1", "rev1"}
	refused(t, machineAt(t, WorkflowTask, StageReviewing, ctx).fire(t, changes("rev", "why")))
	ctx = taskBase()
	ctx.Approved = map[string]string{"pr1": "h1"}
	refused(t, machineAt(t, WorkflowTask, StageApproved, ctx).fire(t, changes("lead", "")))
	ctx = epicBase()
	ctx.OpenChildren = []ident.TicketID{"t1"}
	refused(t, machineAt(t, WorkflowEpic, StageApproved, ctx).fire(t, done("user", "")))
	ctx = taskBase()
	ctx.Dev = ""
	refused(t, machineAt(t, WorkflowTask, StageDevReady, ctx).fire(t, startEv("dev")))
}

func TestWorkflowEdgeRefusals(t *testing.T) {
	// Invalid PR lists on submit.
	for _, prs := range [][]PullRequest{
		{{ID: "", Head: "h1"}},
		{{ID: "pr1", Head: ""}},
		{{ID: "pr1", Head: "h1"}, {ID: "pr1", Head: "h2"}},
	} {
		ctx := &WorkflowCtx{Kind: WorkflowTask, Lead: "lead1", Dev: "dev1"}
		refused(t, machineAt(t, WorkflowTask, StageDevWorking, ctx).fire(t, submitPRs("dev", prs...)))
	}

	// A hand merge with no known PRs records the PR and flags it.
	ctx := &WorkflowCtx{Kind: WorkflowTask, Lead: "lead1", Dev: "dev1"}
	got := allowed(t, machineAt(t, WorkflowTask, StageDevReady, ctx).fire(t, merged("pr9", "h9")), StageMerging)
	require.True(t, got.ctx.MergedWithoutReview)
	require.Len(t, got.ctx.PRs, 1)
	assert.Contains(t, got.effects, EffectTellUserMergedWithoutReview)

	// PR events need a known PR and a head.
	tm := machineAt(t, WorkflowTask, StageInReview, taskBase())
	refused(t, tm.fire(t, WorkflowPRHeadMoved{WorkflowEventBase: base("system"), PR: "nope", Head: "h2"}))
	refused(t, tm.fire(t, WorkflowPRClosed{WorkflowEventBase: base("system"), PR: "nope"}))
	refused(t, tm.fire(t, WorkflowPRHeadMoved{WorkflowEventBase: base("system"), PR: "pr1", Head: ""}))
	refused(t, tm.fire(t, WorkflowPRClosed{WorkflowEventBase: base("system")}))
	refused(t, tm.fire(t, WorkflowPRMerged{WorkflowEventBase: base("system"), PR: "pr1", Head: ""}))
	refused(t, machineAt(t, WorkflowTask, StageDevWorking, taskBase()).fire(t, moved("pr1", "h2")))
	ctxMerged := taskBase()
	ctxMerged.PRs[0].Merged = true
	refused(t, machineAt(t, WorkflowTask, StageInReview, ctxMerged).fire(t, merged("pr1", "h1")))
	ctxClosed := taskBase()
	ctxClosed.PRs[0].Closed = true
	refused(t, machineAt(t, WorkflowTask, StageInReview, ctxClosed).fire(t, closed("pr1")))

	// Merging close with no PRs is refused for a lead/system.
	ctx = taskBase()
	ctx.PRs = nil
	refused(t, machineAt(t, WorkflowTask, StageMerging, ctx).fire(t, done("lead", "")))
	ctx.Lead = ""
	refused(t, machineAt(t, WorkflowTask, StageMerging, ctx).fire(t, done("system", "")))

	// Appoint needs a valid role and agent.
	tm = machineAt(t, WorkflowTask, StageDevWorking, taskBase())
	refused(t, tm.fire(t, appoint(RoleDev, "")))
	refused(t, tm.fire(t, appoint(Role("bogus"), "dev2")))

	// A no-PR reviewer verdict must not name commits.
	ctx = &WorkflowCtx{Kind: WorkflowTask, Lead: "lead1", Dev: "dev1", Reviewer: "rev1", Workers: []ident.AgentID{"dev1"}, NoPR: true}
	tm = machineAt(t, WorkflowTask, StageReviewing, ctx)
	refused(t, tm.fire(t, approve("rev", map[string]string{"pr1": "h1"})))
}

func TestPartialMergeResubmitKeepsMergedPRs(t *testing.T) {
	ctx := taskBase()
	ctx.PRs = []PullRequest{{ID: "pr1", Head: "h1"}, {ID: "pr2", Head: "h2"}}
	ctx.Approved = map[string]string{"pr1": "h1", "pr2": "h2"}
	tm := machineAt(t, WorkflowTask, StageApproved, ctx)
	got := allowed(t, tm.fire(t, merged("pr1", "h1")), StageApproved)
	assert.True(t, got.ctx.PRs[0].Merged)
	allowed(t, tm.fire(t, changes("user", "fix pr2")), StageChangesRequested)
	allowed(t, tm.fire(t, startEv("dev")), StageDevWorking)
	got = allowed(t, tm.fire(t, submitPRs("dev", PullRequest{ID: "pr2", Head: "h2"})), StageInReview)
	require.Len(t, got.ctx.PRs, 2, "a merged PR carried forward even when omitted")
	for _, pr := range got.ctx.PRs {
		if pr.ID == "pr1" {
			assert.True(t, pr.Merged)
			assert.Equal(t, "h1", pr.MergedHead)
		}
	}
	allowed(t, tm.fire(t, revStart("rev")), StageReviewing)
	got = allowed(t, tm.fire(t, approve("rev", map[string]string{"pr2": "h2"})), StageApproved)
	assert.Equal(t, map[string]string{"pr1": "h1", "pr2": "h2"}, got.ctx.Approved)
	got = allowed(t, tm.fire(t, merged("pr2", "h2")), StageMerging)
	assert.False(t, got.ctx.MergedWithoutReview)

	// Naming the merged PR again on resubmit keeps it merged and still reaches merging.
	ctx = taskBase()
	ctx.PRs = []PullRequest{{ID: "pr1", Head: "h1"}, {ID: "pr2", Head: "h2"}}
	ctx.Approved = map[string]string{"pr1": "h1", "pr2": "h2"}
	tm = machineAt(t, WorkflowTask, StageApproved, ctx)
	allowed(t, tm.fire(t, merged("pr1", "h1")), StageApproved)
	allowed(t, tm.fire(t, changes("user", "fix pr2")), StageChangesRequested)
	allowed(t, tm.fire(t, startEv("dev")), StageDevWorking)
	got = allowed(t, tm.fire(t, submitPRs("dev", PullRequest{ID: "pr1", Head: "h1"}, PullRequest{ID: "pr2", Head: "h2"})), StageInReview)
	assert.True(t, got.ctx.PRs[0].Merged, "naming a merged PR again keeps it merged")
	allowed(t, tm.fire(t, revStart("rev")), StageReviewing)
	allowed(t, tm.fire(t, approve("rev", map[string]string{"pr1": "h1", "pr2": "h2"})), StageApproved)
	got = allowed(t, tm.fire(t, merged("pr2", "h2")), StageMerging)
	assert.False(t, got.ctx.MergedWithoutReview)

	// All PRs were already merged: approval goes straight to merging, and closing keeps the usual rules.
	ctx = taskBase()
	ctx.PRs = []PullRequest{{ID: "pr1", Head: "h1"}, {ID: "pr2", Head: "h2"}}
	ctx.Approved = map[string]string{"pr1": "h1", "pr2": "h2"}
	tm = machineAt(t, WorkflowTask, StageApproved, ctx)
	allowed(t, tm.fire(t, merged("pr1", "h1")), StageApproved)
	allowed(t, tm.fire(t, closed("pr2")), StageChangesRequested)
	allowed(t, tm.fire(t, startEv("dev")), StageDevWorking)
	got = allowed(t, tm.fire(t, submitPRs("dev", PullRequest{ID: "pr1", Head: "h1"})), StageInReview)
	assert.True(t, got.ctx.PRs[0].Merged)
	got = allowed(t, tm.fire(t, approve("user", map[string]string{"pr1": "h1"})), StageMerging)
	assert.False(t, got.ctx.MergedWithoutReview)
	allowed(t, tm.fire(t, done("lead", "")), StageDone)

	// An unapproved merge still flags the ticket when an all-merged approval lands in merging.
	ctx = taskBase()
	ctx.Lead = ""
	ctx.PRs = []PullRequest{{ID: "pr1", Head: "h1", Merged: true, MergedHead: "h1"}}
	ctx.MergedWithoutReview = true
	tm = machineAt(t, WorkflowTask, StageInReview, ctx)
	got = allowed(t, tm.fire(t, approve("user", map[string]string{"pr1": "h1"})), StageMerging)
	assert.True(t, got.ctx.MergedWithoutReview)
	refused(t, tm.fire(t, done("system", "")))
	allowed(t, tm.fire(t, done("user", "")), StageDone)
}

func TestApproveNamesKnownCommits(t *testing.T) {
	tm := machineAt(t, WorkflowTask, StageReviewing, taskBase())
	refused(t, tm.fire(t, approve("rev", map[string]string{"ghost": "h1"})))
	refused(t, tm.fire(t, approve("rev", map[string]string{"pr1": ""})))

	ctx := taskBase()
	ctx.PRs = []PullRequest{{ID: "pr1", Head: "h1", Merged: true, MergedHead: "h1"}, {ID: "pr2", Head: "h2"}}
	tm = machineAt(t, WorkflowTask, StageReviewing, ctx)
	refused(t, tm.fire(t, approve("rev", map[string]string{"pr1": "wrong", "pr2": "h2"})))
	allowed(t, tm.fire(t, approve("rev", map[string]string{"pr1": "h1", "pr2": "h2"})), StageApproved)
}

func TestUserApprovalHeldToNamedCommits(t *testing.T) {
	tm := machineAt(t, WorkflowTask, StageInReview, taskBase())
	refused(t, tm.fire(t, approve("user", map[string]string{"pr1": "old"})))
	got := allowed(t, tm.fire(t, approve("user", map[string]string{"pr1": "h1"})), StageApproved)
	assert.Equal(t, map[string]string{"pr1": "h1"}, got.ctx.Approved)

	tm = machineAt(t, WorkflowTask, StageInReview, taskBase())
	refused(t, tm.fire(t, approve("user", nil)))
	got = allowed(t, tm.fire(t, approve("user", map[string]string{"pr1": "h1"})), StageApproved)
	assert.Equal(t, map[string]string{"pr1": "h1"}, got.ctx.Approved)
}

func TestWorkflowCtxCloneIsDeep(t *testing.T) {
	ctx := &WorkflowCtx{Kind: WorkflowTask, Lead: "lead1", Dev: "dev1", Reviewer: "rev1",
		Workers: []ident.AgentID{"dev1"}, EverStarted: true,
		PRs: []PullRequest{{ID: "pr1", Head: "h1"}}, Approved: map[string]string{"pr1": "h1"},
		OpenChildren: []ident.TicketID{"t1"}}
	clone := ctx.Clone()
	require.Equal(t, ctx, clone)
	clone.Workers[0], clone.PRs[0].Head, clone.Approved["pr1"], clone.OpenChildren[0] = "x", "x", "x", "x"
	require.Equal(t, []ident.AgentID{"dev1"}, ctx.Workers)
	require.Equal(t, "h1", ctx.PRs[0].Head)
	require.Equal(t, "h1", ctx.Approved["pr1"])
	require.Equal(t, []ident.TicketID{"t1"}, ctx.OpenChildren)
	var nilCtx *WorkflowCtx
	require.NotNil(t, nilCtx.Clone())
}
