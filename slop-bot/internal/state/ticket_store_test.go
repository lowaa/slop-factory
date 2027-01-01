package state_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
)

// A host that purged tickets of its own and then joined a server: the
// server's tickets of those numbers are others.
func TestARetiredTicketIsOneOfItsStore(t *testing.T) {
	t.Parallel()
	const here, elsewhere = "s0000000001", "s0000000002"
	f := upgraded(t, migrationsUpTo(t, 46), func(db *sqlitex.DB) {
		require.NoError(t, sqlitextest.Exec(t, db, "INSERT INTO retired_tickets (id) VALUES ('3'), ('app:4')"))
	})
	refused := func(id ident.TicketID) bool {
		err := f.Queue.PushFront(t.Context(), state.PoolNormal, id)
		if err != nil {
			require.ErrorContains(t, err, "owner expired")
			return true
		}
		_, err = f.Queue.Remove(t.Context(), id)
		require.NoError(t, err)
		return false
	}
	assert.True(t, refused("3"), "as before the upgrade, until a start names the store")
	assert.True(t, refused("app:4"))
	for _, step := range []struct {
		store         string
		local, github bool
		why           string
	}{
		{state.ServerTickets, false, false, "a server's tickets are none of those"},
		{here, true, false, "this host's own are still retired after a time on a server"},
		{state.GitHubTickets, false, true, "GitHub's are its own"},
		{elsewhere, false, false, "another file of tickets has none"},
		{here, true, false, "and they stay the first one's"},
	} {
		require.NoError(t, f.UseTicketStore(t.Context(), step.store))
		assert.Equal(t, step.local, refused("3"), "%s: %s", step.store, step.why)
		assert.Equal(t, step.github, refused("app:4"), "%s: %s", step.store, step.why)
	}
}

func TestNamingTheTicketStoreFailsWithTheDatabase(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	require.NoError(t, sqlitextest.Exec(t, f.db, "DROP TABLE ticket_store"))
	require.ErrorContains(t, f.UseTicketStore(t.Context(), state.ServerTickets), "naming the ticket store")
}
