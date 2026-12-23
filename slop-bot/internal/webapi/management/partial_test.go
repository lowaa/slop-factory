package management

import (
	"errors"
	"fmt"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/backends"
	"github.com/lowaa/slop-factory/ticketing/tickets"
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
