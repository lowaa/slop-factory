package daemon

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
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

	_, err = control.Call(ctx, user, api.AddBlockerRoute, &api.NewBlocker{On: tk.ID}, control.Params(tk.ID))
	assert.ErrorIs(t, err, tickets.ErrCycle, "a ticket waiting on itself")
	_, err = control.Call(ctx, user, api.AssignRoute, &api.Assign{}, control.Params("999"))
	assert.ErrorIs(t, err, tickets.ErrNotFound)
	_, err = control.Call(ctx, user, api.CommentRoute, &api.NewComment{Body: "a\x00b"}, control.Params(tk.ID))
	assert.ErrorIs(t, err, tickets.ErrInvalid)
	_, err = control.Call(ctx, user, api.UpdateTicketRoute, &api.TicketChange{Status: new("done")}, control.Params(tk.ID))
	assert.ErrorIs(t, err, tickets.ErrInvalidTransition, "open can't go straight to done")
}

func TestAReviewDecisionOverTheSocketUpdatesTheWorkflow(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, []byte("user: ada\nharnesses: {claude-code: {}}\nworkflow: {enabled: true}\n"))
	run(t, d, p)
	ctx := context.Background()
	user := userClient(p)

	tk, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "epic", Status: "open"})
	require.NoError(t, err)
	wf, err := d.state.Workflow.Get(ctx, ident.TicketID(tk.ID))
	require.NoError(t, err)
	wf.Stage, wf.Role = "in_review", "lead"
	require.NoError(t, d.state.Workflow.Upsert(ctx, wf))

	approved, err := control.Call(ctx, user, api.ReviewDecisionRoute, &api.ReviewDecision{Action: "approve", Comment: "looks good"}, control.Params(tk.ID))
	require.NoError(t, err)
	require.NotNil(t, approved.Workflow)
	assert.Equal(t, "approved", approved.Workflow.Stage)
	shown, err := control.Call(ctx, user, api.GetTicketRoute, nil, control.Params(tk.ID))
	require.NoError(t, err)
	require.Len(t, shown.Comments, 1)
	assert.Equal(t, "looks good", shown.Comments[0].Body)

	_, err = control.Call(ctx, user, api.ReviewDecisionRoute, &api.ReviewDecision{Action: "request-changes"}, control.Params(tk.ID))
	assert.Equal(t, http.StatusConflict, errStatus(t, err), "already approved, not in review")
	_, err = control.Call(ctx, user, api.ReviewDecisionRoute, &api.ReviewDecision{Action: "reject"}, control.Params(tk.ID))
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

	wf, err := d.state.Workflow.Get(ctx, ident.TicketID(task.ID))
	require.NoError(t, err)
	assert.Equal(t, "task", wf.Kind)
	assert.Equal(t, "dev", wf.Role)
	assert.Equal(t, "dev_ready", wf.Stage)
	assert.Equal(t, ident.TicketID(epic.ID), wf.Parent)
	assert.Equal(t, ident.TicketID(epic.ID), wf.EpicID)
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
	child, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "child", Kind: "task", Parent: epic.ID, Status: "preparing"})
	require.NoError(t, err)
	wf, err := d.state.Workflow.Get(ctx, ident.TicketID(child.ID))
	require.NoError(t, err)
	wf.Stage, wf.Role = "merging", ""
	require.NoError(t, d.state.Workflow.Upsert(ctx, wf))

	lead := liveAgent(t, d, p, epic.ID)
	closed, err := control.Call(ctx, lead, api.UpdateTicketRoute, &api.TicketChange{Status: new("done"), Comment: new("merged and verified")}, control.Params(child.ID))
	require.NoError(t, err)
	assert.Equal(t, "done", closed.Status)
	require.NotNil(t, closed.Workflow)
	assert.Equal(t, "done", closed.Workflow.Stage)
	assert.Equal(t, "", closed.Workflow.Role)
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
	_, err = control.Call(ctx, user, api.UpdateTicketRoute, &api.TicketChange{Title: &title}, control.Params(tk.ID))
	require.NoError(t, err)
	assert.Eventually(t, func() bool {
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
	}, 5*time.Second, 20*time.Millisecond)
}
