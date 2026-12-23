package daemon

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/briefing"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const (
	workflowOff = "user: ada\nharnesses: {claude-code: {}}\n"
	workflowOn  = "user: ada\nharnesses: {claude-code: {}}\nworkflow: {enabled: true}\n"
)

// An agent's filing outside the workflow is another agent's to finish once
// it is taken on: filing it gives no right to mark it done. Rows the
// workflow left behind when it was turned off give none either.
func TestOutsideTheWorkflowAFilerCantFinishItsFiling(t *testing.T) {
	t.Parallel()
	for name, leftover := range map[string]bool{"no workflow row": false, "a leftover workflow row": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := testPaths(t)
			d := newDaemonWithConfig(t, p, []byte(workflowOff))
			run(t, d, p)
			ctx := context.Background()
			user := userClient(p)
			mine, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "mine"})
			require.NoError(t, err)
			agent := liveAgent(t, d, p, mine.ID)
			filed, err := control.Call(ctx, agent, api.CreateTicketRoute, &api.NewTicket{Title: "follow-up"})
			require.NoError(t, err)
			assert.Equal(t, mine.ID, filed.Parent)
			if leftover {
				_, err = d.state.Workflow.Ensure(ctx, &state.Workflow{TicketID: ident.TicketID(filed.ID), Kind: "task",
					Role: briefing.RoleDev, Stage: "merging", Parent: ident.TicketID(mine.ID), EpicID: ident.TicketID(mine.ID)})
				require.NoError(t, err)
			}
			for _, st := range []string{"open", "in_progress"} {
				_, err = control.Call(ctx, user, api.UpdateTicketRoute, &api.TicketChange{Status: new(st)}, control.Params(filed.ID))
				require.NoError(t, err)
			}

			_, err = control.Call(ctx, agent, api.UpdateTicketRoute, &api.TicketChange{Status: new("done"), Comment: new("merged")}, control.Params(filed.ID))
			require.ErrorIs(t, err, tickets.ErrNotPermitted)
			assert.ErrorContains(t, err, "an agent moves only its own ticket's status")
			shown, err := control.Call(ctx, user, api.GetTicketRoute, nil, control.Params(filed.ID))
			require.NoError(t, err)
			assert.Equal(t, "in_progress", shown.Status)
		})
	}
}

// Work under way finishes while blocked outside the workflow, as it always
// has; the workflow holds a blocked ticket back from done.
func TestABlockedTicketUnderWayCanBeMarkedDoneOnlyOutsideTheWorkflow(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		cfg     string
		row     bool
		refused bool
	}{
		"workflow off":                 {cfg: workflowOff},
		"workflow off, a leftover row": {cfg: workflowOff, row: true},
		"workflow on, not in it":       {cfg: workflowOn},
		"workflow on, a workflow task": {cfg: workflowOn, row: true, refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := testPaths(t)
			d := newDaemonWithConfig(t, p, []byte(tc.cfg))
			run(t, d, p)
			ctx := context.Background()
			user := userClient(p)
			work, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "work", Status: "open", Kind: "task"})
			require.NoError(t, err)
			blocker, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "blocker"})
			require.NoError(t, err)
			_, err = control.Call(ctx, user, api.UpdateTicketRoute, &api.TicketChange{Status: new("in_progress")}, control.Params(work.ID))
			require.NoError(t, err)
			_, err = control.Call(ctx, user, api.AddBlockerRoute, &api.NewBlocker{On: blocker.ID}, control.Params(work.ID))
			require.NoError(t, err)
			if tc.row {
				_, err = d.state.Workflow.Ensure(ctx, &state.Workflow{TicketID: ident.TicketID(work.ID), Kind: "task", Role: briefing.RoleDev, Stage: "dev_working"})
				require.NoError(t, err)
			} else {
				require.NoError(t, d.state.Workflow.Delete(ctx, ident.TicketID(work.ID)))
			}

			_, err = control.Call(ctx, user, api.UpdateTicketRoute, &api.TicketChange{Status: new("done")}, control.Params(work.ID))
			if tc.refused {
				require.ErrorIs(t, err, tickets.ErrBlocked)
				return
			}
			require.NoError(t, err)
		})
	}
}
