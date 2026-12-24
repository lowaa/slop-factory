package conformance

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// RunStores runs the contract of tickets.Stores. It is apart from Run only
// because a server built before stores had ids is still held to the rest;
// every system in this repo runs it.
func RunStores(t *testing.T, nb NewBackend) {
	t.Helper()
	run(t, nb, storeTests)
}

var storeTests = []test{
	{"a store has one id for good, and another store has another", func(t *testing.T, nb NewBackend) {
		f := newFixture(t, nb)
		tk := f.ticket("one")
		first := f.storeOf(f.sys, tk.ID)
		require.NoError(t, ident.CheckStoreID(first))
		// Restarted, as a daemon or a server is.
		require.NoError(t, f.sys.Stop(f.ctx))
		assert.Equal(t, first, f.storeOf(f.backend.Open(t), tk.ID))

		other := newFixture(t, nb)
		assert.NotEqual(t, first, other.storeOf(other.sys, other.ticket("one").ID),
			"two stores' ticket of the same number must not share an id")
	}},
}

func (f *fixture) storeOf(sys tickets.TicketingSystem, id ident.TicketID) ident.StoreID {
	f.t.Helper()
	s, ok := sys.(tickets.Stores)
	require.True(f.t, ok, "the system doesn't implement tickets.Stores")
	got, err := s.StoreOf(f.ctx, id)
	require.NoError(f.t, err)
	return got
}
