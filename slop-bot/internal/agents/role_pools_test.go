package agents_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/briefing"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const rolePoolCfg = "harnesses: {claude-code: {}}\nagents: {nudges: 2}\nworkflow: {enabled: true}\nconcurrency: {max_active: 1, urgent: {max_active: 0}, leads: {max_active: 1}, devs: {max_active: 1}, reviewers: {max_active: 1}}\n"

func (f *fixture) roleTicket(title, kind, role, stage string) *tickets.Ticket {
	f.t.Helper()
	tk, err := f.tickets.Create(context.Background(), ident.UserPrincipal(), &tickets.NewTicket{
		Title: title, Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusOpen,
	})
	require.NoError(f.t, err)
	kindW := tickets.WorkflowTask
	if kind == "epic" {
		kindW = tickets.WorkflowEpic
	}
	_ = role
	f.importWorkflow(context.Background(), &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.Stage(stage),
		Ctx: tickets.WorkflowCtx{Kind: kindW},
	})
	f.mgr.Kick()
	return tk
}

func TestWorkflowRolesTakeTheirOwnSlotPoolsAndQueues(t *testing.T) {
	t.Parallel()
	f := newFixture(t, rolePoolCfg)

	dev1 := f.roleTicket("dev one", "task", briefing.RoleDev, "dev_ready")
	f.await(agents.EventSpawned, func(e *state.Event) bool { return e.Ticket == dev1.ID })
	dev2 := f.roleTicket("dev two", "task", briefing.RoleDev, "dev_ready")
	// Wait for dev2 to settle as queued (or spawned if wrongly admitted).
	f.mgr.Evaluate(f.ctx())
	f.mgr.WaitStarts()
	live, err := f.state.Agents.LiveForTicket(context.Background(), dev2.ID)
	if err == nil {
		t.Fatalf("second dev started past devs.max_active=1: %s", live.ID)
	}
	assert.False(t, f.mgr.IsParked(liveIDIfAny(f, dev1.ID)), "the first dev stays live")

	// A lead starts even though the dev pool is full.
	epic := f.roleTicket("epic one", "epic", briefing.RoleLead, "lead_intake")
	f.await(agents.EventSpawned, func(e *state.Event) bool { return e.Ticket == epic.ID })
	lead := f.agentFor(epic.ID)
	assert.Equal(t, state.PoolLead, lead.Pool)
	assert.Equal(t, state.PoolDev, f.agentFor(dev1.ID).Pool)

	var usage []agents.PoolUsage
	for _, u := range f.mgr.PoolUsage() {
		switch u.Pool {
		case state.PoolLead, state.PoolDev, state.PoolReview:
			usage = append(usage, u)
		}
	}
	assert.Equal(t, []agents.PoolUsage{
		{Pool: state.PoolLead, Active: 1, Max: 1},
		{Pool: state.PoolDev, Active: 1, Max: 1},
		{Pool: state.PoolReview, Active: 0, Max: 1},
	}, usage)
}

func liveIDIfAny(f *fixture, id ident.TicketID) ident.AgentID {
	a, err := f.state.Agents.LiveForTicket(context.Background(), id)
	if err != nil {
		return ""
	}
	return a.ID
}

func TestWorkflowDisabledKeepsNormalAndUrgentPoolsOnly(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	usage := f.mgr.PoolUsage()
	assert.Equal(t, []agents.PoolUsage{
		{Pool: state.PoolNormal, Max: 1},
		{Pool: state.PoolUrgent, Max: 1},
	}, usage)
}
