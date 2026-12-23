package local

import (
	"context"
	"fmt"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Claim implements tickets.TicketingSystem. Local mode's claims only ever
// name its one machine; they are kept all the same, so the scheduler works
// the same over any system.
func (s *System) Claim(ctx context.Context, by ident.Principal, id ident.TicketID, machine *tickets.Machine) (*tickets.Ticket, error) {
	return s.setClaim(ctx, by, id, machine, func(cur *tickets.Ticket) (bool, error) { return tickets.CheckClaim(by, cur, machine) })
}

// Release implements tickets.TicketingSystem.
func (s *System) Release(ctx context.Context, by ident.Principal, id ident.TicketID, machine ident.MachineID) (*tickets.Ticket, error) {
	return s.setClaim(ctx, by, id, &tickets.Machine{}, func(cur *tickets.Ticket) (bool, error) { return tickets.CheckRelease(by, cur, machine) })
}

// setClaim judges and writes a claim change in one transaction. It records
// no event, since a claim isn't on the feed (tickets.TicketingSystem.Claim),
// but wakes the feed like any write, which delivers another process's
// writes to the same file (see the package doc).
func (s *System) setClaim(ctx context.Context, by ident.Principal, id ident.TicketID, to *tickets.Machine, check func(cur *tickets.Ticket) (bool, error)) (*tickets.Ticket, error) {
	var out *tickets.Ticket
	err := s.withTicketTx(ctx, by, id, func(ctx context.Context, tx *sqlitex.Tx, n int64, cur *tickets.Ticket) error {
		changed, err := check(cur)
		if err != nil {
			return err
		}
		if changed || (to.ID != "" && cur.ClaimedHost != to.Host()) {
			_, err = tx.NewUpdate().Model((*ticketRow)(nil)).Set("claimed_by = ?", string(to.ID)).Set("claimed_host = ?", to.Host()).Where("id = ?", n).Exec(ctx)
			if err != nil {
				return fmt.Errorf("local: setting ticket %d's claim: %w", n, err)
			}
		}
		out, err = s.loadTicket(ctx, tx, n, true)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// withTicketTx parses id, checks the actor and loads the ticket in one write
// transaction, so a claim or progress update judges and writes the same row.
func (s *System) withTicketTx(ctx context.Context, by ident.Principal, id ident.TicketID, fn func(ctx context.Context, tx *sqlitex.Tx, n int64, cur *tickets.Ticket) error) error {
	n, err := s.parseID(id)
	if err != nil {
		return err
	}
	return s.write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		if _, err := s.actorFor(ctx, tx, by); err != nil {
			return err
		}
		cur, err := s.loadTicket(ctx, tx, n, false)
		if err != nil {
			return err
		}
		return fn(ctx, tx, n, cur)
	})
}
