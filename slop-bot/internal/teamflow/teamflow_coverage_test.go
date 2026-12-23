package teamflow

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type failingTickets struct {
	tickets.TicketingSystem
	err error
}

func (f failingTickets) GetWorkflow(context.Context, ident.TicketID) (*tickets.Workflow, error) {
	return nil, f.err
}
func (f failingTickets) EnsureWorkflow(context.Context, ident.Principal, *tickets.Workflow) (*tickets.Workflow, error) {
	return nil, f.err
}

func TestTeamflowReadHelpersCoverEveryBranch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var nilFlow *Membership
	in, err := nilFlow.In(ctx, "1")
	require.NoError(t, err)
	assert.False(t, in)
	_, err = (&Membership{}).Of(ctx, "1")
	require.NoError(t, err)
	ch := &tickets.TicketChange{InWorkflow: true}
	require.NoError(t, (&Membership{}).Annotate(ctx, ident.UserPrincipal(), "1", ch))
	assert.False(t, ch.InWorkflow)

	boom := errors.New("boom")
	f := New(Options{Tickets: failingTickets{err: boom}})
	_, err = f.Of(ctx, "1")
	require.ErrorIs(t, err, boom)
	in, err = f.In(ctx, "1")
	require.ErrorIs(t, err, boom)
	assert.False(t, in)
	ch = &tickets.TicketChange{}
	require.ErrorIs(t, f.Annotate(ctx, ident.UserPrincipal(), "1", ch), boom)
	_, err = f.Ensure(ctx, &tickets.Workflow{Ticket: "1"})
	require.ErrorIs(t, err, boom)
	_, err = f.Ensure(ctx, nil)
	require.ErrorIs(t, err, tickets.ErrInvalid)

	// Parent and the pure role helpers.
	assert.Empty(t, Parent(nil))
	wf := &tickets.Workflow{Parent: "p1"}
	assert.Equal(t, ident.TicketID("p1"), Parent(wf))
	wf = &tickets.Workflow{Epic: "e1"}
	assert.Equal(t, ident.TicketID("e1"), Parent(wf))

	assert.True(t, closesOnly(&tickets.TicketChange{Status: new(tickets.StatusDone)}))
	assert.False(t, closesOnly(&tickets.TicketChange{}))
	assert.False(t, closesOnly(&tickets.TicketChange{Status: new(tickets.StatusDone), Title: new("x")}))

	assert.Equal(t, "", RoleFor(nil))
	cases := []struct {
		wf   *tickets.Workflow
		role string
	}{
		{&tickets.Workflow{Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}}, RoleLead},
		{&tickets.Workflow{Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}}, RoleDev},
		{&tickets.Workflow{Stage: tickets.StageChangesRequested, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}}, RoleLead},
		{&tickets.Workflow{Stage: tickets.StageChangesRequested, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}}, RoleDev},
		{&tickets.Workflow{Stage: tickets.StageInReview, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}}, RoleLead},
		{&tickets.Workflow{Stage: tickets.StageInReview, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}}, RoleReview},
		{&tickets.Workflow{Stage: tickets.StageApproved, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}}, RoleLead},
		{&tickets.Workflow{Stage: tickets.StageApproved, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "l"}}, RoleLead},
		{&tickets.Workflow{Stage: tickets.StageApproved, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}}, ""},
		{&tickets.Workflow{Stage: tickets.StageDone, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}}, ""},
	}
	for _, c := range cases {
		assert.Equal(t, c.role, RoleFor(c.wf))
	}
	assert.Equal(t, RoleDev, AgentRoleFor(&tickets.Workflow{Stage: tickets.StageApproved, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "l"}}))
	assert.Equal(t, RoleLead, AgentRoleFor(&tickets.Workflow{Stage: tickets.StageApproved, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}}))
	assert.Equal(t, RoleDev, AgentRoleFor(&tickets.Workflow{Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}}))
	assert.Equal(t, "", AgentRoleFor(nil))
	assert.Equal(t, ident.AgentID("l"), Owner(&tickets.Workflow{Ctx: tickets.WorkflowCtx{Lead: "l"}}, RoleLead))
	assert.Equal(t, ident.AgentID("d"), Owner(&tickets.Workflow{Ctx: tickets.WorkflowCtx{Dev: "d"}}, RoleDev))
	assert.Equal(t, ident.AgentID("r"), Owner(&tickets.Workflow{Ctx: tickets.WorkflowCtx{Reviewer: "r"}}, RoleReview))
	assert.Equal(t, ident.AgentID(""), Owner(nil, RoleLead))
	assert.Equal(t, ident.AgentID(""), Owner(&tickets.Workflow{}, "other"))

	// SetEffects tolerates a Membership with no engine behind it.
	(&Membership{}).SetEffects(nil)
	f.SetEffects(nil)
}

func TestAnnotateLetsALeadCloseItsChildAndEnsureFilesARow(t *testing.T) {
	t.Parallel()
	f := newFlowFixture(t)
	ctx := context.Background()
	epic := f.ticket("epic")
	child := f.ticket("child")
	_, err := f.tix.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: epic, Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic},
	})
	require.NoError(t, err)
	_, err = f.tix.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: child, Stage: tickets.StageDevReady, Parent: epic,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	ch := &tickets.TicketChange{Status: new(tickets.StatusDone)}
	require.NoError(t, f.flow.Annotate(ctx, ident.AgentPrincipal("lead-1", epic), child, ch))
	assert.True(t, ch.InWorkflow)
	assert.Equal(t, epic, ch.ParentTicket)

	// Ensure files a new row through the user principal.
	tid := f.ticket("ensured")
	wf, err := f.flow.Ensure(ctx, &tickets.Workflow{
		Ticket: tid, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDevReady, wf.Stage)
}
