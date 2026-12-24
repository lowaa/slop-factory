package agents_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestTheEpicLeadMayInterruptItsChildAgent(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := f.ctx()
	epic := f.workflowEpic("Build raptor")
	f.await(agents.EventSpawned, heldFor(epic.ID))
	f.mgr.WaitStarts()
	lead := f.agentFor(epic.ID)
	f.session() // the lead's session; keep the fake controller moving to the child

	child, err := f.tickets.Create(ctx, ident.AgentPrincipal(lead.ID, epic.ID), &tickets.NewTicket{
		Title: "child work", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusPreparing,
		Workflow: &tickets.Workflow{Stage: tickets.StageDevReady, Parent: epic.ID, Epic: epic.ID, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}},
	})
	require.NoError(t, err)
	require.Equal(t, epic.ID, child.Parent)
	f.mgr.Kick()
	f.await(agents.EventSpawned, heldFor(child.ID))
	f.mgr.WaitStarts()
	childAgent := f.agentFor(child.ID)
	childSession := f.session()
	f.do(childSession, fake.Command{Cmd: fake.CmdTurnStart})
	f.await(agents.EventState, toState(state.StateWorking))

	_, err = f.mgr.Tell(ctx, ident.AgentPrincipal(lead.ID, epic.ID), string(childAgent.ID), "stop and record your verdict", true)
	require.NoError(t, err, "an epic lead can interrupt its own child")

	_, err = f.mgr.Tell(ctx, ident.AgentPrincipal(childAgent.ID, child.ID), string(lead.ID), "stop", true)
	require.ErrorIs(t, err, agents.ErrUserOnly, "a child cannot interrupt its epic lead")

	_, err = f.mgr.Tell(ctx, ident.AgentPrincipal(childAgent.ID, child.ID), string(childAgent.ID), "stop", true)
	require.ErrorIs(t, err, agents.ErrUserOnly, "an agent cannot interrupt itself")
}

func TestAStalledChildTellsItsEpicLeadWithTheRunningTool(t *testing.T) {
	t.Parallel()
	f := newFixture(t, roleCfg)
	ctx := f.ctx()
	epic := f.workflowEpic("Build raptor")
	f.await(agents.EventSpawned, heldFor(epic.ID))
	f.mgr.WaitStarts()
	lead := f.agentFor(epic.ID)
	f.session()

	child, err := f.tickets.Create(ctx, ident.AgentPrincipal(lead.ID, epic.ID), &tickets.NewTicket{
		Title: "child work", Assignee: "ada", Repos: []string{"app"}, Status: tickets.StatusPreparing,
		Workflow: &tickets.Workflow{Stage: tickets.StageDevReady, Parent: epic.ID, Epic: epic.ID, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}},
	})
	require.NoError(t, err)
	f.mgr.Kick()
	f.await(agents.EventSpawned, heldFor(child.ID))
	f.mgr.WaitStarts()
	childAgent := f.agentFor(child.ID)
	childSession := f.session()
	f.do(childSession, fake.Command{Cmd: fake.CmdTurnStart})
	f.await(agents.EventState, toState(state.StateWorking))
	f.do(childSession, fake.Command{Cmd: fake.CmdToolStart, Tool: "bash"})
	f.await("harness.tool_started", func(e *state.Event) bool { return e.Agent == childAgent.ID })

	f.clock.Advance(16 * time.Minute)
	told := f.await(agents.EventUserTold, func(e *state.Event) bool { return e.Agent == childAgent.ID })
	assert.Contains(t, string(told.Payload), "last tool: bash")

	want := "child ticket " + string(child.ID)
	testwait.Until(t, "the epic lead to be told a child stalled", func() bool {
		return strings.Contains(f.messageText(lead.ID), want)
	})
	assert.Contains(t, f.messageText(lead.ID), "last tool: bash")
	assert.Contains(t, f.messageText(lead.ID), "tell --interrupt "+string(childAgent.ID))
}
