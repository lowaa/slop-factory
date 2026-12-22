package local

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"

	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// openBlockerWhere is tickets.OpenBlocker in SQL: anything but done.
const openBlockerWhere = "t.status <> 'done'"

// Get implements tickets.TicketingSystem.
func (s *System) Get(ctx context.Context, id ident.TicketID) (*tickets.Ticket, error) {
	n, err := s.parseID(id)
	if err != nil {
		return nil, err
	}
	var t *tickets.Ticket
	err = s.read(ctx, func(ctx context.Context, tx sqlitex.Q) error {
		t, err = s.loadTicket(ctx, tx, n, true)
		return err
	})
	if err != nil {
		return nil, err
	}
	return t, nil
}

// loadTicket reads one ticket with its open blockers, and its comments if
// asked.
func (s *System) loadTicket(ctx context.Context, db sqlitex.Q, id int64, withComments bool) (*tickets.Ticket, error) {
	row := &ticketRow{}
	found, err := sqlitex.ScanOne(ctx, db.NewSelect().Model(row).Where("id = ?", id))
	if err != nil {
		return nil, fmt.Errorf("local: reading ticket %d: %w", id, err)
	}
	if !found {
		return nil, fmt.Errorf("%w: ticket %d", tickets.ErrNotFound, id)
	}
	t, err := row.toTicket(s)
	if err != nil {
		return nil, err
	}
	open, err := s.openBlockers(ctx, db, []int64{id})
	if err != nil {
		return nil, err
	}
	t.BlockedBy = open[id]
	if withComments {
		if t.Comments, err = s.comments(ctx, db, id); err != nil {
			return nil, err
		}
	}
	return t, nil
}

// openBlockers maps each of ids to its open blockers, oldest ticket first.
func (s *System) openBlockers(ctx context.Context, db sqlitex.Q, ids []int64) (map[int64][]tickets.TicketRef, error) {
	var rows []refRow
	err := db.NewRaw(`
		SELECT b.ticket_id AS owner, t.id, t.title, t.status
		  FROM blockers b JOIN tickets t ON t.id = b.blocker_id
		 WHERE b.ticket_id IN (?) AND `+openBlockerWhere+`
		 ORDER BY t.id`, bun.List(ids)).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("local: reading open blockers: %w", err)
	}
	out := make(map[int64][]tickets.TicketRef, len(ids))
	for i := range rows {
		out[rows[i].Owner] = append(out[rows[i].Owner], rows[i].toRef(s))
	}
	return out, nil
}

func (s *System) comments(ctx context.Context, db sqlitex.Q, ticket int64) ([]tickets.Comment, error) {
	all, err := s.commentsOf(ctx, db, []int64{ticket})
	if err != nil {
		return nil, err
	}
	return all[ticket], nil
}

// commentsOf maps each of ids to its comments, oldest first, in one query.
func (s *System) commentsOf(ctx context.Context, db sqlitex.Q, ids []int64) (map[int64][]tickets.Comment, error) {
	var rows []commentRow
	if err := db.NewSelect().Model(&rows).Where("ticket_id IN (?)", bun.List(ids)).Order("id").Scan(ctx); err != nil {
		return nil, fmt.Errorf("local: reading comments of tickets %v: %w", ids, err)
	}
	out := make(map[int64][]tickets.Comment, len(ids))
	for i := range rows {
		out[rows[i].TicketID] = append(out[rows[i].TicketID], *rows[i].toComment(s))
	}
	return out, nil
}

// List implements tickets.TicketingSystem. Without a Limit it returns
// every match at once: the store is on this machine, so a page costs no
// round trip.
func (s *System) List(ctx context.Context, q *tickets.Query) (*tickets.TicketPage, error) {
	if q == nil {
		q = &tickets.Query{}
	}
	if q.Limit < 0 {
		return nil, fmt.Errorf("%w: a negative limit", tickets.ErrInvalid)
	}
	after, err := decodePage(q.After)
	if err != nil {
		return nil, err
	}
	var page *tickets.TicketPage
	err = s.read(ctx, func(ctx context.Context, tx sqlitex.Q) error {
		var err error
		page, err = s.list(ctx, tx, q, after)
		return err
	})
	if err != nil {
		return nil, err
	}
	return page, nil
}

// inOrder adds the order tickets were created in. Poll order varies across
// a remote system's projects, so there a local ID doesn't tell.
func (s *System) inOrder(sel *bun.SelectQuery) *bun.SelectQuery {
	if s.remote == nil {
		return sel.Order("id")
	}
	return sel.Join("JOIN remote_tickets AS remote ON remote.ticket_id = ticket_row.id").Order("created_at", "remote.external_id")
}

func (s *System) list(ctx context.Context, db sqlitex.Q, q *tickets.Query, after int64) (*tickets.TicketPage, error) {
	var rows []ticketRow
	sel := s.inOrder(db.NewSelect().Model(&rows))
	if s.remote == nil {
		sel.Where("id > ?", after)
	} else if after != 0 {
		// Page by the same stable pair used for ordering, even when the
		// next row has a lower local ID.
		sel.Where("(created_at, remote.external_id) > (SELECT t.created_at, r.external_id FROM tickets t JOIN remote_tickets r ON r.ticket_id=t.id WHERE t.id=?)", after)
	}
	s.applyQuery(sel, q)
	if q.Limit > 0 {
		// One more than the page, to tell whether there is a next one.
		sel.Limit(int64(q.Limit) + 1)
	}
	if err := sel.Scan(ctx); err != nil {
		return nil, fmt.Errorf("local: listing tickets: %w", err)
	}
	page := &tickets.TicketPage{Tickets: []*tickets.Ticket{}}
	if q.Limit > 0 && len(rows) > q.Limit {
		rows = rows[:q.Limit]
		page.Next = encodePage(rows[len(rows)-1].ID)
	}
	var err error
	page.Tickets, err = s.fromRows(ctx, db, rows, q.WithComments)
	return page, err
}

// RecentlyDone is the up to n done tickets that changed last, newest
// first, and those that changed together in List's order. List can't
// answer it without reading every one: it pages by creation.
func (s *System) RecentlyDone(ctx context.Context, n int) ([]*tickets.Ticket, error) {
	var out []*tickets.Ticket
	err := s.read(ctx, func(ctx context.Context, tx sqlitex.Q) error {
		var rows []ticketRow
		// Named, as SQLite otherwise takes the index on status and sorts
		// every done ticket.
		err := s.inOrder(tx.NewSelect().Model(&rows).ModelTableExpr("tickets AS ticket_row INDEXED BY tickets_done").
			Where("status = 'done'").Order("updated_at DESC")).Limit(int64(n)).Scan(ctx)
		if err != nil {
			return fmt.Errorf("local: listing done tickets: %w", err)
		}
		out, err = s.fromRows(ctx, tx, rows, false)
		return err
	})
	return out, err
}

// fromRows is rows as tickets, each with its open blockers, and its
// comments if asked.
func (s *System) fromRows(ctx context.Context, db sqlitex.Q, rows []ticketRow, withComments bool) ([]*tickets.Ticket, error) {
	if len(rows) == 0 {
		return []*tickets.Ticket{}, nil
	}
	ids := make([]int64, len(rows))
	for i := range rows {
		ids[i] = rows[i].ID
	}
	open, err := s.openBlockers(ctx, db, ids)
	if err != nil {
		return nil, err
	}
	var comments map[int64][]tickets.Comment
	if withComments {
		if comments, err = s.commentsOf(ctx, db, ids); err != nil {
			return nil, err
		}
	}
	out := make([]*tickets.Ticket, len(rows))
	for i := range rows {
		if out[i], err = rows[i].toTicket(s); err != nil {
			return nil, err
		}
		out[i].BlockedBy = open[rows[i].ID]
		out[i].Comments = comments[rows[i].ID]
	}
	return out, nil
}

func (s *System) applyQuery(sel *bun.SelectQuery, q *tickets.Query) {
	if len(q.IDs) > 0 {
		// An id that isn't a ticket's is dropped, so a list of nothing but
		// those is an empty IN, which matches nothing, not everything.
		ids := []int64{}
		for _, id := range q.IDs {
			if n, err := s.parseID(id); err == nil {
				ids = append(ids, n)
			}
		}
		sel.Where("id IN (?)", bun.List(ids))
	}
	if len(q.Statuses) > 0 {
		sel.Where("status IN (?)", bun.List(q.Statuses))
	}
	if q.Assignee != nil {
		sel.Where("assignee = ?", string(*q.Assignee))
	}
	if q.Urgent != nil {
		sel.Where("urgent = ?", *q.Urgent)
	}
	if q.Background != nil {
		sel.Where("background = ?", *q.Background)
	}
	if q.AgentCreated != nil {
		if *q.AgentCreated {
			sel.Where("created_by_agent IS NOT NULL")
		} else {
			sel.Where("created_by_agent IS NULL")
		}
	}
}

// CountOutstandingAgentCreated implements tickets.TicketingSystem.
func (s *System) CountOutstandingAgentCreated(ctx context.Context) (int, error) {
	sel := s.db.Reader().NewSelect().Model((*ticketRow)(nil))
	n, err := sel.
		Where("created_by_agent IS NOT NULL").
		Where("status NOT IN (?)", bun.List([]tickets.Status{tickets.StatusDone, tickets.StatusCancelled})).
		Count(ctx)
	if err != nil {
		return 0, fmt.Errorf("local: counting agent-filed tickets: %w", err)
	}
	return int(n), nil
}

// Blockers implements tickets.TicketingSystem.
func (s *System) Blockers(ctx context.Context, id ident.TicketID) (*tickets.BlockerSet, error) {
	n, err := s.parseID(id)
	if err != nil {
		return nil, err
	}
	var set *tickets.BlockerSet
	// One read transaction, so both directions are of the same graph.
	err = s.read(ctx, func(ctx context.Context, tx sqlitex.Q) error {
		if _, err := s.loadTicket(ctx, tx, n, false); err != nil {
			return err
		}
		by, err := s.edges(ctx, tx, blockedByQuery, n)
		if err != nil {
			return err
		}
		blocks, err := s.edges(ctx, tx, blocksQuery, n)
		set = &tickets.BlockerSet{BlockedBy: by, Blocks: blocks}
		return err
	})
	if err != nil {
		return nil, err
	}
	return set, nil
}

// The two directions of a ticket's edges, each joining the far end as t.
const (
	blockedByQuery = `
		SELECT t.id, t.title, t.status, b.added_by_agent, b.added_by_ticket
		  FROM blockers b JOIN tickets t ON t.id = b.blocker_id
		 WHERE b.ticket_id = ? ORDER BY t.id`
	blocksQuery = `
		SELECT t.id, t.title, t.status, b.added_by_agent, b.added_by_ticket
		  FROM blockers b JOIN tickets t ON t.id = b.ticket_id
		 WHERE b.blocker_id = ? ORDER BY t.id`
)

func (s *System) edges(ctx context.Context, db sqlitex.Q, query string, id int64) ([]tickets.BlockerEdge, error) {
	var rows []refRow
	err := db.NewRaw(query, id).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("local: reading blocker edges of %d: %w", id, err)
	}
	return sqlitex.MapRows(rows, func(r *refRow) tickets.BlockerEdge { return r.toEdge(s) }), nil
}
