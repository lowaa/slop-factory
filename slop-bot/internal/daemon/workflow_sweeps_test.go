package daemon

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// The daemon's own passes run on a timer, against its start and its stop:
// these call them, so that each runs over the same tickets every time.

func canceled(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	return ctx
}

// newWorkflowDaemon is a forge daemon with no ticket yet, so a test can put
// tickets in the exact workflow row it needs.
func newWorkflowDaemon(t *testing.T, extra string) (*forgeDaemon, *paths.Paths) {
	t.Helper()
	p := testPaths(t)
	d := newDaemonWithConfig(t, p, fmt.Appendf(nil,
		"user: ada\nharnesses: {claude-code: {}}\nrepos: [{name: app, path: %s, project: Owner/App}]\n%s", t.TempDir(), extra))
	f := &forgeDaemon{Daemon: d, t: t, gh: &gh{login: "Ada-Login"}, user: userClient(p)}
	d.ghLogin.commands = f.gh
	run(t, d, p)
	return f, p
}

// workflowTicket files a ticket with an imported workflow row.
func (f *forgeDaemon) workflowTicket(title string, w *tickets.Workflow) ident.TicketID {
	f.t.Helper()
	tk, err := f.Daemon.tickets.Create(f.t.Context(), ident.UserPrincipal(), &tickets.NewTicket{Title: title})
	require.NoError(f.t, err)
	id := ident.TicketID(tk.ID)
	w.Ticket = id
	if w.Ctx.Kind == "" {
		w.Ctx.Kind = tickets.WorkflowTask
	}
	_, err = f.Daemon.tickets.ImportWorkflow(f.t.Context(), ident.UserPrincipal(), w)
	require.NoError(f.t, err)
	_, err = f.Daemon.tickets.Claim(f.t.Context(), ident.UserPrincipal(), id, &tickets.Machine{ID: f.Daemon.machine})
	require.NoError(f.t, err)
	return id
}

func (f *forgeDaemon) cancel(id ident.TicketID) {
	f.t.Helper()
	_, err := f.Daemon.agents.Flow().Change(f.t.Context(), ident.UserPrincipal(), id, &tickets.WorkflowChange{
		Event: tickets.WorkflowCancel{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}},
	})
	require.NoError(f.t, err)
}

func TestTheLeadOfAnOpenEpicIsAskedWhatIsStuck(t *testing.T) {
	t.Parallel()
	f, p := newWorkflowDaemon(t, "")
	epicID := f.workflowTicket("epic", &tickets.Workflow{Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}})
	liveAgent(t, f.Daemon, p, string(epicID))
	child := f.workflowTicket("child", &tickets.Workflow{Stage: tickets.StageApproved, Parent: epicID, Epic: epicID})
	dropped := f.workflowTicket("dropped", &tickets.Workflow{Stage: tickets.StageApproved, Epic: epicID})
	other := f.workflowTicket("someone else's", &tickets.Workflow{Stage: tickets.StageApproved, Epic: "elsewhere"})
	leaderless := f.workflowTicket("no lead", &tickets.Workflow{Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}})
	f.workflowTicket("under the leaderless epic", &tickets.Workflow{Stage: tickets.StageApproved, Epic: leaderless})
	over := f.workflowTicket("over", &tickets.Workflow{Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}})
	_ = other
	f.cancel(dropped)
	f.cancel(over)
	require.NoError(t, f.askLeads(t.Context()))
	msgs := f.told()
	require.Len(t, msgs, 1)
	said := msgs[0].Body
	assert.Contains(t, said, "epic "+string(epicID)+" is still open with active tickets: #"+string(child)+" ")
	assert.Contains(t, said, "/approved")
	assert.NotContains(t, said, "#"+string(dropped))
	assert.NotContains(t, said, "#"+string(other))
	require.ErrorIs(t, f.askLeads(canceled(t)), context.Canceled)
}

func TestATasksAgentLeadsNothing(t *testing.T) {
	t.Parallel()
	f, p := newWorkflowDaemon(t, "")
	taskID := f.workflowTicket("task", &tickets.Workflow{Stage: tickets.StageApproved})
	liveAgent(t, f.Daemon, p, string(taskID))
	require.NoError(t, f.askLeads(t.Context()))
	assert.Empty(t, f.told())
}

func TestAnExplicitWorkflowEpicIsSweptWithTheDefaultOff(t *testing.T) {
	t.Parallel()
	f, p := newWorkflowDaemon(t, "")
	epicID := f.workflowTicket("epic", &tickets.Workflow{Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}})
	liveAgent(t, f.Daemon, p, string(epicID))
	require.NoError(t, f.sweepLeads(t.Context()))
	require.Len(t, f.told(), 1)
	assert.Contains(t, f.told()[0].Body, "Periodic sweep")
}

func TestThePollFindsAMergeThatNoWebhookToldOf(t *testing.T) {
	t.Parallel()
	f, p := newWorkflowDaemon(t, "")
	ctx := t.Context()
	epicID := f.workflowTicket("epic", &tickets.Workflow{Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}})
	liveAgent(t, f.Daemon, p, string(epicID))
	child := f.workflowTicket("child", &tickets.Workflow{
		Stage: tickets.StageApproved, Parent: epicID, Epic: epicID,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "a1", PRs: []tickets.PullRequest{{ID: pull12, Head: "h1"}}},
	})
	open := f.workflowTicket("open", &tickets.Workflow{Stage: tickets.StageApproved, Parent: epicID, Epic: epicID,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, PRs: []tickets.PullRequest{{ID: pull12, Head: "h1"}}}})
	working := f.workflowTicket("working", &tickets.Workflow{Stage: tickets.StageDevWorking, Parent: epicID, Epic: epicID})
	for id, st := range map[ident.TicketID]string{child: "merged", open: "open", working: "merged"} {
		require.NoError(t, f.state.Reviews.Put(ctx, &state.Review{Ticket: id, Repo: "app", URL: pull12, Number: 12, Head: "h1", State: st, Verified: true}))
	}

	require.NoError(t, f.sweepWorkflow(ctx))
	assert.Equal(t, "merging", f.stage(child))
	assert.Equal(t, "approved", f.stage(open))
	assert.Equal(t, "dev_working", f.stage(working), "it isn't in review")
	require.NoError(t, f.sweepWorkflow(ctx))
	told := 0
	for _, m := range f.told() {
		if strings.Contains(m.Body, "PR merged for ticket "+string(child)) {
			told++
		}
	}
	assert.Equal(t, 1, told, "once, to its lead")
	require.ErrorIs(t, f.sweepWorkflow(canceled(t)), context.Canceled)
}

// The workflow flag being off must not switch off the poll for tickets that
// are already in the workflow.
func TestTheWorkflowPollStillSweepsRowsWhenTheWorkflowIsOff(t *testing.T) {
	t.Parallel()
	f, _ := newWorkflowDaemon(t, "")
	ctx := t.Context()
	id := f.workflowTicket("child", &tickets.Workflow{
		Stage: tickets.StageApproved,
		Ctx:   tickets.WorkflowCtx{Kind: tickets.WorkflowTask, PRs: []tickets.PullRequest{{ID: pull12, Head: "h1"}}},
	})
	require.NoError(t, f.state.Reviews.Put(ctx, &state.Review{Ticket: id, Repo: "app", URL: pull12, Number: 12, Head: "h1", State: "merged", Verified: true}))
	poll, ok := f.Daemon.workflowPoll().(*pollerComponent)
	require.True(t, ok, "with tickets in it the workflow poll is not a noop even with the flag off")
	require.NoError(t, poll.Tick(ctx))
	assert.Equal(t, "merging", f.stage(id))
}

// A slop-bot from before reported every link it had to the ticket's row,
// another store's PR of the same number included. While that link is
// unverified, or once it is dropped, its merge moves nothing and its
// events reach no ticket; verified, it does both.
func TestAnUnprovenLinkTheRowNamesMovesNothing(t *testing.T) {
	t.Parallel()
	f, _ := newWorkflowDaemon(t, "")
	ctx := t.Context()
	id := f.workflowTicket("task", &tickets.Workflow{Stage: tickets.StageApproved,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, PRs: []tickets.PullRequest{{ID: pull12, Head: "h1"}}}})
	link := &state.Review{Ticket: id, Repo: "app", URL: pull12, Number: 12, Head: "h1", State: "merged"}
	require.NoError(t, f.state.Reviews.Put(ctx, link))
	routed := func() bool { return slices.Contains(f.githubWorkflowTickets(ctx, merged("12")), id) }

	require.NoError(t, f.sweepWorkflow(ctx))
	assert.Equal(t, "approved", f.stage(id), "an unverified link's merge moves nothing")
	assert.False(t, routed(), "nor routes its events")

	_, err := f.state.Reviews.Drop(ctx, link, "it merges another ticket's branch")
	require.NoError(t, err)
	assert.False(t, routed(), "a dropped link's events reach no ticket")

	link.Verified = true
	require.NoError(t, f.state.Reviews.Put(ctx, link))
	assert.True(t, routed())
	require.NoError(t, f.sweepWorkflow(ctx))
	assert.Equal(t, "merging", f.stage(id))
}
