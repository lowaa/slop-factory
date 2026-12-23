package daemon

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/claudecode"
	"github.com/lowaa/slop-factory/harness/pi"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestWillMergeAllAndPROpen(t *testing.T) {
	t.Parallel()
	assert.False(t, willMergeAll(nil, "p1"))
	assert.True(t, prOpen(&tickets.Workflow{Ctx: tickets.WorkflowCtx{PRs: []tickets.PullRequest{{ID: "p1"}}}}, "missing"))
	wf := &tickets.Workflow{Ctx: tickets.WorkflowCtx{PRs: []tickets.PullRequest{
		{ID: "p1", Head: "h1"}, {ID: "p2", Head: "h2", Merged: true},
	}}}
	assert.True(t, willMergeAll(wf, "p1"))
	assert.False(t, willMergeAll(wf, "p2"))
	assert.False(t, prOpen(wf, "p2"))
	assert.True(t, prKnown(wf, "p1"))
	assert.False(t, prKnown(wf, "missing"))
	assert.Nil(t, prMergedMessage(wf, "1", "p1"), "no lead to tell")
}

func TestMergedAndClosedWithoutATargetAreIgnored(t *testing.T) {
	t.Parallel()
	f := newForgeDaemon(t, "")
	ctx := context.Background()
	f.reportPRMerged(ctx, ident.TicketID("999"), "", "")
	f.reportPRMerged(ctx, f.ticket, "", "head")
	f.reportPRClosed(ctx, f.ticket, "")
	f.reportPRHeadMoved(ctx, f.ticket, "", "head")
	f.reportPROpened(ctx, f.ticket, "", "head")
	f.reportPROpened(ctx, f.ticket, "pr", "")
}

func TestAnOlderServerWithTheWorkflowOffStillListsAndReports(t *testing.T) {
	t.Parallel()
	d, user, _ := zzRemote(t, "GetWorkflow", "ListWorkflows")
	ctx := t.Context()
	assert.Empty(t, d.workflowRows(ctx))
	_, err := control.Call(ctx, user, api.ListTicketsRoute, nil)
	require.NoError(t, err)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	assert.Empty(t, d.workflowRows(canceled))
	f := &forgeDaemon{Daemon: d, t: t, user: user}
	f.reportPROpened(canceled, ident.TicketID("missing"), "https://github.com/owner/app/pull/9", "h")
}

func TestHarnessesNamesAreSorted(t *testing.T) {
	t.Parallel()
	d := guardedDaemon(nil, map[string]*config.HarnessConfig{
		pi.Name: {Driver: pi.Driver}, claudecode.Name: {Driver: claudecode.Driver},
	})
	hs, err := d.buildHarnesses()
	require.NoError(t, err)
	require.Equal(t, []string{claudecode.Name, pi.Name}, hs.Names())
}

func TestAWorkflowStatusChangeNotifiesItsOwner(t *testing.T) {
	t.Parallel()
	f, p := newWorkflowDaemon(t, "")
	ctx := t.Context()
	id := f.workflowTicket("task", &tickets.Workflow{
		Stage: tickets.StageDone,
		Ctx:   tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "a1"},
	})
	liveAgent(t, f.Daemon, p, string(id))
	reopen := "open"
	_, err := control.Call(ctx, f.user, api.UpdateTicketRoute, &api.TicketChange{Status: &reopen}, control.Params(string(id)))
	require.NoError(t, err)
	var found bool
	for _, m := range f.told() {
		if strings.Contains(m.Body, "status -> open") {
			found = true
			break
		}
	}
	assert.True(t, found, "the owner gets the workflow status-change notice: %+v", f.told())
}
