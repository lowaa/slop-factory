package state

import (
	"context"
	"fmt"
	"time"

	"github.com/uptrace/bun"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// StartTimeout is how many of a ticket's starts on this host in a row ran
// out of time, and when the next may be tried.
type StartTimeout struct {
	Ticket ident.TicketID
	Tries  int
	// RetryAt is when the ticket may be started again here.
	RetryAt time.Time
	// TicketVersion is the ticket's Version at the last timeout.
	TicketVersion string
}

// StartTimeouts keeps each ticket's timed-out starts on this host, so a
// restart neither forgets the count nor starts the wait again.
type StartTimeouts struct {
	db *sqlitex.DB
}

type startTimeoutRow struct {
	bun.BaseModel `bun:"table:start_timeouts"`
	TicketID      string `bun:"ticket_id,pk"`
	Tries         int    `bun:"tries"`
	RetryAt       int64  `bun:"retry_at"`
	TicketVersion string `bun:"ticket_version"`
}

// Record saves st, replacing what ticket had.
func (s *StartTimeouts) Record(ctx context.Context, st *StartTimeout) error {
	row := &startTimeoutRow{TicketID: string(st.Ticket), Tries: st.Tries, RetryAt: ms.Encode(st.RetryAt), TicketVersion: st.TicketVersion}
	err := s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewInsert().Model(row).
			On("CONFLICT (ticket_id) DO UPDATE").
			Set("tries = EXCLUDED.tries").Set("retry_at = EXCLUDED.retry_at").Set("ticket_version = EXCLUDED.ticket_version").
			Exec(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("state: recording ticket %s's timed-out start: %w", st.Ticket, err)
	}
	return nil
}

// Clear forgets ticket's timed-out starts; one it has none of is no error.
func (s *StartTimeouts) Clear(ctx context.Context, ticket ident.TicketID) error {
	err := s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewDelete().Model((*startTimeoutRow)(nil)).Where("ticket_id = ?", string(ticket)).Exec(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("state: clearing ticket %s's timed-out starts: %w", ticket, err)
	}
	return nil
}

// All is every ticket's timed-out starts, by ticket.
func (s *StartTimeouts) All(ctx context.Context) (map[ident.TicketID]*StartTimeout, error) {
	var rows []startTimeoutRow
	if err := s.db.Reader().NewSelect().Model(&rows).Scan(ctx); err != nil {
		return nil, fmt.Errorf("state: reading timed-out starts: %w", err)
	}
	out := make(map[ident.TicketID]*StartTimeout, len(rows))
	for _, r := range rows {
		out[ident.TicketID(r.TicketID)] = &StartTimeout{
			Ticket: ident.TicketID(r.TicketID), Tries: r.Tries, RetryAt: ms.Decode(r.RetryAt), TicketVersion: r.TicketVersion,
		}
	}
	return out, nil
}
