package local

import (
	"context"
	"fmt"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var _ tickets.Stores = (*System)(nil)

// StoreID is this store's id, made by its migration and never changed. A
// copy of the database (a backup, a rehearsal) is the same store, and has
// the same id.
func (s *System) StoreID(ctx context.Context) (ident.StoreID, error) {
	var id string
	if err := s.db.Reader().NewSelect().Table("store").Column("store_id").Scan(ctx, &id); err != nil {
		return "", fmt.Errorf("local: reading the store's id: %w", err)
	}
	return ident.StoreID(id), nil
}

// StoreOf implements tickets.Stores: every ticket here is this store's.
func (s *System) StoreOf(ctx context.Context, _ ident.TicketID) (ident.StoreID, error) {
	return s.StoreID(ctx)
}
