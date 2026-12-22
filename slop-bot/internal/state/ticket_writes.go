package state

import (
	"context"
	"crypto/rand"
	"fmt"
	"time"

	"github.com/uptrace/bun"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// ticketWriteKept is how long an unanswered write keeps its request id: past
// it, the same write is taken for a new one. It is well inside the 30 days a
// slop-tickets server remembers ids for.
const ticketWriteKept = 24 * time.Hour

// TicketWrites names the writes to a remote ticketing system whose answer
// hasn't come, so that one made again, by this daemon or the next, goes
// under the name it had and is done once.
type TicketWrites struct {
	db    *sqlitex.DB
	clock clock.Clock
}

type ticketWriteRow struct {
	bun.BaseModel `bun:"table:ticket_writes"`

	Fingerprint string `bun:"fingerprint,pk"`
	RequestID   string `bun:"request_id"`
	At          int64  `bun:"at"`
}

// Begin names the write that fingerprint tells from others. earlier reports
// that it was made before, and not answered.
func (w *TicketWrites) Begin(ctx context.Context, fingerprint string) (id string, earlier bool, err error) {
	at := w.clock.Now()
	err = w.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewDelete().Model((*ticketWriteRow)(nil)).Where("at < ?", ms.Encode(at.Add(-ticketWriteKept))).Exec(ctx)
		if err != nil {
			return err
		}
		var row ticketWriteRow
		earlier, err = sqlitex.ScanOne(ctx, tx.NewSelect().Model(&row).Where("fingerprint = ?", fingerprint))
		if err != nil || earlier {
			id = row.RequestID
			return err
		}
		id = rand.Text()
		_, err = tx.NewInsert().Model(&ticketWriteRow{Fingerprint: fingerprint, RequestID: id, At: ms.Encode(at)}).Exec(ctx)
		return err
	})
	if err != nil {
		return "", false, fmt.Errorf("state: naming a ticket write: %w", err)
	}
	return id, earlier, nil
}

// End forgets a write that was answered, or never sent.
func (w *TicketWrites) End(ctx context.Context, id string) error {
	err := w.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewDelete().Model((*ticketWriteRow)(nil)).Where("request_id = ?", id).Exec(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("state: ending a ticket write: %w", err)
	}
	return nil
}
