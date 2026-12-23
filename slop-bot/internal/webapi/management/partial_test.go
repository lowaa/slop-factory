package management

import (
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
