package state

import (
	"bytes"
	"context"

	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketlock"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/uptrace/bun"
)

type TicketReceipts struct {
	db       *sqlitex.DB
	requests ticketlock.Locks
}

type ticketReceipt struct {
	bun.BaseModel `bun:"table:ticket_receipts"`
	RequestID     string `bun:"request_id,pk"`
	Fingerprint   []byte
	Result        string
}

// Once reserves the request before crossing the ticket backend boundary.
// Even a crash between a successful forge POST and saving its ID must
// never authorise a second POST. Concurrent retries wait for the ID.
func (s *TicketReceipts) Once(ctx context.Context, key string, fingerprint []byte, write func() (string, error)) (string, error) {
	unlock, err := s.requests.Lock(ctx, ident.TicketID(key))
	if err != nil {
		return "", err
	}
	defer unlock()
	row := &ticketReceipt{RequestID: key, Fingerprint: fingerprint}
	var prior ticketReceipt
	found, err := sqlitex.ScanOne(ctx, s.db.Reader().NewSelect().Model(&prior).Where("request_id = ?", key))
	switch {
	case err != nil:
		return "", err
	case found && !bytes.Equal(prior.Fingerprint, fingerprint):
		return "", ErrConflict
	case found && prior.Result == "":
		return "", ErrUnconfirmed
	case found:
		return prior.Result, nil
	}
	err = s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		if err := unusedKey(ctx, tx, "ticket_receipts", key); err != nil {
			return err
		}
		_, err := tx.NewInsert().Model(row).Exec(ctx)
		return err
	})
	if err != nil {
		return "", err
	}
	row.Result, err = write()
	if err != nil {
		return "", err
	}
	err = s.db.Write(context.WithoutCancel(ctx), func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewUpdate().Model(row).Column("result").WherePK().Exec(ctx)
		return err
	})
	return row.Result, err
}
