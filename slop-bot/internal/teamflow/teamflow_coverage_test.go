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

type getFailTickets struct {
	tickets.TicketingSystem
	err error
}

func (g getFailTickets) Get(context.Context, ident.TicketID) (*tickets.Ticket, error) {
	return nil, g.err
}

func TestStatusChangeChecksTheCurrentTicketBeforeWriting(t *testing.T) {
	t.Parallel()
	f := newFlowFixture(t)
	ctx := context.Background()
	id := f.ticket("task")
	_, err := f.tix.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: id, Stage: tickets.StageDevWorking, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "dev"},
	})
	require.NoError(t, err)
	boom := errors.New("boom")
	g := New(Options{Tickets: getFailTickets{TicketingSystem: f.tix, err: boom}})
	handled, _, err := g.StatusChange(ctx, ident.UserPrincipal(), id, &tickets.TicketChange{Status: new(tickets.StatusDone)})
	require.ErrorIs(t, err, boom)
	assert.False(t, handled)

	// A plan refusal (discussion) comes before any write.
	discussion := tickets.StatusDiscussion
	_, err = f.tix.Update(ctx, ident.UserPrincipal(), id, &tickets.TicketChange{Status: &discussion})
	require.NoError(t, err)
	handled, _, err = f.flow.StatusChange(ctx, ident.AgentPrincipal("dev", id), id, &tickets.TicketChange{Status: new(tickets.StatusCancelled)})
	require.ErrorIs(t, err, tickets.ErrWorkflowRefused)
	assert.Contains(t, err.Error(), "waiting for the user's decision")
	assert.False(t, handled)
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

func TestStatusChangeAndApplyStatusWalkTheChart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var nilFlow *Membership
	handled, ev, err := nilFlow.StatusChange(ctx, ident.UserPrincipal(), "1", &tickets.TicketChange{})
	require.NoError(t, err)
	assert.False(t, handled)
	assert.Nil(t, ev)
	require.NoError(t, nilFlow.ApplyStatus(ctx, ident.UserPrincipal(), "1", nil))

	f := newFlowFixture(t)
	id := f.ticket("task")
	// A ticket with no workflow row is not handled.
	handled, _, err = f.flow.StatusChange(ctx, ident.UserPrincipal(), id, &tickets.TicketChange{Status: new(tickets.StatusDone)})
	require.NoError(t, err)
	assert.False(t, handled)
	_, err = f.tix.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: id, Stage: tickets.StageDevWorking, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "dev"},
	})
	require.NoError(t, err)

	// A non-terminal status is a plain ticket edit.
	handled, _, err = f.flow.StatusChange(ctx, ident.UserPrincipal(), id, &tickets.TicketChange{Status: new(tickets.StatusInProgress)})
	require.NoError(t, err)
	assert.False(t, handled)
	// A move a status doesn't carry.
	handled, _, err = f.flow.StatusChange(ctx, ident.UserPrincipal(), id, &tickets.TicketChange{})
	require.NoError(t, err)
	assert.False(t, handled)
	discussion := tickets.StatusDiscussion
	handled, _, err = f.flow.StatusChange(ctx, ident.UserPrincipal(), id, &tickets.TicketChange{Status: &discussion})
	require.NoError(t, err)
	assert.False(t, handled)

	// Agent actor: cancel names the agent.
	agent := ident.AgentPrincipal("dev", id)
	handled, ev, err = f.flow.StatusChange(ctx, agent, id, &tickets.TicketChange{Status: new(tickets.StatusCancelled)})
	require.NoError(t, err)
	require.True(t, handled)
	assert.Equal(t, tickets.Actor{Kind: tickets.ActorAgent, Agent: "dev"}, ev.(tickets.WorkflowCancel).Who)

	// User done event, applied through the engine.
	handled, ev, err = f.flow.StatusChange(ctx, ident.UserPrincipal(), id, &tickets.TicketChange{
		Status: new(tickets.StatusDone), Comment: new("finished"),
	})
	require.NoError(t, err)
	require.True(t, handled)
	assert.Equal(t, "finished", ev.(tickets.WorkflowMarkDone).Reason)
	require.NoError(t, f.flow.ApplyStatus(ctx, ident.UserPrincipal(), id, ev))
	wf, err := f.tix.GetWorkflow(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, tickets.StageDone, wf.Stage)

	// Reopen as the user, but not as an agent.
	handled, _, err = f.flow.StatusChange(ctx, agent, id, &tickets.TicketChange{Status: new(tickets.StatusOpen)})
	require.ErrorIs(t, err, tickets.ErrUserOnly)
	assert.False(t, handled)
	handled, ev, err = f.flow.StatusChange(ctx, ident.UserPrincipal(), id, &tickets.TicketChange{Status: new(tickets.StatusOpen)})
	require.NoError(t, err)
	require.True(t, handled)
	assert.Equal(t, tickets.ActorUser, ev.(tickets.WorkflowReopen).Who.Kind)
	require.NoError(t, f.flow.ApplyStatus(ctx, ident.UserPrincipal(), id, ev))

	// An event the chart refuses fails before anything is written.
	epic := f.ticket("epic")
	child := f.ticket("child")
	_, err = f.tix.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: epic, Stage: tickets.StageLeadWorking,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "lead"},
	})
	require.NoError(t, err)
	_, err = f.tix.ImportWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{
		Ticket: child, Stage: tickets.StageDevReady, Parent: epic, Epic: epic,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	handled, _, err = f.flow.StatusChange(ctx, ident.UserPrincipal(), epic, &tickets.TicketChange{Status: new(tickets.StatusCancelled)})
	require.ErrorIs(t, err, tickets.ErrWorkflowRefused)
	assert.False(t, handled)
	// nil ptr helper path.
	empty := ""
	assert.Equal(t, "", ptr(nil))
	assert.Equal(t, "", ptr(&empty))
}

func TestRowsSnapshotHelpersHandleNil(t *testing.T) {
	t.Parallel()
	var noRows *Rows
	assert.Nil(t, noRows.Of("1"))
	assert.Nil(t, noRows.All())
	var noMembership *Membership
	rows, err := noMembership.ReadRows(context.Background(), false)
	require.NoError(t, err)
	assert.Empty(t, rows.All())
	got, err := noMembership.OfRows(context.Background(), rows, "1")
	require.NoError(t, err)
	assert.Nil(t, got)
}

func TestRowsPutRecordsNewAndExistingRows(t *testing.T) {
	t.Parallel()
	r := &Rows{}
	wf := &tickets.Workflow{Ticket: "1"}
	r.Put(wf)
	r.Put(nil)
	r.Put(&tickets.Workflow{Ticket: "1", Stage: tickets.StageDone})
	require.Len(t, r.All(), 1)
	require.Equal(t, tickets.StageDone, r.Of("1").Stage)
}

func TestActiveLegacyRowsIgnoresFinishedAndGoneTickets(t *testing.T) {
	t.Parallel()
	f := newFlowFixture(t)
	ctx := context.Background()
	openTk, err := f.tix.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "open", Status: tickets.StatusOpen})
	require.NoError(t, err)
	open := openTk.ID
	doneTk, err := f.tix.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "done", Status: tickets.StatusOpen})
	require.NoError(t, err)
	done := doneTk.ID
	_, err = f.tix.Update(ctx, ident.UserPrincipal(), done, &tickets.TicketChange{Status: new(tickets.StatusInProgress)})
	require.NoError(t, err)
	_, err = f.tix.Update(ctx, ident.UserPrincipal(), done, &tickets.TicketChange{Status: new(tickets.StatusDone)})
	require.NoError(t, err)
	got, err := ActiveLegacyRows(ctx, f.tix, []ident.TicketID{open, done, "99"})
	require.NoError(t, err)
	assert.Equal(t, []ident.TicketID{open}, got)
	_, err = ActiveLegacyRows(ctx, getFailTickets{TicketingSystem: f.tix, err: errors.New("boom")}, []ident.TicketID{open})
	require.Error(t, err)
}

// unreadable fails one read of one ticket.
type unreadable struct {
	tickets.TicketingSystem
	read string
	id   ident.TicketID
	hit  bool
}

func (u *unreadable) fails(read string, id ident.TicketID) error {
	if read != u.read || id != u.id {
		return nil
	}
	u.hit = true
	return errors.New("boom")
}

func (u *unreadable) Get(ctx context.Context, id ident.TicketID) (*tickets.Ticket, error) {
	if err := u.fails("ticket", id); err != nil {
		return nil, err
	}
	return u.TicketingSystem.Get(ctx, id)
}

func (u *unreadable) GetWorkflow(ctx context.Context, id ident.TicketID) (*tickets.Workflow, error) {
	if err := u.fails("workflow", id); err != nil {
		return nil, err
	}
	return u.TicketingSystem.GetWorkflow(ctx, id)
}

func (u *unreadable) Blockers(ctx context.Context, id ident.TicketID) (*tickets.BlockerSet, error) {
	if err := u.fails("blockers", id); err != nil {
		return nil, err
	}
	return u.TicketingSystem.Blockers(ctx, id)
}

// What the early check of a cancellation can't read, it leaves to the store,
// which judges it again: it neither fails the edit nor asks for a choice.
func TestACancellationWhoseDependentsCannotBeReadIsLeftToTheStore(t *testing.T) {
	t.Parallel()
	f := newFlowFixture(t)
	ctx := t.Context()
	user := ident.UserPrincipal()
	outer, inner, task := f.ticket("epic"), f.ticket("epic within"), f.ticket("task of both")
	waiting, instead := f.waitOn("outside", task), f.ticket("instead")
	for _, w := range []*tickets.Workflow{
		{Ticket: outer, Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}},
		{Ticket: inner, Parent: outer, Stage: tickets.StageLeadIntake, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic}},
		{Ticket: task, Parent: inner, Epic: outer, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}},
	} {
		_, err := f.tix.ImportWorkflow(ctx, user, w)
		require.NoError(t, err)
	}
	cancel := func(sys tickets.TicketingSystem, d *tickets.DependentsDecision) (bool, error) {
		handled, _, err := New(Options{Tickets: sys}).StatusChange(ctx, user, outer,
			&tickets.TicketChange{Status: new(tickets.StatusCancelled), WithChildren: true, Dependents: d})
		return handled, err
	}
	refused := (*tickets.DependentsError)(nil)
	_, err := cancel(f.tix, nil)
	require.ErrorAs(t, err, &refused)
	require.Len(t, refused.Dependents, 1, "a ticket under both epics is asked about once")
	assert.Equal(t, waiting, refused.Dependents[0].Ticket.ID)

	replace := &tickets.DependentsDecision{Choice: tickets.DependentsReplace, ReplaceWith: instead}
	for _, u := range []*unreadable{
		{read: "workflow", id: inner}, {read: "blockers", id: task}, {read: "ticket", id: waiting}, {read: "ticket", id: instead},
	} {
		u.TicketingSystem = f.tix
		var d *tickets.DependentsDecision
		if u.id == instead {
			d = replace
		}
		handled, err := cancel(u, d)
		require.NoError(t, err, "%s of %s", u.read, u.id)
		assert.True(t, handled)
		assert.True(t, u.hit, "%s of %s was read", u.read, u.id)
	}
}
