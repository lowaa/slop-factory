package management

import (
	"errors"
	"fmt"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/backends"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketsvc"
	"github.com/lowaa/slop-factory/ticketing/api"
	"github.com/lowaa/slop-factory/ticketing/tickets"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPartialWrite(t *testing.T) {
	t.Parallel()
	err := rpcError(fmt.Errorf("%w: private project: %w", backends.ErrPartialWrite, tickets.ErrNotFound))
	require.Equal(t, connect.CodeAlreadyExists, connect.CodeOf(err))
	require.NotContains(t, err.Error(), "private project")
}

// What a backend says of a failure can name private config and paths.
func TestAnUnknownFailureIsPrivate(t *testing.T) {
	t.Parallel()
	err := rpcError(errors.New("open /private/path"))
	require.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))
	require.NotContains(t, err.Error(), "private")
}

// An older ticket server refused the change, so its outcome isn't in doubt.
func TestAnOlderTicketServerSavedNothing(t *testing.T) {
	t.Parallel()
	err := rpcError(fmt.Errorf("%w (unknown field)", api.ErrUnsupported))
	require.Equal(t, connect.CodeUnimplemented, connect.CodeOf(err))
}

func TestARefusedCancellationSaysWhatWasSaved(t *testing.T) {
	t.Parallel()
	refused := &tickets.DependentsError{Ticket: "1", Dependents: []tickets.Dependent{{Ticket: tickets.TicketRef{ID: "2"}, WaitsOn: "1"}}}
	require.ErrorContains(t, rpcError(refused), "#2 waits on #1. Nothing was saved.")
	late := rpcError(fmt.Errorf("%w: %w", ticketsvc.ErrRestSaved, refused))
	require.ErrorContains(t, late, "#2 waits on #1. The rest of your edit was saved, but the ticket wasn't cancelled.")
	assert.NotContains(t, late.Error(), "Nothing was saved")
}
