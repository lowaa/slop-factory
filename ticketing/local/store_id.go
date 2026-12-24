package local

import (
	"context"
	"fmt"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var _ tickets.Stores = (*System)(nil)

func readStoreID(ctx context.Context, db *sqlitex.DB) (ident.StoreID, error) {
	var id string
	if err := db.Reader().NewSelect().Table("store").Column("store_id").Scan(ctx, &id); err != nil {
		return "", fmt.Errorf("local: reading the store's id: %w", err)
	}
	return ident.StoreID(id), nil
}

// StoreID is this store's id, made by its migration and never changed. A
// copy of the database (a backup, a rehearsal) is the same store, and has
// the same id.
func (s *System) StoreID() ident.StoreID { return s.storeID }

// StoreOf implements tickets.Stores: every ticket here is this store's.
func (s *System) StoreOf(context.Context, ident.TicketID) (ident.StoreID, error) {
	return s.storeID, nil
}
