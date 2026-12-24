package local

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// cancelled is a cancellation under way: every ticket it takes, the one the
// caller named first, and the caller's decision about those waiting on them.
type cancelled struct {
	ids      []int64
	decision *tickets.DependentsDecision
	// decided is whether the ticket was cancelled before this, when what
	// waits on it is a standing hold that only a decision changes.
	decided bool
}

// settleDependents judges a cancellation by the tickets that wait on it, and
// carries out its decision. A refusal rolls the cancellation back with it.
func (s *System) settleDependents(ctx context.Context, tx *sqlitex.Tx, a *actor, of *cancelled) error {
	if of.decided && of.decision == nil {
		return nil
	}
	edges, waiting, err := s.waitingOn(ctx, tx, of.ids)
	if err != nil {
		return err
	}
	c := &tickets.Cancellation{By: a.by, Ticket: s.ticketID(of.ids[0]), Waiting: waiting, Decision: of.decision}
	if err := tickets.CheckDependents(c); err != nil || !c.Lifts() {
		return err
	}
	var replacement *tickets.Ticket
	if of.decision.Choice == tickets.DependentsReplace {
		if replacement, err = s.replacementFor(ctx, tx, of); err != nil {
			return err
		}
	}
	return s.repoint(ctx, tx, a, edges, replacement)
}

func (s *System) replacementFor(ctx context.Context, tx *sqlitex.Tx, of *cancelled) (*tickets.Ticket, error) {
	n, err := s.parseID(of.decision.ReplaceWith)
	if err != nil {
		return nil, err
	}
	t, err := s.loadTicket(ctx, tx, n, false)
	if err != nil {
		return nil, err
	}
	return t, tickets.CheckReplacement(t, sqlitex.MapRows(of.ids, func(n *int64) ident.TicketID { return s.ticketID(*n) }))
}

// repoint lifts edges, a ticket's together, and has their tickets wait on
// replacement instead, or on nothing when it is nil.
func (s *System) repoint(ctx context.Context, tx *sqlitex.Tx, a *actor, edges []blockerRow, replacement *tickets.Ticket) error {
	// All of them before any replacement goes in, so that a cycle through a
	// lifted edge isn't one.
	var order []int64
	for i := range edges {
		if _, err := s.liftEdge(ctx, tx, a, &edges[i]); err != nil {
			return err
		}
		if n := len(order); n == 0 || order[n-1] != edges[i].TicketID {
			order = append(order, edges[i].TicketID)
		}
	}
	for _, ticket := range order {
		if replacement != nil {
			if err := s.waitInstead(ctx, tx, a, ticket, replacement); err != nil {
				return err
			}
		}
		if err := s.event(ctx, tx, a, tickets.EventBlockersChanged, ticket); err != nil {
			return err
		}
		if err := s.unblockedIfClear(ctx, tx, a, ticket); err != nil {
			return err
		}
	}
	return nil
}

func (s *System) waitInstead(ctx context.Context, tx *sqlitex.Tx, a *actor, ticket int64, replacement *tickets.Ticket) error {
	with, err := s.parseID(replacement.ID)
	if err != nil {
		return err
	}
	_, err = s.insertEdge(ctx, tx, a, ticket, replacement, with)
	return err
}

// waitingOn is every edge from an unfinished ticket outside blockers to one
// of them, a ticket's together, as rows and as the rules read them.
func (s *System) waitingOn(ctx context.Context, tx *sqlitex.Tx, blockers []int64) ([]blockerRow, []tickets.WaitingEdge, error) {
	var rows []blockerRow
	err := tx.NewRaw(`SELECT b.* FROM blockers b JOIN tickets w ON w.id = b.ticket_id
		WHERE b.blocker_id IN (?) AND b.ticket_id NOT IN (?) AND w.status NOT IN (?, ?) ORDER BY b.ticket_id, b.blocker_id`,
		bun.List(blockers), bun.List(blockers), tickets.StatusDone, tickets.StatusCancelled).Scan(ctx, &rows)
	if err != nil {
		return nil, nil, fmt.Errorf("local: reading tickets waiting on %v: %w", blockers, err)
	}
	waiting := make([]tickets.WaitingEdge, len(rows))
	for i := range rows {
		t, err := s.loadTicket(ctx, tx, rows[i].TicketID, false)
		if err != nil {
			return nil, nil, err
		}
		waiting[i] = tickets.WaitingEdge{Ticket: t, WaitsOn: s.ticketID(rows[i].BlockerID),
			AddedBy: s.principalOf(rows[i].AddedByAgent, rows[i].AddedByTicket)}
	}
	return rows, waiting, nil
}

// cancelledWith is the ticket and the children cancelling it takes along, as
// the caller of ChangeWorkflow cancels them after this write: an epic's
// open children, and those of an epic among them.
func (s *System) cancelledWith(ctx context.Context, tx *sqlitex.Tx, n int64, withChildren bool) ([]int64, error) {
	all, seen := []int64{n}, map[int64]bool{n: true}
	if !withChildren {
		return all, nil
	}
	for next := 0; next < len(all); next++ {
		epic, err := tx.NewSelect().Model((*workflowRow)(nil)).Where("ticket_id = ? AND kind = ?", all[next], string(tickets.WorkflowEpic)).Exists(ctx)
		if err != nil {
			return nil, fmt.Errorf("local: reading ticket %d's workflow kind: %w", all[next], err)
		}
		if !epic {
			continue
		}
		children, err := s.openWorkflowChildren(ctx, tx, all[next])
		if err != nil {
			return nil, err
		}
		for _, id := range children {
			child, err := s.parseID(id)
			if err != nil {
				return nil, err
			}
			if !seen[child] {
				seen[child] = true
				all = append(all, child)
			}
		}
	}
	return all, nil
}
