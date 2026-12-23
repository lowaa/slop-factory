package agents

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestWorkflowRoleWorkingOnlyMatchesAStartedWorkingStage(t *testing.T) {
	t.Parallel()
	assert.False(t, workflowRoleWorking(nil))
	assert.False(t, workflowRoleWorking(&state.Workflow{Role: "nobody", Stage: "dev_working"}))
	assert.True(t, workflowRoleWorking(&state.Workflow{Role: "dev", Stage: "dev_working"}))
	assert.True(t, workflowRoleWorking(&state.Workflow{Role: "lead", Stage: "lead_working"}))
	assert.True(t, workflowRoleWorking(&state.Workflow{Role: "review", Stage: "reviewing"}))
	assert.False(t, workflowRoleWorking(&state.Workflow{Role: "dev", Stage: "dev_ready"}))
	assert.False(t, workflowRoleWorking(&state.Workflow{Role: "review", Stage: "in_review"}))
}

func TestBlockedBeforeTargetBlocksOnlyStartingAndFinishing(t *testing.T) {
	t.Parallel()
	blocker := []tickets.TicketRef{{ID: "1", Status: "in_progress"}}

	assert.NoError(t, blockedBeforeTarget(&tickets.Ticket{ID: "2", Status: tickets.StatusOpen}, tickets.StatusInProgress, true))
	assert.NoError(t, blockedBeforeTarget(&tickets.Ticket{ID: "2", Status: tickets.StatusInProgress}, tickets.StatusDone, true))

	for _, tc := range []struct {
		name   string
		ticket tickets.Ticket
		target tickets.Status
	}{
		{"blocked into in_progress", tickets.Ticket{ID: "2", Status: tickets.StatusOpen, BlockedBy: blocker}, tickets.StatusInProgress},
		{"blocked into done", tickets.Ticket{ID: "2", Status: tickets.StatusInProgress, BlockedBy: blocker}, tickets.StatusDone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := blockedBeforeTarget(&tc.ticket, tc.target, true)
			require.ErrorIs(t, err, tickets.ErrBlocked)
			assert.Contains(t, err.Error(), tc.ticket.ID)
		})
	}

	assert.NoError(t, blockedBeforeTarget(&tickets.Ticket{ID: "2", Status: tickets.StatusOpen, BlockedBy: blocker}, tickets.StatusOpen, true))
	assert.NoError(t, blockedBeforeTarget(&tickets.Ticket{ID: "2", Status: tickets.StatusInProgress, BlockedBy: blocker}, tickets.StatusInProgress, true))

	// Outside the workflow the ticketing rules decide: done from in_progress
	// while blocked, as before the workflow.
	assert.NoError(t, blockedBeforeTarget(&tickets.Ticket{ID: "2", Status: tickets.StatusInProgress, BlockedBy: blocker}, tickets.StatusDone, false))
	assert.NoError(t, blockedBeforeTarget(&tickets.Ticket{ID: "2", Status: tickets.StatusOpen, BlockedBy: blocker}, tickets.StatusInProgress, false))
}

func TestCanFinishHoldsABlockedTicketBackOnlyInTheWorkflow(t *testing.T) {
	t.Parallel()
	blocker := []tickets.TicketRef{{ID: "1", Status: "in_progress"}}
	working := &tickets.Ticket{ID: "2", Status: tickets.StatusInProgress, BlockedBy: blocker}
	assert.NoError(t, canFinish(working, false), "work under way finishes while blocked")
	assert.ErrorIs(t, canFinish(working, true), ErrCantFinish)
	for _, st := range []tickets.Status{tickets.StatusPreparing, tickets.StatusOpen} {
		for _, in := range []bool{false, true} {
			assert.ErrorIs(t, canFinish(&tickets.Ticket{ID: "2", Status: st, BlockedBy: blocker}, in), ErrCantFinish, "%s, in the workflow: %v", st, in)
		}
	}
}

func TestRoleSpecOverridesOnlyBlankFields(t *testing.T) {
	t.Parallel()
	workflow := config.Workflow{Roles: config.WorkflowRoles{
		Lead:   config.RoleSpec{Harness: "pi", Model: "lead-model", Effort: "high"},
		Dev:    config.RoleSpec{Model: "dev-model"},
		Review: config.RoleSpec{Model: "review-model"},
	}}
	assert.Equal(t, tickets.AgentSpec{Harness: "pi", Model: "lead-model", Effort: "high"}, roleSpecFor(workflow, "lead"))
	assert.Equal(t, tickets.AgentSpec{Model: "dev-model"}, roleSpecFor(workflow, "dev"))
	assert.Equal(t, tickets.AgentSpec{}, roleSpecFor(workflow, "unknown"))
	asked := withRoleDefaults(tickets.AgentSpec{Harness: "codex", Model: "explicit"}, roleSpecFor(workflow, "lead"))
	assert.Equal(t, tickets.AgentSpec{Harness: "codex", Model: "explicit", Effort: "high"}, asked)
}
