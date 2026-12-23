package memory

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestSyncWorkflowStatusUnknownStage(t *testing.T) {
	t.Parallel()
	s := NewStore(&tickets.Config{}, nil)
	_, err := s.Create(t.Context(), ident.UserPrincipal(), &tickets.NewTicket{Title: "x", Status: tickets.StatusOpen})
	require.NoError(t, err)
	a, err := s.actorFor(ident.UserPrincipal())
	require.NoError(t, err)
	err = s.syncWorkflowStatus(workflowStatusSync{a: a, by: ident.UserPrincipal(), n: 1,
		oldStage: tickets.StageDevReady, newStage: tickets.Stage("bogus")})
	require.ErrorIs(t, err, tickets.ErrInvalid)
	require.NoError(t, s.syncWorkflowStatus(workflowStatusSync{a: a, by: ident.UserPrincipal(), n: 1,
		oldStage: tickets.StageDevReady, newStage: tickets.StageDevReady}))
	require.NoError(t, s.syncWorkflowStatus(workflowStatusSync{a: a, by: ident.UserPrincipal(), n: 1,
		oldStage: tickets.StageDevReady, newStage: tickets.StageDevWorking}))
	require.Equal(t, tickets.StatusInProgress, s.view(1, false).Status)
}
