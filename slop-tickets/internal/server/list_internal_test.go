package server

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	pb "github.com/lowaa/slop-factory/ticketing/api/gen/sloptickets/v1"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestListWorkflowsReturnsAStoreError(t *testing.T) {
	t.Parallel()
	store, err := local.Open(t.Context(), &local.Options{
		Path: filepath.Join(t.TempDir(), "tickets.db"), Config: tickets.Config{},
		Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{},
	})
	require.NoError(t, err)
	m := store.ForMachine("m1", nil)
	require.NoError(t, store.Close())
	ctx := context.WithValue(t.Context(), callerKey{}, &caller{store: m})
	_, err = (&service{}).ListWorkflows(ctx, &pb.ListWorkflowsRequest{})
	require.Error(t, err)
}
