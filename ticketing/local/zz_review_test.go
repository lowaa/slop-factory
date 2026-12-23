package local_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestZZUpdateReusedRequestIDIsSwallowed(t *testing.T) {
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
