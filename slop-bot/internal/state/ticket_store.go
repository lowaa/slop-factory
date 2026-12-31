package state

import (
	"context"
	"fmt"

	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// Names for ticket stores that retired tickets are kept under
// (UseTicketStore). A local store has its own id (ident.StoreID), which is
// neither.
const (
	// GitHubTickets are GitHub's, whose ids name their repo.
	GitHubTickets = "github"
	// ServerTickets are any slop-tickets server's: retention deletes none of
	// them, so none is retired and no server needs telling from another. It
	// is known while the server is away.
	ServerTickets = "slop-tickets"
)

// Purged tickets of the store in use, from the ids in a table.
const retireFrom = "INSERT OR IGNORE INTO retired_store_tickets (store, id) SELECT (SELECT store FROM ticket_store), id FROM "

// RetireTickets has a database with retired tickets (state.db,
// conversations.db, artifacts.db) refuse late rows of the tickets whose ids
// the table from holds, in the store in use.
func RetireTickets(ctx context.Context, q sqlitex.Q, from string) error {
	return execRaw(ctx, q, retireFrom+from)
}

// UseTicketStore says which store's tickets a database with retired tickets
// is about from now on: only that store's retired ones are refused. Those
// retired before stores were told apart become the store's if they can be:
// a server has none, and only GitHub's ids have a colon.
//
// Call it at start, once nothing from before is left to retire.
func UseTicketStore(ctx context.Context, db *sqlitex.DB, store string) error {
	err := db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		if err := execRaw(ctx, tx, "UPDATE ticket_store SET store = ?", store); err != nil {
			return err
		}
		if store == ServerTickets {
			return nil
		}
		return execRaw(ctx, tx, "UPDATE retired_store_tickets SET store = ? WHERE store = '' AND (instr(id, ':') > 0) = ?",
			store, store == GitHubTickets)
	})
	if err != nil {
		return fmt.Errorf("state: naming the ticket store in use: %w", err)
	}
	return nil
}

// UseTicketStore is UseTicketStore for state.db.
func (s *State) UseTicketStore(ctx context.Context, store string) error {
	return UseTicketStore(ctx, s.tickets, store)
}
