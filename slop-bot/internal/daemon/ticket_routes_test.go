package daemon

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func ids(ts *[]api.Ticket) []string {
	out := []string{}
	for _, t := range *ts {
		out = append(out, t.ID)
	}
	return out
}

// The ticket routes carry what the ticket service does over the socket:
// list's filters, a ticket's blockers both ways, assigning, and a blocker
// added and removed (with whether it changed anything).
func TestTheTicketRoutesRoundTrip(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	ctx := context.Background()
	user := userClient(p)

	// Neither is open and assigned at once, or the scheduler would start an
	// agent on it: this test is about the routes.
	first, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "first", Status: "open"})
	require.NoError(t, err)
	second, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "second", Status: "open"})
	require.NoError(t, err)
	_, err = control.Call(ctx, user, api.UpdateTicketRoute, &api.TicketChange{Status: new("cancelled")}, control.Params(second.ID))
	require.NoError(t, err)
	second, err = control.Call(ctx, user, api.AssignRoute, &api.Assign{Assignee: "me"}, control.Params(second.ID))
	require.NoError(t, err)
	assert.NotEmpty(t, second.Assignee)

	all, err := control.Call(ctx, user, api.ListTicketsRoute, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{first.ID, second.ID}, ids(all))

	mine, err := control.Call(ctx, user, api.ListTicketsRoute, nil, control.Query(url.Values{"assignee": {"me"}}))
	require.NoError(t, err)
	assert.Equal(t, []string{second.ID}, ids(mine), "me is the user")
	unassigned, err := control.Call(ctx, user, api.ListTicketsRoute, nil, control.Query(url.Values{"assignee": {""}}))
	require.NoError(t, err)
	assert.Equal(t, []string{first.ID}, ids(unassigned))

	inProgress, err := control.Call(ctx, user, api.ListTicketsRoute, nil, control.Query(url.Values{"status": {"in_progress,done"}}))
	require.NoError(t, err)
	assert.Empty(t, *inProgress)
	either, err := control.Call(ctx, user, api.ListTicketsRoute, nil, control.Query(url.Values{"status": {"cancelled", "open"}}))
	require.NoError(t, err)
	assert.Len(t, *either, 2, "a status filter repeats, and a value lists several")
	cancelled, err := control.Call(ctx, user, api.ListTicketsRoute, nil, control.Query(url.Values{"status": {"cancelled"}}))
	require.NoError(t, err)
	assert.Equal(t, []string{second.ID}, ids(cancelled))

	// Blockers, added and removed, are seen from both ends.
	added, err := control.Call(ctx, user, api.AddBlockerRoute, &api.NewBlocker{On: first.ID}, control.Params(second.ID))
	require.NoError(t, err)
	assert.True(t, added.Changed)
	assert.Equal(t, []api.TicketRef{{ID: first.ID, Title: "first", Status: "open"}}, added.Ticket.BlockedBy)
	again, err := control.Call(ctx, user, api.AddBlockerRoute, &api.NewBlocker{On: first.ID}, control.Params(second.ID))
	require.NoError(t, err)
	assert.False(t, again.Changed, "the same edge twice changes nothing")

	got, err := control.Call(ctx, user, api.GetTicketRoute, nil, control.Params(second.ID))
	require.NoError(t, err)
	require.NotNil(t, got.Blockers)
	require.Len(t, got.Blockers.BlockedBy, 1)
	assert.Equal(t, first.ID, got.Blockers.BlockedBy[0].Ticket.ID)
	assert.Equal(t, api.Principal{Kind: "user"}, got.Blockers.BlockedBy[0].AddedBy)
	blocker, err := control.Call(ctx, user, api.GetTicketRoute, nil, control.Params(first.ID))
	require.NoError(t, err)
	require.Len(t, blocker.Blockers.Blocks, 1)
	assert.Equal(t, second.ID, blocker.Blockers.Blocks[0].Ticket.ID)

	removed, err := control.Call(ctx, user, api.RemoveBlockerRoute, nil, control.Params(second.ID, first.ID))
	require.NoError(t, err)
	assert.True(t, removed.Changed)
	assert.Empty(t, removed.Ticket.BlockedBy)
	removed, err = control.Call(ctx, user, api.RemoveBlockerRoute, nil, control.Params(second.ID, first.ID))
	require.NoError(t, err)
	assert.False(t, removed.Changed)

	// Assigning and unassigning.
	cleared, err := control.Call(ctx, user, api.AssignRoute, &api.Assign{}, control.Params(second.ID))
	require.NoError(t, err)
	assert.Empty(t, cleared.Assignee)
}

func TestTheTicketRoutesAnswerWhatTheRulesRefuse(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	ctx := context.Background()
	user := userClient(p)
	tk, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "t", Status: "open"})
	require.NoError(t, err)

	_, err = control.Call(ctx, user, api.GetTicketRoute, nil, control.Params("999"))
	require.ErrorIs(t, err, tickets.ErrNotFound)
	var apiErr *control.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusNotFound, apiErr.Status)

	_, err = control.Call(ctx, user, api.AddBlockerRoute, &api.NewBlocker{On: tk.ID}, control.Params(string(tk.ID)))
	assert.ErrorIs(t, err, tickets.ErrCycle, "a ticket waiting on itself")
	_, err = control.Call(ctx, user, api.AssignRoute, &api.Assign{}, control.Params("999"))
	assert.ErrorIs(t, err, tickets.ErrNotFound)
	_, err = control.Call(ctx, user, api.CommentRoute, &api.NewComment{Body: "a\x00b"}, control.Params(string(tk.ID)))
	assert.ErrorIs(t, err, tickets.ErrInvalid)
	_, err = control.Call(ctx, user, api.UpdateTicketRoute, &api.TicketChange{Status: new("done")}, control.Params(string(tk.ID)))
	assert.ErrorIs(t, err, tickets.ErrInvalidTransition, "open can't go straight to done")
}

func TestAReviewDecisionOverTheSocketUpdatesTheWorkflow(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte("user: ada\nharnesses: {claude-code: {}}\nworkflow: {enabled: true}\n"))
	run(t, d, p)
	ctx := context.Background()
	user := userClient(p)

	tk, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "epic", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = d.tickets.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageInReview,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic},
	})
	require.NoError(t, err)

	approved, err := control.Call(ctx, user, api.ReviewDecisionRoute, &api.ReviewDecision{Action: "approve", Comment: "looks good"}, control.Params(string(tk.ID)))
	require.NoError(t, err)
	require.NotNil(t, approved.Workflow)
	assert.Equal(t, "approved", approved.Workflow.Stage)
	shown, err := control.Call(ctx, user, api.GetTicketRoute, nil, control.Params(string(tk.ID)))
	require.NoError(t, err)
	require.Len(t, shown.Comments, 1)
	assert.Equal(t, "looks good", shown.Comments[0].Body)

	_, err = control.Call(ctx, user, api.ReviewDecisionRoute, &api.ReviewDecision{Action: "request-changes"}, control.Params(string(tk.ID)))
	assert.Equal(t, http.StatusConflict, errStatus(t, err), "already approved, not in review")
	_, err = control.Call(ctx, user, api.ReviewDecisionRoute, &api.ReviewDecision{Action: "reject"}, control.Params(string(tk.ID)))
	assert.ErrorIs(t, err, agents.ErrUnknownAction)
	_, err = control.Call(ctx, user, api.ReviewDecisionRoute, &api.ReviewDecision{Action: "approve"}, control.Params("999"))
	assert.Equal(t, http.StatusNotFound, errStatus(t, err))
}

func TestCreatingAHumanTaskFilesADevReadyRowUnderItsParent(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte("user: ada\nharnesses: {claude-code: {}}\nworkflow: {enabled: true}\n"))
	run(t, d, p)
	ctx := context.Background()
	user := userClient(p)

	epic, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "epic", Status: "open", Kind: "epic"})
	require.NoError(t, err)
	task, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "task", Kind: "task", Parent: epic.ID})
	require.NoError(t, err)
	assert.Equal(t, "open", task.Status, "a human task starts open even without an explicit status")
	require.NotNil(t, task.Workflow)
	assert.Equal(t, "task", task.Workflow.Kind)

	wf, err := d.tickets.GetWorkflow(ctx, ident.TicketID(task.ID))
	require.NoError(t, err)
	assert.Equal(t, tickets.WorkflowTask, wf.Ctx.Kind)
	assert.Equal(t, "dev", teamflow.AgentRoleFor(wf))
	assert.Equal(t, tickets.StageDevReady, wf.Stage)
	assert.Equal(t, ident.TicketID(epic.ID), wf.Parent)
	assert.Equal(t, ident.TicketID(epic.ID), wf.Epic)
}

func TestAnAgentFiledWorkflowTaskStartsPreparing(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte("user: ada\nharnesses: {claude-code: {}}\nworkflow: {enabled: true}\n"))
	run(t, d, p)
	ctx := context.Background()
	user := userClient(p)

	epic, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "epic", Kind: "epic"})
	require.NoError(t, err)
	agent := liveAgent(t, d, p, epic.ID)
	task, err := control.Call(ctx, agent, api.CreateTicketRoute, &api.NewTicket{Title: "child task", Kind: "task", Parent: epic.ID})
	require.NoError(t, err)
	assert.Equal(t, "preparing", task.Status)
	require.NotNil(t, task.Workflow)
	assert.Equal(t, "task", task.Workflow.Kind)
	assert.Equal(t, "dev", task.Workflow.Role)
	assert.Equal(t, "dev_ready", task.Workflow.Stage)
}

func TestLeadClosesMergedWorkflowChildFromPreparing(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte("user: ada\nharnesses: {claude-code: {}}\nworkflow: {enabled: true}\n"))
	run(t, d, p)
	ctx := context.Background()
	user := userClient(p)

	epic, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "epic", Kind: "epic"})
	require.NoError(t, err)
	lead := liveAgent(t, d, p, epic.ID)
	childTk, err := d.tickets.Create(ctx, ident.AgentPrincipal("a1", ident.TicketID(epic.ID)), &tickets.NewTicket{Title: "child", Status: tickets.StatusPreparing})
	require.NoError(t, err)
	child := api.Ticket{ID: string(childTk.ID)}
	_, err = d.tickets.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: childTk.ID, Stage: tickets.StageDevReady, Parent: ident.TicketID(epic.ID), Epic: ident.TicketID(epic.ID),
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "a1"},
	})
	require.NoError(t, err)
	closed, err := control.Call(ctx, lead, api.UpdateTicketRoute, &api.TicketChange{Status: new("done"), Comment: new("merged and verified")}, control.Params(child.ID))
	require.NoError(t, err)
	assert.Equal(t, "done", closed.Status)
	require.NotNil(t, closed.Workflow)
	assert.Equal(t, "done", closed.Workflow.Stage)
	assert.Equal(t, "", closed.Workflow.Role)
	_ = lead
	shown, err := control.Call(ctx, user, api.GetTicketRoute, nil, control.Params(child.ID))
	require.NoError(t, err)
	require.Len(t, shown.Comments, 1)
	assert.Equal(t, "merged and verified", shown.Comments[0].Body)
}

func TestUserTicketsUseTheConfiguredAutoMergeDefault(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte("user: ada\nharnesses: {claude-code: {}}\nauto_merge_default: true\n"))
	run(t, d, p)
	ctx := context.Background()
	user := userClient(p)

	defaulted, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "defaulted", Status: "open"})
	require.NoError(t, err)
	assert.True(t, defaulted.AutoMerge, "an omitted auto_merge takes the config default")
	off := false
	overridden, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "explicit off", Status: "open", AutoMerge: &off})
	require.NoError(t, err)
	assert.False(t, overridden.AutoMerge, "an explicit false overrides the config default")
	on := true
	explicit, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "explicit on", Status: "open", AutoMerge: &on})
	require.NoError(t, err)
	assert.True(t, explicit.AutoMerge)
}

func TestActivityListsRecentTicketEventsNewestFirst(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	ctx := context.Background()
	user := userClient(p)

	tk, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "activity ticket", Status: "open"})
	require.NoError(t, err)
	title := "renamed activity ticket"
	_, err = control.Call(ctx, user, api.UpdateTicketRoute, &api.TicketChange{Title: &title}, control.Params(string(tk.ID)))
	require.NoError(t, err)
	testwait.Until(t, "the ticket's created and updated events", func() bool {
		events, err := d.state.Events.Recent(ctx, 100)
		if err != nil {
			return false
		}
		var types []api.EventType
		for _, ev := range events {
			if string(ev.Ticket) == string(tk.ID) {
				types = append(types, api.EventType(ev.Type))
			}
		}
		return len(types) >= 2 && types[0] == api.EventTicketCreated && types[1] == api.EventTicketUpdated
	})
}

func TestApprovalNamesTheShownCommitsAndRefusesWhenTheyMoved(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte(workflowOn))
	run(t, d, p)
	ctx := context.Background()
	user := userClient(p)
	raw, err := d.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "PR task", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = d.tickets.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: raw.ID, Stage: tickets.StageInReview,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, PRs: []tickets.PullRequest{{ID: "pr-1", Head: "h1"}}},
	})
	require.NoError(t, err)
	shown, err := control.Call(ctx, user, api.GetTicketRoute, nil, control.Params(string(raw.ID)))
	require.NoError(t, err)
	require.NotNil(t, shown.Workflow)
	require.Len(t, shown.Workflow.PRs, 1)
	assert.Equal(t, "pr-1", shown.Workflow.PRs[0].ID)
	assert.Equal(t, "h1", shown.Workflow.PRs[0].Head)

	_, err = control.Call(ctx, user, api.ReviewDecisionRoute, &api.ReviewDecision{
		Action: "approve", Reviewed: map[string]string{"pr-1": "old-head"},
	}, control.Params(string(raw.ID)))
	require.Error(t, err)
	wf, err := d.tickets.GetWorkflow(ctx, raw.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageInReview, wf.Stage, "a moved head refuses the approval")

	// The pull request moves; approving the head the page was drawn with is
	// refused again, and approving the new head succeeds.
	_, err = d.agents.Flow().Change(ctx, ident.UserPrincipal(), raw.ID, &tickets.WorkflowChange{
		Event: tickets.WorkflowPRHeadMoved{
			WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}},
			PR:                "pr-1", Head: "h2",
		},
	})
	require.NoError(t, err)
	_, err = control.Call(ctx, user, api.ReviewDecisionRoute, &api.ReviewDecision{
		Action: "approve", Reviewed: map[string]string{"pr-1": "h1"},
	}, control.Params(string(raw.ID)))
	require.Error(t, err)
	_, err = control.Call(ctx, user, api.ReviewDecisionRoute, &api.ReviewDecision{
		Action: "approve", Reviewed: map[string]string{"pr-1": "h2"},
	}, control.Params(string(raw.ID)))
	require.NoError(t, err)
	wf, err = d.tickets.GetWorkflow(ctx, raw.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageApproved, wf.Stage)
}

func TestTheSweepReportsEveryPRStateAndTheChartMovesTheTicket(t *testing.T) {
	t.Parallel()
	f := newForgeDaemon(t, "")
	ctx := context.Background()
	id := f.task("sweep", pull12)
	// Closed PR returns the ticket to the dev.
	f.reportPRClosed(ctx, id, pull12)
	assert.Equal(t, "changes_requested", f.stage(id))

	id2 := f.task("head moved", pull12)
	f.reportPRHeadMoved(ctx, id2, pull12, "new-head")
	wf, err := f.tickets.GetWorkflow(ctx, id2)
	require.NoError(t, err)
	assert.Equal(t, "new-head", wf.Ctx.PRs[0].Head)

	id3 := f.task("sweep state", pull12)
	wf3, err := f.tickets.GetWorkflow(ctx, id3)
	require.NoError(t, err)
	f.reportReviewState(ctx, id3, wf3.Ctx.PRs[0], state.Review{URL: pull12, State: "open", Head: "seen"})
	wf3, err = f.tickets.GetWorkflow(ctx, id3)
	require.NoError(t, err)
	assert.Equal(t, "seen", wf3.Ctx.PRs[0].Head)
	f.reportReviewState(ctx, id3, wf3.Ctx.PRs[0], state.Review{URL: pull12, State: "closed"})
	assert.Equal(t, "changes_requested", f.stage(id3))
	id4 := f.task("merged", pull12)
	wf4, err := f.tickets.GetWorkflow(ctx, id4)
	require.NoError(t, err)
	f.reportReviewState(ctx, id4, wf4.Ctx.PRs[0], state.Review{URL: pull12, State: "merged", Head: "seen"})
	// Merged before approval is flagged, so the system won't close it.
	assert.Equal(t, "merging", f.stage(id4))
	assert.True(t, sweepableStage(tickets.StageInReview))
	assert.False(t, sweepableStage(tickets.StageDone))

	// The sweep helpers walk a ticket's PRs too.
	id5 := f.task("sweep ticket", pull12)
	wf5, err := f.tickets.GetWorkflow(ctx, id5)
	require.NoError(t, err)
	f.sweepTicket(ctx, wf5, []state.Review{{URL: pull12, State: "open", Head: "moved"}})
	f.sweepPR(ctx, wf5, wf5.Ctx.PRs[0], []state.Review{{URL: "other", State: "merged"}})
}

func TestCancellingAndReopeningAWorkflowTicketGoesThroughTheChart(t *testing.T) {
	t.Parallel()
	f := newForgeDaemon(t, "")
	ctx := context.Background()
	id := f.task("cancel me", "")
	// The lead/agent path can cancel an open workflow task.
	other, err := f.Daemon.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "cancel", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = f.Daemon.tickets.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: other.ID, Stage: tickets.StageDevWorking, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	_, err = control.Call(ctx, f.user, api.UpdateTicketRoute, &api.TicketChange{Status: new("cancelled")}, control.Params(string(other.ID)))
	require.NoError(t, err)
	wf, err := f.tickets.GetWorkflow(ctx, other.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageCancelled, wf.Stage)
	// A person cancelling an epic also cancels its open children.
	epic, err := f.Daemon.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "epic", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = f.Daemon.tickets.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: epic.ID, Stage: tickets.StageLeadWorking, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead"},
	})
	require.NoError(t, err)
	child, err := f.Daemon.tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "child", Status: tickets.StatusOpen})
	require.NoError(t, err)
	_, err = f.Daemon.tickets.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: child.ID, Stage: tickets.StageDevWorking, Parent: epic.ID, Epic: epic.ID,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead", Dev: "dev"},
	})
	require.NoError(t, err)
	_, err = control.Call(ctx, f.user, api.UpdateTicketRoute, &api.TicketChange{Status: new("cancelled"), WithChildren: true}, control.Params(string(epic.ID)))
	require.NoError(t, err)
	childWf, err := f.tickets.GetWorkflow(ctx, child.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageCancelled, childWf.Stage)
	childTicket, err := f.tickets.Get(ctx, child.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StatusCancelled, childTicket.Status)

	// Only a person reopens a cancelled workflow ticket.
	_, err = control.Call(ctx, f.user, api.UpdateTicketRoute, &api.TicketChange{Status: new("open")}, control.Params(string(other.ID)))
	require.NoError(t, err)
	wf, err = f.tickets.GetWorkflow(ctx, other.ID)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDevReady, wf.Stage)
	_ = id
}
