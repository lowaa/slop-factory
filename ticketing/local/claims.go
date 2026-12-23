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

// setClaim judges and writes a claim change in one transaction. Only a
// release that let a claim go records an event (tickets.TicketingSystem.Claim),
// but every write wakes the feed, which delivers another process's writes to
// the same file (see the package doc).
func (s *System) setClaim(ctx context.Context, by ident.Principal, id ident.TicketID, to *tickets.Machine, check func(cur *tickets.Ticket) (bool, error)) (*tickets.Ticket, error) {
	var out *tickets.Ticket
	err := s.withTicketTx(ctx, by, id, func(ctx context.Context, tx *sqlitex.Tx, a *actor, n int64, cur *tickets.Ticket) error {
		changed, err := check(cur)
		if err != nil {
			return err
		}
		if err := s.writeClaim(ctx, tx, &claimWrite{by: a, n: n, cur: cur, to: to, changed: changed}); err != nil {
			return err
		}
		out, err = s.loadTicket(ctx, tx, n, true)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// claimWrite is a claim change setClaim has judged: changed, the check's
// word that there is one to make.
type claimWrite struct {
	by      *actor
	n       int64
	cur     *tickets.Ticket
	to      *tickets.Machine
	changed bool
}

// writeClaim sets the ticket's claim to w.to's, when the check found a change
// or the holder's host name has moved, and records a release that let a
// claim go.
func (s *System) writeClaim(ctx context.Context, tx *sqlitex.Tx, w *claimWrite) error {
	if w.changed || (w.to.ID != "" && w.cur.ClaimedHost != w.to.Host()) {
		_, err := tx.NewUpdate().Model((*ticketRow)(nil)).Set("claimed_by = ?", string(w.to.ID)).Set("claimed_host = ?", w.to.Host()).Where("id = ?", w.n).Exec(ctx)
		if err != nil {
			return fmt.Errorf("local: setting ticket %d's claim: %w", w.n, err)
		}
	}
	if w.changed && w.to.ID == "" {
		return s.event(ctx, tx, w.by, tickets.EventReleased, w.n)
	}
	return nil
}

// withTicketTx parses id, checks the actor and loads the ticket in one write
// transaction, so a claim or progress update judges and writes the same row.
func (s *System) withTicketTx(ctx context.Context, by ident.Principal, id ident.TicketID, fn func(ctx context.Context, tx *sqlitex.Tx, a *actor, n int64, cur *tickets.Ticket) error) error {
	n, err := s.parseID(id)
	if err != nil {
		return err
	}
	return s.write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		a, err := s.actorFor(ctx, tx, by)
		if err != nil {
			return err
		}
		cur, err := s.loadTicket(ctx, tx, n, false)
		if err != nil {
			return err
		}
		return fn(ctx, tx, a, n, cur)
	})
}
