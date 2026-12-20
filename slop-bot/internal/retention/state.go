package retention

import (
	"context"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// Aggregate before leaving SQLite. In particular the event log can be
// large and the preview never needs message bodies or event payloads.
const records = `
SELECT ticket_id, 'agents' AS kind, count(*) AS n FROM agents GROUP BY ticket_id
UNION ALL SELECT a.ticket_id, 'history', count(*) FROM agent_state_changes h JOIN agents a ON a.id=h.agent_id GROUP BY a.ticket_id
UNION ALL SELECT ticket_id, 'decisions', count(*) FROM decision_receipts WHERE ticket_id<>'' GROUP BY ticket_id
UNION ALL SELECT ticket_id, 'pending decision', count(*) FROM decision_receipts WHERE outcome='pending' AND ticket_id<>'' GROUP BY ticket_id
UNION ALL SELECT ticket_id, 'reviews', count(*) FROM reviews GROUP BY ticket_id
UNION ALL SELECT ticket_id, 'merge_grants', count(*) FROM merge_grants GROUP BY ticket_id
UNION ALL SELECT ticket_id, 'queued', 1 FROM queue
UNION ALL SELECT ticket_id, 'live', 1 FROM agents WHERE ended_at IS NULL
UNION ALL SELECT a.ticket_id, 'pending move', 1 FROM agents a WHERE ` + state.PendingMove + `
UNION ALL SELECT ticket_id, 'handed over', count(*) FROM agents WHERE state='released' AND given_up=0 GROUP BY ticket_id
UNION ALL SELECT a.ticket_id, 'worktrees', count(*) FROM agent_worktrees w JOIN agents a ON a.id=w.agent_id GROUP BY a.ticket_id
UNION ALL SELECT json_extract(position,'$.Ticket'), 'trigger', count(*) FROM cursors
 WHERE system LIKE 'trigger/%' AND json_valid(position) AND json_extract(position,'$.Ticket')<>'' GROUP BY 1
UNION ALL SELECT recorded_by, 'debt', count(*) FROM debt WHERE recorded_by<>'' GROUP BY recorded_by
UNION ALL SELECT paydown_ticket, 'debt', count(*) FROM debt WHERE paydown_ticket<>'' GROUP BY paydown_ticket
UNION ALL SELECT closed_by_ticket, 'debt', count(*) FROM debt WHERE closed_by_ticket<>'' GROUP BY closed_by_ticket`

func (p *planner) state(ctx context.Context, q sqlitex.Q, events time.Duration) error {
	var rows []struct {
		TicketID, Kind string
		N              int64
	}
	if err := q.NewRaw(records).Scan(ctx, &rows); err != nil {
		return err
	}
	for _, r := range rows {
		g := p.group(r.TicketID)
		g.Records[r.Kind] += r.N
		switch r.Kind {
		case "trigger", "pending decision", "pending move", "live", "handed over", "worktrees", "debt", "queued":
			g.protect(r.Kind)
		}
	}
	if err := p.messages(ctx, q); err != nil {
		return err
	}
	if err := p.subjects(ctx, q); err != nil {
		return err
	}
	cutoff := sqlitex.Millis.Encode(p.preview.At.Add(-events))
	return q.NewRaw(`SELECT count(*), count(*) FILTER (WHERE ? AND at < ?) FROM events WHERE ticket_id='' AND agent_id=''`,
		events > 0, cutoff).Scan(ctx, &p.preview.UnlinkedEvents, &p.preview.ExpiredEvents)
}

func (p *planner) messages(ctx context.Context, q sqlitex.Q) error {
	var rows []struct {
		Src, Dst                    string
		Stale                       bool
		N, Queued, Asks, Unanswered int64
	}
	err := q.NewRaw(`SELECT coalesce(s.ticket_id,'') AS src, coalesce(d.ticket_id,'') AS dst,
		(m.sender<>'user' AND s.id IS NULL OR m.recipient<>'user' AND d.id IS NULL) AS stale,
		count(*) AS n, sum(m.status='queued') AS queued, count(a.message_id) AS asks,
		count(a.message_id) FILTER (WHERE a.closed_at IS NULL) AS unanswered
		FROM messages m LEFT JOIN agents s ON m.sender=s.id LEFT JOIN agents d ON m.recipient=d.id
		LEFT JOIN asks a ON a.message_id=m.id GROUP BY src,dst,stale`).Scan(ctx, &rows)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.Stale || (r.Src == "" && r.Dst == "") {
			p.preview.Unresolved["messages"] += r.N
		}
		for _, g := range p.owners(r.Src, r.Dst) {
			g.Records["messages"] += r.N
			g.Records["asks"] += r.Asks
			switch {
			case r.Unanswered > 0:
				g.protect("unanswered question")
			case r.Queued > 0:
				g.protect("queued message")
			case r.Stale:
				g.protect("missing correspondent")
			}
		}
	}
	return nil
}

// A shared message needs both ends for attribution. Keep the two
// histories together while either still owns the message.
func (p *planner) owners(left, right string) []*Group {
	switch {
	case left == "" && right == "":
		return nil
	case left == "":
		return []*Group{p.group(right)}
	case right == "" || left == right:
		return []*Group{p.group(left)}
	default:
		p.reference(left, right)
		p.reference(right, left)
		return []*Group{p.group(left), p.group(right)}
	}
}

func (p *planner) subjects(ctx context.Context, q sqlitex.Q) error {
	var rows []struct {
		TicketID, Via, Kind string
		N, Until, Missing   int64
	}
	err := q.NewRaw(`SELECT e.ticket_id, coalesce(a.ticket_id,'') AS via, 'events' AS kind, count(*) AS n, 0 AS until,
		count(*) FILTER (WHERE e.agent_id<>'' AND a.id IS NULL) AS missing
		FROM events e LEFT JOIN agents a ON e.agent_id=a.id WHERE e.ticket_id<>'' OR e.agent_id<>''
		GROUP BY e.ticket_id, a.ticket_id
		UNION ALL SELECT t.ticket_id, coalesce(a.ticket_id,''), 'transcripts', count(*), max(t.retain_until),
		count(*) FILTER (WHERE a.id IS NULL)
		FROM transcripts t LEFT JOIN agents a ON t.agent_id=a.id GROUP BY t.ticket_id,a.ticket_id`).Scan(ctx, &rows)
	if err != nil {
		return err
	}
	for _, r := range rows {
		owners := p.owners(r.TicketID, r.Via)
		if r.Missing > 0 {
			p.preview.Unresolved[r.Kind] += r.Missing
		}
		for _, g := range owners {
			g.Records[r.Kind] += r.N
			if r.Missing > 0 {
				g.protect("missing agent")
			}
			if len(owners) > 1 {
				g.protect("conflicting ticket links")
			}
			if r.Kind == "transcripts" {
				g.extend(sqlitex.Millis.Decode(r.Until))
			}
		}
	}
	return nil
}

// A copy archived with zero retention keeps its original forever sentinel
// even after the current configuration returns to a finite window.
func (g *Group) extend(until time.Time) {
	if until.Year() >= 9999 {
		g.protect("indefinite")
		return
	}
	if until.After(g.Deadline) {
		g.Deadline = until
	}
}
