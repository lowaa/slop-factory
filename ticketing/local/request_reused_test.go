package local_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestUpdateReusedRequestIDIsSwallowed(t *testing.T) {
	b := newBackend(t, &tickets.Config{})
	s := b.open(t)
	u := ident.UserPrincipal()
	tk, err := s.Create(t.Context(), u, &tickets.NewTicket{Title: "a"})
	require.NoError(t, err)
	ctx := tickets.WithRequestID(t.Context(), "r1")
	_, err = s.Update(ctx, u, tk.ID, &tickets.TicketChange{Title: new("b")})
	require.NoError(t, err)
	got, err := s.Update(ctx, u, tk.ID, &tickets.TicketChange{Title: new("c")})
	if err == nil {
		t.Logf("second update answered success, title %q", got.Title)
	}
	assert.ErrorIs(t, err, tickets.ErrRequestReused)
}

func TestRecordWorkflowProgressReusedRequestIDIsSwallowed(t *testing.T) {
	t.Parallel()
	s := newBackend(t, &tickets.Config{}).open(t)
	u := ident.UserPrincipal()
	id := file(t, s, "progress")
	_, err := s.EnsureWorkflow(t.Context(), u, &tickets.Workflow{
		Ticket: id, Stage: tickets.StageDevReady,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "dev"},
	})
	require.NoError(t, err)
	_, err = s.Claim(t.Context(), u, id, &tickets.Machine{ID: "m1"})
	require.NoError(t, err)
	ctx := tickets.WithRequestID(t.Context(), "progress-1")
	first, err := s.RecordWorkflowProgress(ctx, u, id, "m1", &tickets.WorkflowProgress{DeliveredMessageID: 2})
	require.NoError(t, err)
	require.Equal(t, int64(2), first.DeliveredMessageID)
	again, err := s.RecordWorkflowProgress(ctx, u, id, "m1", &tickets.WorkflowProgress{DeliveredMessageID: 2})
	require.NoError(t, err)
	assert.Equal(t, first.DeliveredMessageID, again.DeliveredMessageID)
	_, err = s.RecordWorkflowProgress(ctx, u, id, "m1", &tickets.WorkflowProgress{DeliveredMessageID: 3})
	assert.ErrorIs(t, err, tickets.ErrRequestReused)
}
