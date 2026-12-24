package daemon

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// The daemon's own passes run on a timer, against its start and its stop:
// these call them, so that each runs over the same tickets every time. The
// workflow is off, so that the timed ones don't run too.

func canceled(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	return ctx
}

func (f *forgeDaemon) row(id ident.TicketID, change func(*state.Workflow)) {
	f.t.Helper()
	wf, err := f.state.Workflow.Get(f.t.Context(), id)
	require.NoError(f.t, err)
	change(wf)
	require.NoError(f.t, f.state.Workflow.Upsert(f.t.Context(), wf))
}

func (f *forgeDaemon) cancel(id ident.TicketID) {
	f.t.Helper()
	_, err := f.tickets.Update(f.t.Context(), ident.UserPrincipal(), id, &tickets.TicketChange{Status: new(tickets.StatusCancelled)})
	require.NoError(f.t, err)
}

func epic(wf *state.Workflow) { wf.Kind = "epic" }

func TestTheLeadOfAnOpenEpicIsAskedWhatIsStuck(t *testing.T) {
	t.Parallel()
	f := newForgeDaemon(t, "")
	child, dropped, other := f.task("child", ""), f.task("dropped", ""), f.task("someone else's", "")
	leaderless, over := f.task("no lead", ""), f.task("over", "")
	f.row(child, func(wf *state.Workflow) { wf.Parent = "#" + f.ticket })
	f.row(dropped, func(wf *state.Workflow) { wf.EpicID = f.ticket })
	f.row(other, func(wf *state.Workflow) { wf.EpicID = leaderless })
	f.row(leaderless, epic)
	f.row(over, epic)
	f.cancel(dropped)
	f.cancel(over)
	require.NoError(t, f.askLeads(t.Context()))
	assert.Empty(t, f.told(), "a task's agent leads nothing")

	f.row(f.ticket, epic)
	require.NoError(t, f.askLeads(t.Context()))
	msgs := f.told()
	require.Len(t, msgs, 1)
	said := msgs[0].Body
	assert.Contains(t, said, "epic "+string(f.ticket)+" is still open with active tickets: #"+string(child)+" preparing/approved. Check")
	require.ErrorIs(t, f.askLeads(canceled(t)), context.Canceled)
}

func TestNoLeadIsAskedWithTheWorkflowOff(t *testing.T) {
	t.Parallel()
	f := newForgeDaemon(t, "")
	f.row(f.ticket, epic)
	require.NoError(t, f.sweepLeads(t.Context()))
	assert.Empty(t, f.told())
}

func TestThePollFindsAMergeThatNoWebhookToldOf(t *testing.T) {
	t.Parallel()
	f := newForgeDaemon(t, "")
	ctx := t.Context()
	child, open, working, unproven := f.task("child", ""), f.task("open", ""), f.task("working", ""), f.task("unproven", "")
	f.row(child, func(wf *state.Workflow) { wf.EpicID = f.ticket })
	f.row(working, func(wf *state.Workflow) { wf.Stage = "dev_working" })
	for id, st := range map[ident.TicketID]string{child: "merged", open: "open", working: "merged", unproven: "merged"} {
		require.NoError(t, f.state.Reviews.Put(ctx, &state.Review{Ticket: id, Repo: "app", URL: pull12, Number: 12, State: st, Verified: id != unproven}))
	}

	require.NoError(t, f.sweepWorkflow(ctx))
	assert.Equal(t, "merging", f.stage(child))
	assert.Equal(t, "approved", f.stage(open))
	assert.Equal(t, "approved", f.stage(unproven), "a link from before store ids may be another slop-bot's PR")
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
