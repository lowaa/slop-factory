package agents_test

import (
	"context"
	"testing"

	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/briefing"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const roleCfg = "harnesses: {claude-code: {}}\nagents: {move_grace: 1m}\nworkflow: {enabled: true}\n"

func (f *fixture) workflowTask(title string) *tickets.Ticket {
	f.t.Helper()
	tk := f.fileInWorkflow(ident.UserPrincipal(), &tickets.NewTicket{
		Title: title, Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusOpen,
	}, &tickets.Workflow{Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}})
	f.mgr.Kick()
	return tk
}

// fileInWorkflow files nt as by with its workflow row wf in place before a
// pass can see it: unassigned, then given the row, then assigned. Filed
// assigned, a pass in between would start it as a ticket with no row, an
// epic in the lead pool, and the import would then change nothing.
func (f *fixture) fileInWorkflow(by ident.Principal, nt *tickets.NewTicket, wf *tickets.Workflow) *tickets.Ticket {
	f.t.Helper()
	ctx := context.Background()
	unassigned := *nt
	unassigned.Assignee = ""
	tk, err := f.tickets.Create(ctx, by, &unassigned)
	require.NoError(f.t, err)
	row := *wf
	row.Ticket = tk.ID
	f.importWorkflow(ctx, &row)
	if nt.Assignee != "" {
		f.assign(tk.ID, nt.Assignee)
	}
	return f.ticket(tk.ID)
}

// importWorkflow seeds a ticket's workflow row in ticketing at w's stage.
func (f *fixture) importWorkflow(ctx context.Context, w *tickets.Workflow) *tickets.Workflow {
	f.t.Helper()
	_, err := f.tickets.ImportWorkflow(ctx, ident.UserPrincipal(), w)
	require.NoError(f.t, err)
	out, err := f.tickets.GetWorkflow(ctx, w.Ticket)
	require.NoError(f.t, err)
	return out
}

// workflow reads ticket id's workflow row from ticketing.
func (f *fixture) workflow(ctx context.Context, id ident.TicketID) (*tickets.Workflow, error) {
	return f.tickets.GetWorkflow(ctx, id)
}

// reviewed is the commit head map a person is shown on ticket id.
func (f *fixture) reviewed(ctx context.Context, id ident.TicketID) map[string]string {
	f.t.Helper()
	wf, err := f.workflow(ctx, id)
	require.NoError(f.t, err)
	out := map[string]string{}
	for _, pr := range wf.Ctx.PRs {
		if pr.Closed {
			continue
		}
		head := pr.Head
		if pr.Merged && pr.MergedHead != "" {
			head = pr.MergedHead
		}
		if head != "" {
			out[pr.ID] = head
		}
	}
	return out
}

func (f *fixture) firstPR(ctx context.Context, id ident.TicketID) string {
	f.t.Helper()
	wf, err := f.workflow(ctx, id)
	require.NoError(f.t, err)
	for _, pr := range wf.Ctx.PRs {
		if pr.ID != "" {
			return pr.ID
		}
	}
	return ""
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

	// Dev works and submits its PR during its turn. The dev ends, keeping
	// its worktrees, and a fresh reviewer starts.
	f.roleTurn(s1, func() {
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
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, briefing.RoleReview, teamflow.RoleFor(wf))
	assert.Equal(t, "reviewing", string(wf.Stage))
	assert.Equal(t, devID, wf.Ctx.Dev, "the dev context is kept for a fix round")
	assert.Equal(t, "https://example.test/pr/1", f.firstPR(ctx, tk.ID))
	assert.NotContains(t, f.wts.cleanups.all(), tk.ID, "the worktrees are kept")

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
	wf, err = f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, briefing.RoleDev, teamflow.RoleFor(wf))
	assert.Equal(t, "dev_working", string(wf.Stage))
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
	wf, err = f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, "approved", string(wf.Stage))
	assert.Equal(t, "", teamflow.RoleFor(wf))
	_, err = f.state.Agents.LiveForTicket(ctx, tk.ID)
	assert.ErrorIs(t, err, state.ErrNotFound, "approval leaves no live agent on the ticket")
	assert.NotContains(t, f.wts.cleanups.all(), tk.ID, "worktrees stay for the lead's merge")
}

func TestABareMergeCommentGrantsTheLiveAgentsMerge(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	f.warnsOfNothing()
	tk := f.workflowTask("Merge me")
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	ctx := f.ctx()
	f.mgr.NoticeComment(ctx, ident.UserPrincipal(), tk.ID, "merge")
	granted, err := f.state.MergeGrants.Granted(ctx, tk.ID)
	require.NoError(t, err)
	assert.True(t, granted, "a bare merge comment from the user grants the live agent's merge")
}

func (f *fixture) flowChange(ctx context.Context, id ident.TicketID, ev tickets.WorkflowEvent, msg *tickets.NewWorkflowMessage) (*tickets.WorkflowResult, error) {
	return f.mgr.Flow().Change(ctx, ident.UserPrincipal(), id, &tickets.WorkflowChange{Event: ev, Message: msg})
}

func TestAMergedPRBeforeApprovalMovesToMergingAndTellsTheUser(t *testing.T) {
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
		require.NoError(t, f.mgr.Review(ctx, ident.AgentPrincipal(dev.ID, tk.ID), "submit", "https://example.test/pr/5", "ready"))
	})
	f.await(agents.EventFinished, of(dev.ID))
	f.await(agents.EventSpawned, heldFor(tk.ID))
	f.mgr.WaitStarts()
	_, err := f.flowChange(ctx, tk.ID, tickets.WorkflowPRMerged{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}},
		PR:                "https://example.test/pr/5", Head: "https://example.test/pr/5",
	}, nil)
	require.NoError(t, err)
	wf, err := f.workflow(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, "merging", string(wf.Stage))
	assert.True(t, wf.Ctx.MergedWithoutReview, "merged before the tickets approval is recorded")
	got, err := f.tickets.Get(ctx, tk.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusInProgress, got.Status)
	// The system won't close a task merged without review: a lead with a
	// reason (or the user) must mark it done.
	_, err = f.flowChange(ctx, tk.ID, tickets.WorkflowMarkDone{
		WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}},
		Reason:            "merged by hand",
	}, nil)
	require.ErrorIs(t, err, tickets.ErrWorkflowRefused)
}
