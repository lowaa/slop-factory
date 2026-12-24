package memory_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/conformance"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/memory"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// backend is a fresh store, and the hook that holds a comment open.
type backend struct{ store *memory.Store }

func newBackend(_ *testing.T, cfg *tickets.Config) conformance.Backend {
	return &backend{store: memory.NewStore(cfg, time.Now)}
}

func (b *backend) Open(t *testing.T) tickets.TicketingSystem {
	sys := b.store.Open()
	t.Cleanup(func() { assert.NoError(t, sys.Stop(context.Background())) })
	return sys
}

func (b *backend) HoldComment(t *testing.T, sys tickets.TicketingSystem, ticket ident.TicketID, body string) func() error {
	commit, err := memory.HoldComment(sys.(*memory.System), ident.UserPrincipal(), ticket, body)
	require.NoError(t, err)
	return func() error { commit(); return nil }
}

func (b *backend) SerialisesWrites() bool { return false }

func TestConformance(t *testing.T) {
	t.Parallel()
	conformance.Run(t, newBackend)
	conformance.RunSharing(t, newBackend)
	conformance.RunReleases(t, newBackend)
	conformance.RunStores(t, newBackend)
}

func TestConformanceTotalOrder(t *testing.T) {
	t.Parallel()
	conformance.RunTotalOrder(t, newBackend)
}

func TestStartRefusesACursorPastTheEnd(t *testing.T) {
	t.Parallel()
	sys := memory.NewStore(&tickets.Config{}, nil).Open()
	t.Cleanup(func() { assert.NoError(t, sys.Stop(context.Background())) })
	for _, c := range []tickets.Cursor{"1", "01", "-1"} {
		require.ErrorIs(t, sys.Start(t.Context(), c), tickets.ErrInvalidCursor, "cursor %q", c)
	}
}

func TestListRefusesANegativeLimit(t *testing.T) {
	t.Parallel()
	store := memory.NewStore(&tickets.Config{}, nil)
	_, err := store.List(t.Context(), &tickets.Query{Limit: -1})
	require.ErrorIs(t, err, tickets.ErrInvalid)
}

func TestListOfNoQueryIsEverything(t *testing.T) {
	t.Parallel()
	s := memory.NewStore(&tickets.Config{}, nil)
	_, err := s.Create(t.Context(), ident.UserPrincipal(), &tickets.NewTicket{Title: "x"})
	require.NoError(t, err)
	page, err := s.List(t.Context(), nil)
	require.NoError(t, err)
	assert.Len(t, page.Tickets, 1)
}
