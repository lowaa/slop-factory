package retention

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/lowaa/slop-factory/slop-bot/internal/transcript"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

type ticketTarget struct {
	ID            string
	Version, Last int64
}

type chatTarget struct {
	ID, Messages, Activity int64
}

// The first commit removes state and records the exact IDs for the other
// databases. Never rerun an age query on recovery: it could select new work.
type batch struct {
	Data              string
	EventEnd, EventAt int64
	Tickets           []ticketTarget
	Chats             []chatTarget
	Objects           []string
	Archives          []string
}

func (b *batch) empty() bool {
	return len(b.Tickets)+len(b.Chats)+len(b.Objects) == 0 && b.EventEnd == 0
}

func (b *batch) add(g *Group) {
	if g.ticket != nil {
		b.Tickets = append(b.Tickets, *g.ticket)
	}
	b.Chats = append(b.Chats, g.chats...)
	b.Objects = append(b.Objects, g.objects...)
}

func statements(ctx context.Context, q sqlitex.Q, queries ...string) error {
	for _, query := range queries {
		if _, err := q.NewRaw(query).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

func ids[T any](v []T) string {
	if v == nil {
		return "[]"
	}
	return encoded(v)
}

func encoded(v any) string {
	// The journal and preview contain no arbitrary user-encoded JSON.
	data, _ := json.Marshal(v)
	return string(data)
}

func (b *batch) targets(ctx context.Context, q sqlitex.Q) error {
	_, err := q.NewRaw("CREATE TEMP TABLE targets AS SELECT json_extract(value,'$.ID') AS id FROM json_each(?)", ids(b.Tickets)).Exec(ctx)
	return err
}

func (b *batch) retire(ctx context.Context, q sqlitex.Q) error {
	if err := b.targets(ctx, q); err != nil {
		return err
	}
	if _, err := q.NewRaw("INSERT OR IGNORE INTO retired_files SELECT value FROM json_each(?)", ids(b.Objects)).Exec(ctx); err != nil {
		return err
	}
	_, err := q.NewRaw("INSERT OR IGNORE INTO retired_tickets SELECT id FROM targets").Exec(ctx)
	return err
}

func (b *batch) removeState(ctx context.Context, q sqlitex.Q, dir string) error {
	if err := b.retire(ctx, q); err != nil {
		return err
	}
	if err := statements(ctx, q,
		"CREATE TEMP TABLE workers AS SELECT id FROM agents WHERE ticket_id IN targets",
		"CREATE TEMP TABLE mail AS SELECT id FROM messages WHERE recipient IN workers OR sender IN workers",
		"CREATE TEMP TABLE decisions AS SELECT request_id FROM decision_receipts WHERE ticket_id IN targets OR agent_id IN workers",
	); err != nil {
		return err
	}
	var rows []struct{ Path, AgentID string }
	if err := q.NewRaw("SELECT path,agent_id FROM transcripts WHERE agent_id IN workers").Scan(ctx, &rows); err != nil {
		return err
	}
	for _, r := range rows {
		if !transcript.ValidID(r.AgentID) || r.Path != filepath.Join(dir, r.AgentID+".jsonl") {
			return errors.New("retention: unexpected archive path")
		}
		b.Archives = append(b.Archives, r.AgentID)
	}
	if _, err := q.NewRaw(`CREATE TEMP TABLE log_entries AS SELECT seq FROM events
  WHERE ticket_id IN targets OR agent_id IN workers OR (ticket_id='' AND agent_id='' AND seq<=? AND at<=?)`, b.EventEnd, b.EventAt).Exec(ctx); err != nil {
		return err
	}
	if err := statements(ctx, q,
		"INSERT INTO retired_agents SELECT id FROM workers",
		"INSERT INTO retired_requests SELECT request_id FROM decisions",
		"INSERT INTO retired_requests SELECT request_id FROM message_receipts WHERE message_id IN mail",
		`INSERT INTO events_pruned(id,through_seq)
 SELECT 1,max(seq) FROM log_entries HAVING count(*)>0
 ON CONFLICT(id) DO UPDATE SET through_seq=max(through_seq,excluded.through_seq)`,
		"DELETE FROM events WHERE seq IN log_entries",
		"DELETE FROM messages WHERE id IN mail",
		"DELETE FROM decision_receipts WHERE request_id IN decisions",
		"DELETE FROM transcripts WHERE agent_id IN workers",
		"DELETE FROM merge_grants WHERE ticket_id IN targets",
		"DELETE FROM reviews WHERE ticket_id IN targets",
		"DELETE FROM agents WHERE id IN workers",
	); err != nil {
		return err
	}
	_, err := q.NewRaw("INSERT INTO settings(key,value,updated_at) VALUES('retention.pending',?,0)", encoded(b)).Exec(ctx)
	return err
}

func (b *batch) finish(ctx context.Context, db *stores) error {
	if err := b.removeChats(ctx, db.chats); err != nil {
		return err
	}
	if err := b.removeTickets(ctx, db.tickets); err != nil {
		return err
	}
	if err := b.targets(ctx, db.media); err != nil {
		return err
	}
	if _, err := db.media.NewRaw("CREATE TEMP TABLE files AS SELECT value AS id FROM json_each(?)", ids(b.Objects)).Exec(ctx); err != nil {
		return err
	}
	return statements(ctx, db.media,
		"INSERT OR IGNORE INTO retired_tickets SELECT id FROM targets",
		"DELETE FROM revisions WHERE id IN files",
		"DELETE FROM attachments WHERE id IN files",
		"UPDATE objects SET sha256=NULL WHERE id IN files",
	)
}

func (b *batch) removeChats(ctx context.Context, q sqlitex.Q) error {
	if err := b.retire(ctx, q); err != nil {
		return err
	}
	if _, err := q.NewRaw("CREATE TEMP TABLE sessions AS SELECT json_extract(value,'$.ID') AS id FROM json_each(?)", ids(b.Chats)).Exec(ctx); err != nil {
		return err
	}
	var unsafe bool
	if err := q.NewRaw(`SELECT EXISTS(
   SELECT 1 FROM json_each(?) j JOIN conversations c ON c.id=json_extract(j.value,'$.ID')
   WHERE c.live OR c.pinned OR c.activity<>json_extract(j.value,'$.Activity')
   OR (SELECT count(*) FROM messages WHERE conversation_id=c.id)<>json_extract(j.value,'$.Messages'))
   OR EXISTS(SELECT 1 FROM conversations WHERE scope='ticket' AND target IN targets AND id NOT IN sessions)
   OR EXISTS(SELECT 1 FROM file_references WHERE conversation_id NOT IN sessions AND revision_id IN retired_files)`, ids(b.Chats)).Scan(ctx, &unsafe); err != nil {
		return err
	}
	if unsafe {
		return ErrStale
	}
	return statements(ctx, q,
		"INSERT OR IGNORE INTO retired_creations SELECT request_id FROM chat_creations WHERE conversation_id IN sessions",
		"DELETE FROM messages WHERE conversation_id IN sessions",
		"DELETE FROM conversations WHERE id IN sessions",
	)
}

func (b *batch) removeTickets(ctx context.Context, q sqlitex.Q) error {
	if len(b.Tickets) == 0 || q == nil { // nil: the tickets have moved to a server
		return nil
	}
	if err := b.targets(ctx, q); err != nil {
		return err
	}
	var changed bool
	err := q.NewRaw(`SELECT EXISTS(SELECT 1 FROM json_each(?) j JOIN tickets t ON t.id=json_extract(j.value,'$.ID')
   LEFT JOIN (SELECT ticket_id,max(seq) AS last FROM events GROUP BY ticket_id) f ON f.ticket_id=t.id
   WHERE t.version<>json_extract(j.value,'$.Version') OR t.status NOT IN ('done','cancelled')
   OR f.last>json_extract(j.value,'$.Last'))`, ids(b.Tickets)).Scan(ctx, &changed)
	if err != nil {
		return err
	}
	if changed {
		return ErrStale
	}
	return statements(ctx, q,
		"DELETE FROM blockers WHERE ticket_id IN targets",
		"DELETE FROM comments WHERE ticket_id IN targets",
		"DELETE FROM events WHERE ticket_id IN targets",
		"DELETE FROM tickets WHERE id IN targets",
	)
}

func (s *Service) collect(ctx context.Context, b *batch) error {
	for _, id := range b.Objects {
		if err := s.Media.Collect(ctx, id); err != nil {
			return err
		}
	}
	for _, id := range b.Archives {
		if !transcript.ValidID(id) {
			return ErrInvalid
		}
		err := os.Remove(filepath.Join(s.Paths.TranscriptsDir(), id+".jsonl"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return sqlitex.WriteFile(ctx, s.Paths.StateDB(), func(ctx context.Context, q sqlitex.Q) error {
		return statements(ctx, q, "DELETE FROM settings WHERE key='retention.pending'")
	})
}
