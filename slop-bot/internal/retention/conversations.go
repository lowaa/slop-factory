package retention

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/conversation"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
)

func (p *planner) conversations(ctx context.Context, path string, keep time.Duration) error {
	// Installations without orchestrators need no database, even after a preview.
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var rows []struct {
		ID, Activity, Messages int64
		Scope, Target          string
		Live, Pinned           bool
	}
	err := sqlitex.ReadFile(ctx, path, func(ctx context.Context, q sqlitex.Q) error {
		return q.NewRaw(`SELECT id, scope, target, activity, pinned, live,
            (SELECT count(*) FROM messages WHERE conversation_id=c.id) AS messages
            FROM conversations c ORDER BY id`).Scan(ctx, &rows)
	})
	if err != nil {
		return err
	}
	for _, r := range rows {
		var g *Group
		switch r.Scope {
		case conversation.Ticket:
			g = p.group(r.Target)
		case conversation.Global, conversation.Repository:
			g = &Group{ID: fmt.Sprintf("conversation:%d", r.ID), Status: r.Scope, Records: map[string]int64{}}
			g.window(sqlitex.Nanos.Decode(r.Activity), keep)
			p.preview.Standalone = append(p.preview.Standalone, g)
		default:
			return fmt.Errorf("unknown scope for conversation %d", r.ID)
		}
		g.Records["conversations"]++
		g.Records["conversation_messages"] += r.Messages
		if r.Pinned {
			g.protect("pinned conversation")
		}
		if r.Live {
			g.protect("live conversation")
		}
		if r.Scope != conversation.Ticket {
			g.evaluate(p.preview.At)
		}
	}
	return nil
}
