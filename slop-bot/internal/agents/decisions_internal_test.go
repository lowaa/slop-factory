package agents

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/briefing"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Each condition of the team workflow's decisions, on its own.

func TestChangesMayBeRequestedInReviewOrOfAnApprovalWithAReason(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		stage   tickets.Stage
		comment string
		allowed bool
	}{
		{tickets.StageInReview, "", true},
		{tickets.StageApproved, "it broke the build", true},
		{tickets.StageApproved, "", false},
		{tickets.StageDevWorking, "it broke the build", false},
	} {
		err := checkDecideAction(&tickets.Workflow{Stage: tc.stage}, "1", "request-changes", tc.comment)
		if tc.allowed {
			require.NoError(t, err, "%+v", tc)
		} else {
			require.ErrorIs(t, err, ErrNotInReview, "%+v", tc)
		}
	}
}

func TestOnlyTheReviewerOrAnApprovedTasksLeadRequestsChanges(t *testing.T) {
	t.Parallel()
	inReview := &tickets.Workflow{Stage: tickets.StageInReview, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Reviewer: "rev", Lead: "lead"}}
	require.NoError(t, checkChangesRole(inReview, "rev"))
	require.ErrorIs(t, checkChangesRole(inReview, "lead"), ErrNotYourRole)
	approved := &tickets.Workflow{Stage: tickets.StageApproved, Ctx: inReview.Ctx}
	require.NoError(t, checkChangesRole(approved, "lead"))
	require.ErrorIs(t, checkChangesRole(approved, "rev"), ErrNotInReview)
	require.ErrorIs(t, checkChangesRole(&tickets.Workflow{Stage: tickets.StageDevWorking, Ctx: inReview.Ctx}, "lead"), ErrNotInReview)
}

// approvedNoPR is a task the system closes on approval: no pull request, and no
// lead to close it.
func approvedNoPR() *tickets.Workflow {
	return &tickets.Workflow{Ticket: "9", Stage: tickets.StageApproved, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, NoPR: true}}
}

func TestOnlyAnApprovedTaskWithNoPRAndNoLeadIsClosedForIt(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change func(*tickets.Workflow)
		closed bool
	}{
		"as it is":           {func(*tickets.Workflow) {}, true},
		"not approved":       {func(wf *tickets.Workflow) { wf.Stage = tickets.StageInReview }, false},
		"an epic":            {func(wf *tickets.Workflow) { wf.Ctx.Kind = tickets.WorkflowEpic }, false},
		"with a lead":        {func(wf *tickets.Workflow) { wf.Ctx.Lead = "lead" }, false},
		"not said to be one": {func(wf *tickets.Workflow) { wf.Ctx.NoPR = false }, false},
		"with a PR":          {func(wf *tickets.Workflow) { wf.Ctx.PRs = []tickets.PullRequest{{ID: "pr1"}} }, false},
	} {
		wf := approvedNoPR()
		tc.change(wf)
		ts := &promptTickets{wf: wf}
		m := promptManager(t, true, "slop-bot", ts, nil)
		m.closeNoPRTaskIfNoLead(t.Context(), "9", wf)
		assert.Equal(t, tc.closed, len(ts.changes) == 1, name)
	}
	ts := &promptTickets{}
	promptManager(t, true, "slop-bot", ts, nil).closeNoPRTaskIfNoLead(t.Context(), "9", nil)
	assert.Empty(t, ts.changes)
}

func TestOnlyAnApprovalOfATaskWithNoLeadClosesItAtOnce(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		action string
		ctx    tickets.WorkflowCtx
		closed bool
	}{
		"approved":            {"approve", tickets.WorkflowCtx{Kind: tickets.WorkflowTask}, true},
		"changes requested":   {"request-changes", tickets.WorkflowCtx{Kind: tickets.WorkflowTask}, false},
		"an epic":             {"approve", tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}, false},
		"a lead to finish it": {"approve", tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead"}, false},
	} {
		// What the ticketing system says now would be closed, whatever was
		// decided on.
		ts := &promptTickets{wf: approvedNoPR()}
		m := promptManager(t, true, "slop-bot", ts, storedAgent(t).mgr().opts.State)
		m.afterUserDecision(t.Context(), "9", tc.action, &tickets.Workflow{Ticket: "9", Stage: tickets.StageApproved, Ctx: tc.ctx})
		assert.Equal(t, tc.closed, len(ts.changes) == 1, name)
	}
}

func TestATicketInReviewNeedsAReviewerUntilItsAttemptsAreUsed(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change func(*tickets.Ticket, *tickets.Workflow)
		moved  bool
		needs  bool
	}{
		"in progress":              {func(*tickets.Ticket, *tickets.Workflow) {}, false, true},
		"claimed by another host":  {func(tk *tickets.Ticket, _ *tickets.Workflow) { tk.ClaimedBy = "elsewhere" }, false, false},
		"moved, open and blocked":  {func(tk *tickets.Ticket, _ *tickets.Workflow) { openBlocked(tk, "2") }, true, true},
		"open and blocked":         {func(tk *tickets.Ticket, _ *tickets.Workflow) { openBlocked(tk, "2") }, false, false},
		"moved and open":           {func(tk *tickets.Ticket, _ *tickets.Workflow) { openBlocked(tk) }, true, false},
		"moved, done and blocked":  {func(tk *tickets.Ticket, _ *tickets.Workflow) { openBlocked(tk, "2"); tk.Status = tickets.StatusDone }, true, false},
		"in the dev's stage":       {func(_ *tickets.Ticket, wf *tickets.Workflow) { wf.Stage = tickets.StageDevWorking }, false, false},
		"an epic":                  {func(_ *tickets.Ticket, wf *tickets.Workflow) { wf.Ctx.Kind = tickets.WorkflowEpic }, false, false},
		"abandoned":                {func(_ *tickets.Ticket, wf *tickets.Workflow) { wf.Ctx.ReviewAbandoned = true }, false, false},
		"with an attempt left":     {func(_ *tickets.Ticket, wf *tickets.Workflow) { wf.Ctx.ReviewAttempts = tickets.ReviewAttemptLimit - 1 }, false, true},
		"with no attempt left":     {func(_ *tickets.Ticket, wf *tickets.Workflow) { wf.Ctx.ReviewAttempts = tickets.ReviewAttemptLimit }, false, false},
		"abandoned, attempts left": {func(_ *tickets.Ticket, wf *tickets.Workflow) { wf.Ctx.ReviewAbandoned, wf.Ctx.ReviewAttempts = true, 0 }, false, false},
	} {
		tk, wf := &tickets.Ticket{ID: "9", Status: tickets.StatusInProgress}, reviewingWorkflow("rev")
		tc.change(tk, wf)
		m := promptManager(t, true, "slop-bot", &promptTickets{wf: wf}, nil)
		assert.Equal(t, tc.needs, m.reviewNeedsAgent(t.Context(), nil, tk, tc.moved), name)
	}
}

func openBlocked(tk *tickets.Ticket, by ...ident.TicketID) {
	tk.Status = tickets.StatusOpen
	for _, id := range by {
		tk.BlockedBy = append(tk.BlockedBy, tickets.TicketRef{ID: id})
	}
}

func TestOnlyAPersonReopensOnlyAnAbandonedReview(t *testing.T) {
	t.Parallel()
	abandoned := reviewingWorkflow("rev")
	abandoned.Ctx.ReviewAbandoned = true
	withDev := &tickets.Workflow{Ticket: "9", Stage: tickets.StageDevWorking, Ctx: abandoned.Ctx}
	for name, tc := range map[string]struct {
		from    ident.Principal
		wf      *tickets.Workflow
		reopens bool
	}{
		"a person":            {ident.UserPrincipal(), abandoned, true},
		"an agent":            {ident.AgentPrincipal("a1", "9"), abandoned, false},
		"a review under way":  {ident.UserPrincipal(), reviewingWorkflow("rev"), false},
		"back with the dev":   {ident.UserPrincipal(), withDev, false},
		"outside of workflow": {ident.UserPrincipal(), nil, false},
	} {
		ts := &promptTickets{wf: tc.wf}
		m := promptManager(t, true, "slop-bot", ts, nil)
		assert.Equal(t, tc.reopens, m.isAbandonedReview(t.Context(), tc.from, "9"), name)
		require.NoError(t, m.reopenAbandonedReview(t.Context(), tc.from, "9"), name)
		assert.Equal(t, tc.reopens, len(ts.changes) == 1, name)
	}
}

func TestARoleStartsOnlyItsOwnStageOfItsOwnKind(t *testing.T) {
	t.Parallel()
	task, epic := tickets.WorkflowTask, tickets.WorkflowEpic
	for _, tc := range []struct {
		role  string
		kind  tickets.WorkflowKind
		stage tickets.Stage
		want  tickets.WorkflowEvent
	}{
		{briefing.RoleDev, task, tickets.StageDevReady, tickets.WorkflowStartWork{}},
		{briefing.RoleDev, epic, tickets.StageDevReady, nil},
		{briefing.RoleDev, task, tickets.StageInReview, nil},
		{briefing.RoleReview, task, tickets.StageInReview, tickets.WorkflowReviewerStart{}},
		{briefing.RoleReview, epic, tickets.StageInReview, nil},
		{briefing.RoleReview, task, tickets.StageReviewing, nil},
		{briefing.RoleLead, epic, tickets.StageLeadIntake, tickets.WorkflowStartWork{}},
		{briefing.RoleLead, task, tickets.StageLeadIntake, nil},
		{briefing.RoleLead, epic, tickets.StageInReview, nil},
	} {
		got := startWorkflowEvent(&tickets.Workflow{Stage: tc.stage, Ctx: tickets.WorkflowCtx{Kind: tc.kind}}, tc.role, "a1")
		assert.IsType(t, tc.want, got, "%s of a %s in %s", tc.role, tc.kind, tc.stage)
	}
}

func TestTheReviewedCommitOfAMergedPRIsTheOneThatMerged(t *testing.T) {
	t.Parallel()
	assert.Equal(t, map[string]string{"open": "h1", "merged": "m2", "unread": "h3"}, reviewedHeads(&tickets.Workflow{Ctx: tickets.WorkflowCtx{PRs: []tickets.PullRequest{
		{ID: "open", Head: "h1", MergedHead: "m1"},
		{ID: "merged", Head: "h2", Merged: true, MergedHead: "m2"},
		{ID: "unread", Head: "h3", Merged: true},
	}}}))
}

func TestOnlyOpenPRsWithALinkAreSubmitted(t *testing.T) {
	t.Parallel()
	links := []state.Review{
		{URL: "u1", Head: "h1", State: "open", Repo: "app"},
		{URL: "u2", Head: "h2", State: "merged"},
		{Head: "h3", State: "open", Repo: "web"},
	}
	assert.Equal(t, map[string]string{"u1": "h1"}, openReviewHeads(links))
	assert.Equal(t, map[string]string{"u1": "app"}, reviewRepos(links))
	assert.Equal(t, []string{"p"}, openWorkflowPRs(&tickets.Workflow{Ctx: tickets.WorkflowCtx{PRs: []tickets.PullRequest{
		{ID: "p"}, {ID: "m", Merged: true}, {ID: "c", Closed: true}, {},
	}}}))
}

func TestAMergeInstructionTakesEachPRsOwnHead(t *testing.T) {
	t.Parallel()
	body := wakeMergeBody(&tickets.Ticket{ID: "1", Title: "T"}, &tickets.Workflow{Ctx: tickets.WorkflowCtx{PRs: []tickets.PullRequest{
		{ID: "p1", Head: "h1"}, {ID: "p2", Head: "h2"}, {ID: "p3"},
	}}})
	assert.Contains(t, body, "gh pr merge p1 --match-head-commit h1`")
	assert.Contains(t, body, "gh pr merge p2 --match-head-commit h2`")
	assert.Contains(t, body, "gh pr merge p3`")
}

func TestANoticeIsOfTheOneTicketItNames(t *testing.T) {
	t.Parallel()
	const n = ticketNotice(" is unblocked")
	for body, want := range map[string]ident.TicketID{
		"ticket 12 is unblocked":           "12",
		"ticket  is unblocked":             "",
		"ticket 12 was closed":             "",
		"ticket 12 and 13 is unblocked":    "",
		"your ticket 12 is unblocked":      "",
		"ticket 12 is unblocked by ada's.": "12",
	} {
		id, ok := n.of(body)
		assert.Equal(t, want != "", ok, body)
		if ok {
			assert.Equal(t, want, id, body)
		}
	}
}

func TestAnAgentHeldASlotByWhatItWasRecordedDoing(t *testing.T) {
	t.Parallel()
	for st, held := range map[state.AgentState]bool{
		state.StateStarting: true, state.StateRefining: true, state.StateWorking: true,
		state.StateIdle: false, state.StateStalled: false, state.StateWaitingUser: false,
	} {
		assert.Equal(t, held, inTurn(st), st)
	}
}

func TestTheRolePoolsAreThereOnceTheWorkflowIsUsed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ enabled, seen, pools bool }{
		{false, false, false}, {true, false, true}, {false, true, true},
	} {
		m := bareManager(t, 1)
		m.opts.Config = &config.Config{Workflow: config.Workflow{Enabled: tc.enabled}}
		m.workflowInUse.Store(tc.seen)
		assert.Equal(t, tc.pools, len(m.rolePools()) > 0, "%+v", tc)
	}
}
