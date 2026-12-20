package retention

import (
	"context"

	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func (p *planner) tickets(ctx context.Context, q sqlitex.Q) error {
	var rows []struct {
		ID                          int64
		Name                        string
		Status                      tickets.Status
		UpdatedAt, Version, LastSeq int64
		External, Blocked           bool
		Comments, Feed              int64
	}
	err := q.NewRaw(`SELECT t.id, coalesce(r.external_id, cast(t.id AS TEXT)) AS name,
		t.status, t.updated_at, t.version, coalesce(f.last_seq,0) AS last_seq, r.ticket_id IS NOT NULL AS external,
		EXISTS (SELECT 1 FROM blockers b LEFT JOIN tickets other ON other.id=b.blocker_id
			WHERE b.ticket_id=t.id AND other.status IS NOT 'done') AS blocked,
		(SELECT count(*) FROM comments WHERE ticket_id=t.id) AS comments, coalesce(f.n,0) AS feed
		FROM tickets t LEFT JOIN remote_tickets r ON r.ticket_id=t.id
		LEFT JOIN (SELECT ticket_id, count(*) AS n,max(seq) AS last_seq FROM events GROUP BY ticket_id) f ON f.ticket_id=t.id`).Scan(ctx, &rows)
	if err != nil {
		return err
	}
	names := map[int64]string{}
	for _, r := range rows {
		names[r.ID] = r.Name
		g := p.group(r.Name)
		g.ticket = &ticketTarget{ID: r.Name, Version: r.Version, Last: r.LastSeq}
		g.Status = string(r.Status)
		g.Hold = ""
		g.Records["comments"] = r.Comments
		g.Records["feed"] = r.Feed
		switch {
		case r.External:
			g.protect("external projection")
		case r.Blocked:
			g.protect("blocked")
		case !r.Status.Terminal():
			g.protect("active")
		default:
			// Historical tickets lack a dedicated closure timestamp.
			// A later edit can only move this bound forward.
			g.window(sqlitex.Nanos.Decode(r.UpdatedAt), p.keep)
			if p.enforceFeed && r.LastSeq > p.handled {
				g.protect("waiting for scheduler")
			}
		}
	}
	return p.ticketLinks(ctx, q, names)
}

func (p *planner) ticketLinks(ctx context.Context, q sqlitex.Q, names map[int64]string) error {
	var edges []struct{ Owner, Required int64 }
	err := q.NewRaw(`SELECT id AS owner, parent_id AS required FROM tickets WHERE parent_id IS NOT NULL
		UNION SELECT ticket_id, blocker_id FROM blockers
		UNION SELECT ticket_id, added_by_ticket FROM blockers WHERE added_by_ticket IS NOT NULL
		UNION SELECT ticket_id, author_ticket FROM comments WHERE author_ticket IS NOT NULL
		UNION SELECT ticket_id, by_ticket FROM events WHERE by_ticket IS NOT NULL`).Scan(ctx, &edges)
	if err != nil {
		return err
	}
	for _, e := range edges {
		p.reference(names[e.Owner], names[e.Required])
	}
	return nil
}
