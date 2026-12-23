package teamflow_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// rows returns the rows it is given, or err.
type rows struct {
	byID map[ident.TicketID]*state.Workflow
	err  error
}

func (r *rows) Find(_ context.Context, id ident.TicketID) (*state.Workflow, error) {
	return r.byID[id], r.err
}

func done() *tickets.TicketChange { return &tickets.TicketChange{Status: new(tickets.StatusDone)} }

func TestAnnotateSaysOnlyWhatAWorkflowRowSays(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	lead := ident.AgentPrincipal("t1-a", "1")
	r := &rows{byID: map[ident.TicketID]*state.Workflow{
		"2": {TicketID: "2", Parent: "1"},
		"3": {TicketID: "3", EpicID: "1"},
	}}
	on := true
	m := teamflow.New(r, func() bool { return on })

	ch := done()
	require.NoError(t, m.Annotate(ctx, lead, "2", ch))
	assert.True(t, ch.InWorkflow)
	assert.Equal(t, ident.TicketID("1"), ch.ParentTicket, "the parent closing its child")

	ch = done()
	require.NoError(t, m.Annotate(ctx, lead, "3", ch))
	assert.Equal(t, ident.TicketID("1"), ch.ParentTicket, "an epic stands for a missing parent")

	for name, tc := range map[string]struct {
		by ident.Principal
		ch *tickets.TicketChange
	}{
		"another agent":          {ident.AgentPrincipal("t5-a", "5"), done()},
		"the user":               {ident.UserPrincipal(), done()},
		"an edit with the close": {lead, &tickets.TicketChange{Status: new(tickets.StatusDone), Title: new("t")}},
		"not a close":            {lead, &tickets.TicketChange{Status: new(tickets.StatusCancelled)}},
	} {
		require.NoError(t, m.Annotate(ctx, tc.by, "2", tc.ch), name)
		assert.True(t, tc.ch.InWorkflow, name)
		assert.Empty(t, tc.ch.ParentTicket, name)
	}

	ch = &tickets.TicketChange{Status: new(tickets.StatusDone), ParentTicket: "1", InWorkflow: true}
	require.NoError(t, m.Annotate(ctx, lead, "9", ch))
	assert.False(t, ch.InWorkflow, "a ticket with no row isn't in the workflow, whatever the caller said")
	assert.Empty(t, ch.ParentTicket)

	on = false
	ch = done()
	require.NoError(t, m.Annotate(ctx, lead, "2", ch))
	assert.False(t, ch.InWorkflow, "a row left behind by a workflow turned off")
	assert.Empty(t, ch.ParentTicket)
}

func TestAnnotateFailsWithTheRows(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	m := teamflow.New(&rows{err: boom}, func() bool { return true })
	require.ErrorIs(t, m.Annotate(context.Background(), ident.UserPrincipal(), "2", done()), boom)
	_, err := m.In(context.Background(), "2")
	require.ErrorIs(t, err, boom)
}

func TestANilMembershipHasNoWorkflow(t *testing.T) {
	t.Parallel()
	var m *teamflow.Membership
	ch := &tickets.TicketChange{ParentTicket: "1", InWorkflow: true}
	require.NoError(t, m.Annotate(context.Background(), ident.UserPrincipal(), "2", ch))
	assert.Equal(t, tickets.TicketChange{}, *ch)
}
