package state

import (
	"context"
	"fmt"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
)

// AsksToRemind returns the open asks put before before that the user
// hasn't been reminded of, oldest first.
func (m *Messages) AsksToRemind(ctx context.Context, before time.Time) ([]*Ask, error) {
	out, err := scanAsks(ctx, askSelect(m.db.Reader()).
		Where("a.reminded_at IS NULL").Where("m.created_at <= ?", ms.Encode(before)))
	if err != nil {
		return nil, fmt.Errorf("state: listing asks to remind: %w", err)
	}
	return out, nil
}

// Remind queues reminder to the user for the open ask askID and marks the
// ask reminded, in one transaction, so a reminder goes once per ask
// whoever sweeps. It reports false, queueing nothing, when the ask was
// already reminded of, or has closed.
func (m *Messages) Remind(ctx context.Context, askID int64, reminder *NewMessage) (bool, error) {
	reminded := false
	err := m.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		res, err := tx.NewUpdate().Table("asks").Set("reminded_at = ?", ms.Encode(m.clock.Now())).
			Where("message_id = ?", askID).Where("closed_at IS NULL").Where("reminded_at IS NULL").Exec(ctx)
		if err != nil {
			return fmt.Errorf("state: marking ask %d reminded: %w", askID, err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		if _, err := m.insert(ctx, tx, reminder); err != nil {
			return err
		}
		reminded = true
		return nil
	})
	return reminded, err
}
