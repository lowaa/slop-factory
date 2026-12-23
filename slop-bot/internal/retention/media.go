package retention

import (
	"context"
	"time"

	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

func (p *planner) media(ctx context.Context, db *stores, keep time.Duration) error {
	if db.chats != nil {
		var rows []struct {
			ConversationID int64
			RevisionID     string
		}
		if err := db.chats.NewRaw("SELECT DISTINCT conversation_id,revision_id FROM file_references").Scan(ctx, &rows); err != nil {
			return err
		}
		for _, r := range rows {
			p.files[r.RevisionID] = append(p.files[r.RevisionID], p.chatOwners[r.ConversationID])
		}
	}
	var workers []struct{ Owner, RevisionID string }
	err := db.state.NewRaw(`SELECT DISTINCT coalesce(a.ticket_id,'') AS owner, f.revision_id
 FROM file_references f LEFT JOIN agents a ON a.id=f.agent_id AND a.ticket_id=f.ticket_id`).Scan(ctx, &workers)
	if err != nil {
		return err
	}
	for _, r := range workers {
		p.files[r.RevisionID] = append(p.files[r.RevisionID], r.Owner)
	}
	var files []struct {
		ID, Ticket, Kind string
		CreatedMs, Size  int64
	}
	err = db.media.NewRaw(`SELECT r.id,r.ticket,'artifacts' AS kind,r.created_ms,o.size FROM revisions r JOIN objects o USING(id)
 UNION ALL SELECT a.id,a.ticket,'attachments',a.created_ms,o.size FROM attachments a JOIN objects o USING(id) ORDER BY 1`).Scan(ctx, &files)
	if err != nil {
		return err
	}
	for _, f := range files {
		var g *Group
		if f.Ticket != "" {
			g = p.group(f.Ticket)
			g.Records[f.Kind]++
		} else {
			g = &Group{ID: "upload/" + f.ID, Status: "attachment", Records: map[string]int64{"attachments": 1}}
			g.window(sqlitex.Millis.Decode(f.CreatedMs), keep)
			p.groups[g.ID] = g
		}
		g.objects = append(g.objects, f.ID)
		g.Records["bytes"] += f.Size
		for _, owner := range p.files[f.ID] {
			if owner == "" {
				g.protect("unknown file owner")
				continue
			}
			p.reference(owner, g.ID)
		}
		delete(p.files, f.ID)
	}
	if len(p.files) > 0 {
		p.preview.Unresolved["files"] = int64(len(p.files))
	}
	return nil
}
