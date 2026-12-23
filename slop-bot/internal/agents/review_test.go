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

const roleCfg = "harnesses: {claude-code: {}}\nagents: {move_grace: 1m}\nworkflow: {enabled: true}\n"

func (f *fixture) workflowTask(title string) *tickets.Ticket {
	f.t.Helper()
	tk, err := f.tickets.Create(context.Background(), ident.UserPrincipal(), &tickets.NewTicket{
		Title: title, Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusOpen,
	})
	require.NoError(f.t, err)
	_, err = f.state.Workflow.Ensure(context.Background(), &state.Workflow{
		TicketID: tk.ID, Kind: "task", Role: briefing.RoleDev, Stage: "dev_ready",
	})
	require.NoError(f.t, err)
	f.mgr.Kick()
	return tk
}

func (f *fixture) roleTurn(s *fake.Session, mid func()) {
	f.t.Helper()
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart})
	f.await(agents.EventState, toState(state.StateWorking))
	if mid != nil {
		mid()
	}
	f.do(s, fake.Command{Cmd: fake.CmdTurnEnd})
}

func TestReviewHandsFromDevToFreshReviewerAndBackToResumedDev(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	tk := f.workflowTask("Add export")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s1 := f.session()
	k1 := f.user(s1)
	assert.Contains(t, k1.Text, "You are the dev for ticket")
	dev := f.agentFor(tk.ID)
	devID := dev.ID
	firstConversation := dev.ConversationID
	ctx := f.ctx()
	inProgress := tickets.StatusInProgress

	// Dev works and submits its PR during its turn. The dev ends, keeping
	// its worktrees, and a fresh reviewer starts.
	f.roleTurn(s1, func() {
		_, err := f.tickets.Update(ctx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Status: &inProgress})
		require.NoError(t, err)
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(devID, tk.ID), "submit", "https://example.test/pr/1", "ready for review"))
	})
	fin := f.await(agents.EventFinished, nil)
	assert.Equal(t, devID, ident.AgentID(fin.Agent), "the dev ended")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s2 := f.session()
	k2 := f.user(s2)
	assert.Contains(t, k2.Text, "Review ticket")
	reviewer := f.agentFor(tk.ID)
	assert.NotEqual(t, devID, reviewer.ID, "the reviewer is a fresh agent")
	wf, err := f.state.Workflow.Get(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, briefing.RoleReview, wf.Role)
	assert.Equal(t, "reviewing", wf.Stage)
	assert.Equal(t, devID, wf.ResumeAgent, "the dev context is kept for a fix round")
	assert.Equal(t, "https://example.test/pr/1", wf.PR)
	assert.NotContains(t, f.wts.cleanups, tk.ID, "the worktrees are kept")

	// The reviewer requests changes: it ends, and the original dev context
	// is resumed for fixes.
	f.roleTurn(s2, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(reviewer.ID, tk.ID), "request-changes", "", "fix the tests"))
	})
	f.await(agents.EventFinished, nil)
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s3 := f.session()
	k3 := f.user(s3)
	assert.Contains(t, k3.Text, "You are the dev for ticket")
	assert.Contains(t, k3.Text, "earlier context is resumed")
	dev2 := f.agentFor(tk.ID)
	assert.NotEqual(t, devID, dev2.ID)
	wf, err = f.state.Workflow.Get(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, briefing.RoleDev, wf.Role)
	assert.Equal(t, "dev_working", wf.Stage)
	if firstConversation != "" {
		assert.Equal(t, firstConversation, dev2.ConversationID, "the dev conversation was resumed")
	}

	// Dev submits again, reviewer approves: the reviewer ends and the
	// ticket waits in approved, with no successor started automatically.
	f.roleTurn(s3, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(dev2.ID, tk.ID), "submit", "https://example.test/pr/1", "fixes pushed"))
	})
	f.await(agents.EventFinished, nil)
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s4 := f.session()
	_ = f.user(s4)
	reviewer2 := f.agentFor(tk.ID)
	f.roleTurn(s4, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(reviewer2.ID, tk.ID), "approve", "", "looks good"))
	})
	f.await(agents.EventFinished, nil)
	wf, err = f.state.Workflow.Get(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, "approved", wf.Stage)
	assert.Equal(t, "", wf.Role)
	_, err = f.state.Agents.LiveForTicket(ctx, tk.ID)
	assert.ErrorIs(t, err, state.ErrNotFound, "approval leaves no live agent on the ticket")
	assert.NotContains(t, f.wts.cleanups, tk.ID, "worktrees stay for the lead's merge")
}

func TestABareMergeCommentGrantsTheLiveAgentsMerge(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	tk := f.workflowTask("Merge me")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	ctx := f.ctx()
	f.mgr.NoticeComment(ctx, ident.UserPrincipal(), tk.ID, "merge")
	granted, err := f.state.MergeGrants.Granted(ctx, tk.ID)
	require.NoError(t, err)
	assert.True(t, granted, "a bare merge comment from the user grants the live agent's merge")
}

func TestReviewerApprovesAfterThePRHasMerged(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := f.ctx()
	tk := f.workflowTask("Merged before approve")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s1 := f.session()
	_ = f.user(s1)
	dev := f.agentFor(tk.ID)
	f.roleTurn(s1, func() {
		inProgress := tickets.StatusInProgress
		_, err := f.tickets.Update(ctx, ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Status: &inProgress})
		require.NoError(t, err)
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(dev.ID, tk.ID), "submit", "https://example.test/pr/5", "ready"))
	})
	f.await(agents.EventFinished, nil)
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s2 := f.session()
	_ = f.user(s2)
	reviewer := f.agentFor(tk.ID)
	wf, err := f.state.Workflow.Get(ctx, tk.ID)
	require.NoError(t, err)
	wf.Stage, wf.Role = "merging", ""
	require.NoError(t, f.state.Workflow.Upsert(ctx, wf))

	f.roleTurn(s2, func() {
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(reviewer.ID, tk.ID), "approve", "", "approved after merge"))
	})
	f.await(agents.EventFinished, nil)
	wf, err = f.state.Workflow.Get(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, "merging", wf.Stage, "the merge stage and the lead's escalation stay")
	assert.Equal(t, "", wf.Role)
	assert.Equal(t, reviewer.ID, wf.ReviewAgent, "the reviewer's verdict is recorded")
	got, err := f.tickets.Get(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusInProgress, got.Status)
	require.NotEmpty(t, got.Comments)
	assert.Equal(t, "approved after merge", got.Comments[len(got.Comments)-1].Body)
}

func TestReviewerApprovalAfterMergeRefusesANonReviewer(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := f.ctx()
	tk := f.workflowTask("Merged before approve, wrong agent")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	s1 := f.session()
	_ = f.user(s1)
	dev := f.agentFor(tk.ID)
	wf, err := f.state.Workflow.Get(ctx, tk.ID)
	require.NoError(t, err)
	wf.Stage, wf.Role = "merging", ""
	require.NoError(t, f.state.Workflow.Upsert(ctx, wf))

	f.roleTurn(s1, func() {
		err := f.mgr.Review(ctx, ident.AgentPrincipal(dev.ID, tk.ID), "approve", "", "not a reviewer")
		require.ErrorIs(t, err, agents.ErrNotYourRole)
	})
}
