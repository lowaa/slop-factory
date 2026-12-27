package agents

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/briefing"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestWorkflowHelperBranches(t *testing.T) {
	t.Parallel()
	assert.True(t, inReviewStage(tickets.StageInReview))
	assert.False(t, inReviewStage(tickets.StageApproved))
	_ = briefing.RoleLead
}

func TestWorkflowRoleChecksAndMessages(t *testing.T) {
	t.Parallel()
	assert.Equal(t, briefing.RoleDev, handoverRole(&tickets.Workflow{Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}}, tickets.WorkflowMessage{Stage: tickets.StageDevReady}))
	assert.Equal(t, briefing.RoleReview, handoverRole(&tickets.Workflow{Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}}, tickets.WorkflowMessage{Stage: tickets.StageInReview}))
	assert.Equal(t, briefing.RoleLead, handoverRole(&tickets.Workflow{Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}}, tickets.WorkflowMessage{Stage: tickets.StageInReview}))
	assert.Equal(t, "", handoverRole(&tickets.Workflow{}, tickets.WorkflowMessage{Stage: tickets.StageDone}))
	assert.True(t, isForgeMessage(tickets.WorkflowMessage{Event: tickets.WorkflowEventPRMerged}))
	assert.False(t, isForgeMessage(tickets.WorkflowMessage{}))
	assert.Equal(t, "pr", prClosedID(tickets.WorkflowPRClosed{PR: "pr"}))
	assert.Equal(t, "", prClosedID(tickets.WorkflowSubmit{}))
	assert.Equal(t, "pr", prMergedID(tickets.WorkflowPRMerged{PR: "pr"}))
	assert.Equal(t, "", prMergedID(tickets.WorkflowSubmit{}))
	assert.Equal(t, briefing.RoleDev, ownerRole(&tickets.Workflow{Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}}))
	assert.Equal(t, briefing.RoleLead, ownerRole(&tickets.Workflow{Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}}))
	assert.Equal(t, "", ownerRole(nil))
	assert.Equal(t, "", noteSuffix(""))
	assert.Equal(t, "\n\nx", noteSuffix("x"))
	assert.Equal(t, teamflow.RoleDev, schedulerRoleFor(&tickets.Workflow{Stage: tickets.StageApproved, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "l"}}))
	assert.False(t, startsDevStage(tickets.StageLeadIntake))
	assert.False(t, startsLeadStage(tickets.StageDevReady))
	assert.True(t, startsDevStage(tickets.StageChangesRequested))
	assert.True(t, startsLeadStage(tickets.StageLeadIntake))
	assert.Contains(t, wakeMergeBody(&tickets.Ticket{}, nil), "approved and ready to merge")
	assert.NotEmpty(t, wakeMergeBody(&tickets.Ticket{ID: "1", Title: "T"}, &tickets.Workflow{Ctx: tickets.WorkflowCtx{PRs: []tickets.PullRequest{{ID: "p"}}}}))

	// checkReviewRole refusals.
	wf := &tickets.Workflow{Stage: tickets.StageDevWorking, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}}
	assert.ErrorIs(t, checkReviewRole(wf, "a", "approve"), ErrNotInReview)
	assert.ErrorIs(t, checkReviewRole(&tickets.Workflow{Stage: tickets.StageInReview, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Reviewer: "r"}}, "x", "approve"), ErrNotYourRole)
	assert.NoError(t, checkReviewRole(&tickets.Workflow{Stage: tickets.StageInReview, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Reviewer: "r"}}, "r", "approve"))
	assert.ErrorIs(t, checkReviewRole(wf, "a", "request-changes"), ErrNotInReview)
	assert.NoError(t, checkReviewRole(&tickets.Workflow{Stage: tickets.StageApproved, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "l"}}, "l", "request-changes"))
	assert.NoError(t, checkReviewRole(wf, "a", "other"))
	assert.ErrorIs(t, checkSubmitRole(&tickets.Workflow{Stage: tickets.StageDone, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}}, "a"), ErrNotInReview)
	assert.ErrorIs(t, checkSubmitRole(&tickets.Workflow{Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "d"}}, "a"), ErrNotYourRole)
	assert.NoError(t, checkSubmitRole(&tickets.Workflow{Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "d"}}, "d"))
	assert.ErrorIs(t, checkChangesRole(wf, "a"), ErrNotInReview)
	assert.ErrorIs(t, checkChangesRole(&tickets.Workflow{Stage: tickets.StageInReview, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}}, "a"), ErrNotYourRole)
	assert.NoError(t, checkChangesRole(&tickets.Workflow{Stage: tickets.StageInReview, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Reviewer: "r"}}, "r"))
	assert.Equal(t, map[string]string{"p": "h"}, reviewedHeads(&tickets.Workflow{Ctx: tickets.WorkflowCtx{PRs: []tickets.PullRequest{{ID: "p", Head: "h"}}}}))
	assert.Empty(t, reviewedHeads(&tickets.Workflow{Ctx: tickets.WorkflowCtx{PRs: []tickets.PullRequest{{ID: "c", Closed: true}, {ID: "n"}}}}))

	// ticketEventType branches.
	assert.Equal(t, "p", workflowPR(&tickets.Workflow{Ctx: tickets.WorkflowCtx{PRs: []tickets.PullRequest{{ID: "m", Merged: true}, {ID: "p"}}}}))
	assert.Equal(t, "m", workflowPR(&tickets.Workflow{Ctx: tickets.WorkflowCtx{PRs: []tickets.PullRequest{{ID: "m", Merged: true}}}}))
	assert.Empty(t, workflowPR(nil))
	for _, k := range []tickets.EventKind{tickets.EventCreated, tickets.EventUpdated, tickets.EventWorkflow, tickets.EventAssigned, tickets.EventCommented, tickets.EventBlockersChanged, tickets.EventUnblocked} {
		_, ok := ticketEventType(k)
		assert.True(t, ok)
	}
	_, ok := ticketEventType(tickets.EventKind("unknown"))
	assert.False(t, ok)
	assert.False(t, workflowRoleWorking(nil))
	assert.Equal(t, "", schedulerRoleFor(nil))
	assert.Equal(t, ident.AgentID(""), teamflow.Owner(nil, "lead"))
	_ = context.Background()
	_ = state.WorkflowPending
	require.True(t, true)
}

type stubReviews struct {
	rv  *state.Review
	err error
}

func (s stubReviews) Check(context.Context, ident.TicketID, string) (*state.Review, error) {
	return s.rv, s.err
}
func (s stubReviews) PullRequest(context.Context, ident.TicketID, string) (*forge.Review, error) {
	return nil, nil
}
func (s stubReviews) Refresh(context.Context, ident.TicketID) []state.Review { return nil }
func (s stubReviews) RefreshSoon(ident.TicketID)                             {}

func TestResolvePRAndRefreshReviewsUseTheReviewStore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	m := &Manager{opts: &Options{Config: &config.Config{}, Reviews: stubReviews{rv: &state.Review{URL: "https://pr/1", Head: "h1"}}}}
	a := &state.Agent{Ticket: "1"}
	url, head, repo, err := m.resolvePR(ctx, a, "https://pr/1", []state.Review{{URL: "https://pr/1", Head: "h2"}})
	require.NoError(t, err)
	assert.Equal(t, "https://pr/1", url)
	assert.Equal(t, "h2", head)
	assert.Empty(t, repo)
	url, head, repo, err = m.resolvePR(ctx, a, "https://pr/2", []state.Review{{URL: "https://pr/1", Head: "h3", Repo: "lib"}})
	require.NoError(t, err)
	assert.Equal(t, "https://pr/1", url, "the review store's URL wins")
	assert.Equal(t, "h3", head)
	assert.Equal(t, "lib", repo)
	assert.Len(t, m.refreshReviews(ctx, "1"), 0)
	m.opts.Reviews = nil
	assert.Nil(t, m.refreshReviews(ctx, "1"))
	m.opts.Reviews = stubReviews{}
	m.opts.Worktrees = nil
	head, err = m.headForPR(ctx, a, "", "https://pr/3", "")
	require.NoError(t, err)
	assert.Equal(t, "https://pr/3", head)
	head, err = m.headForPR(ctx, a, "", "https://pr/3", "h")
	require.NoError(t, err)
	assert.Equal(t, "h", head)
	a.Worktrees = []state.Worktree{{Repo: "app"}, {Repo: "lib"}}
	m.opts.Worktrees = &headsWorktrees{heads: map[string]string{"app": "ha", "lib": "hl"}}
	head, err = m.headForPR(ctx, a, "lib", "https://pr/4", "")
	require.NoError(t, err)
	assert.Equal(t, "hl", head, "the PR's own repo's worktree head, not the first one's")
	head, err = m.headForPR(ctx, a, "missing", "https://pr/4", "")
	require.NoError(t, err)
	assert.Equal(t, "https://pr/4", head, "no worktree for that repo: fall back to the URL")
	head, err = m.headForPR(ctx, a, "", "https://pr/4", "")
	require.NoError(t, err)
	assert.Equal(t, "https://pr/4", head, "unknown repo: never guess another repo's head")
	commits, err := m.commitsOnBranch(ctx, a, true)
	require.NoError(t, err)
	assert.False(t, commits)
}

func TestWorkflowRoleOwnersAndKickoffsCoverTheirBranches(t *testing.T) {
	t.Parallel()
	assert.Contains(t, roleKickoff(briefing.RoleLead, &tickets.Ticket{ID: "1", Title: "T"}, ""), "lead")
	assert.Contains(t, roleKickoff(briefing.RoleReview, &tickets.Ticket{ID: "1", Title: "T"}, "https://pr"), "Pull request: https://pr")
	assert.Contains(t, roleKickoff(briefing.RoleReview, &tickets.Ticket{ID: "1", Title: "T"}, ""), "Review ticket")
	assert.Contains(t, roleKickoff(briefing.RoleDev, &tickets.Ticket{ID: "1", Title: "T"}, ""), "dev")
	assert.NotEmpty(t, roleKickoff("other", &tickets.Ticket{ID: "1", Title: "T"}, ""))

	assert.Equal(t, briefing.RoleLead, handoverRole(&tickets.Workflow{Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}}, tickets.WorkflowMessage{Stage: tickets.StageLeadWorking}))
	assert.Equal(t, briefing.RoleLead, handoverRole(&tickets.Workflow{Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}}, tickets.WorkflowMessage{Stage: tickets.StageChangesRequested}))
	assert.Equal(t, briefing.RoleDev, handoverRole(&tickets.Workflow{Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}}, tickets.WorkflowMessage{Stage: tickets.StageChangesRequested}))
	assert.Equal(t, briefing.RoleLead, handoverRole(&tickets.Workflow{Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}}, tickets.WorkflowMessage{Stage: tickets.StageApproved}))
	assert.Equal(t, state.PoolReview, poolForRole(briefing.RoleReview))
	assert.Equal(t, state.PoolLead, poolForRole(briefing.RoleLead))
	assert.Equal(t, state.PoolDev, poolForRole(""))

	m := &Manager{opts: &Options{State: &state.State{}}}
	assert.Empty(t, m.ownerSessionOnly(context.Background(), nil, briefing.RoleDev))
	id, err := m.ownerSession(context.Background(), nil, briefing.RoleDev)
	require.NoError(t, err)
	assert.Empty(t, id)
	assert.Equal(t, "", workflowPR(&tickets.Workflow{}))
	assert.Equal(t, tickets.RoleLead, roleForTicketRoleTest(briefing.RoleLead))
	assert.Equal(t, tickets.RoleReviewer, roleForTicketRoleTest(briefing.RoleReview))
	assert.Equal(t, tickets.RoleDev, roleForTicketRoleTest(briefing.RoleDev))

	ctx := context.Background()
	noReviews{}.RefreshSoon("1")
	assert.Empty(t, m.roleDefaults(ctx, nil, "1"))
	m.NoticeChange(ctx, ident.UserPrincipal(), "1", "")
	m.NoticeComment(ctx, ident.AgentPrincipal("a", "1"), "1", "x")
	require.NoError(t, m.DeliverWorkflowMessage(ctx, nil, tickets.WorkflowMessage{}))
	require.NoError(t, m.DeliverWorkflowMessage(ctx, &tickets.Workflow{}, tickets.WorkflowMessage{Kind: tickets.WorkflowMessageKindHandover, Stage: tickets.StageDone}))
	id, err = m.ownerSession(ctx, &tickets.Workflow{Ctx: tickets.WorkflowCtx{Dev: "d"}}, briefing.RoleDev)
	require.NoError(t, err)
	assert.Equal(t, ident.AgentID("d"), id)
	require.NoError(t, m.WorkflowEffect(ctx, "1", tickets.WorkflowSubmit{}, nil, tickets.Effect("none"), nil))
}

func roleForTicketRoleTest(role string) tickets.Role {
	switch role {
	case briefing.RoleLead:
		return tickets.RoleLead
	case briefing.RoleReview:
		return tickets.RoleReviewer
	default:
		return tickets.RoleDev
	}
}

func TestAMergeInstructionNamesTheApprovedCommit(t *testing.T) {
	t.Parallel()
	wf := &tickets.Workflow{
		Stage: tickets.StageApproved,
		Ctx: tickets.WorkflowCtx{
			Kind:     tickets.WorkflowTask,
			PRs:      []tickets.PullRequest{{ID: "https://pr/1", Head: "h2"}},
			Approved: map[string]string{"https://pr/1": "h1"},
		},
	}
	body := wakeMergeBody(&tickets.Ticket{ID: "3", Title: "T"}, wf)
	assert.Contains(t, body, "gh pr merge https://pr/1 --match-head-commit h1")
	assert.Contains(t, briefing.RoleBrief(briefing.RoleLead, "slop-bot", "1", ""), "--match-head-commit")
}

// headsWorktrees answers Describe with one head per repo.
type headsWorktrees struct {
	heads map[string]string
}

func (w *headsWorktrees) Describe(_ context.Context, wt *worktree.Worktree) (*worktree.Description, error) {
	return &worktree.Description{Head: w.heads[wt.Repo]}, nil
}
func (w *headsWorktrees) Create(context.Context, ident.TicketID, []string, string) ([]*worktree.Worktree, error) {
	return nil, nil
}
func (w *headsWorktrees) Cleanup(context.Context, ident.TicketID, []*worktree.Worktree) []*worktree.CleanupResult {
	return nil
}
func (w *headsWorktrees) Check(context.Context, ident.TicketID, *worktree.Worktree) (*worktree.Findings, error) {
	return nil, nil
}
func (w *headsWorktrees) ForceCleanup(context.Context, ident.TicketID, *worktree.Worktree) error {
	return nil
}
func (w *headsWorktrees) CurrentBranch(context.Context, *worktree.Worktree) (string, error) {
	panic("not asked for")
}
func (w *headsWorktrees) Prefix(context.Context, ident.TicketID) (string, error) {
	panic("not asked for")
}
func (w *headsWorktrees) Scan(context.Context) ([]*worktree.Worktree, error) { return nil, nil }
func (w *headsWorktrees) Publish(context.Context, ident.TicketID, *worktree.Worktree, bool) (*worktree.Published, error) {
	return nil, nil
}

func TestDecideMessageIsEmptyWithoutATicketOrAKnownAction(t *testing.T) {
	t.Parallel()
	wf := &tickets.Workflow{Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}}
	assert.Nil(t, decideMessage("approve", "", nil, wf))
	assert.Nil(t, decideMessage("approve", "", &tickets.Ticket{ID: "1"}, nil))
	assert.Nil(t, decideMessage("something-else", "", &tickets.Ticket{ID: "1"}, wf))
}
