package retention

import (
	"context"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

func (p *planner) state(ctx context.Context, q sqlitex.Q, events time.Duration) error {
	rows, err := state.TicketRecords(ctx, q)
	if err != nil {
		return err
	}
	for _, r := range rows {
		g := p.group(string(r.TicketID))
		g.Records[r.Kind] += r.N
		switch r.Kind {
		case "trigger", "pending decision", "pending move", "live", "handed over", "worktrees", "debt", "queued", state.RecordPendingWorkflow:
			g.protect(r.Kind)
		}
	}
	links, err := state.AgentLinks(ctx, q)
	if err != nil {
		return err
	}
	for _, l := range links {
		p.reference(string(l.Ticket), string(l.AgentTicket))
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
