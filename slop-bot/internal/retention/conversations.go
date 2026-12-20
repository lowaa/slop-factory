package retention

import (
	"context"
	"fmt"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/conversation"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
)

type chatRow struct {
	ID, Activity, Messages int64
	Scope, Target          string
	Live, Pinned           bool
}

func (p *planner) conversations(ctx context.Context, q sqlitex.Q, keep time.Duration) error {
	var rows []chatRow
	err := q.NewRaw(`SELECT id, scope, target, activity, pinned, live,
            (SELECT count(*) FROM messages WHERE conversation_id=c.id) AS messages
            FROM conversations c ORDER BY id`).Scan(ctx, &rows)
	if err != nil {
		return err
	}
	// A pin or lease holds the entire ticket even if a different chat
	// on that ticket is the sole target of a manual purge.
	for _, r := range rows {
		if r.Scope == conversation.Ticket {
			r.hold(p.group(r.Target))
		}
	}
	for _, r := range rows {
		key := fmt.Sprintf("conversation/%d", r.ID)
		g := &Group{ID: key, Status: r.Scope, Records: map[string]int64{}}
		switch r.Scope {
		case conversation.Ticket:
			owner := p.group(r.Target)
			if p.scope.Kind == Chat && p.scope.key() == key {
				g.Hold, g.Deadline = owner.Hold, owner.Deadline
				p.groups[key] = g
			} else {
				g = owner
			}
		case conversation.Global, conversation.Repository:
			g.window(sqlitex.Nanos.Decode(r.Activity), keep)
			p.groups[key] = g
		default:
			return fmt.Errorf("unknown scope for conversation %d", r.ID)
		}
		g.chats = append(g.chats, chatTarget{ID: r.ID, Messages: r.Messages, Activity: r.Activity})
		p.chatOwners[r.ID] = g.ID
		g.Records["conversations"]++
		g.Records["conversation_messages"] += r.Messages
		r.hold(g)
	}
	return nil
}

func (r *chatRow) hold(g *Group) {
	if r.Pinned {
		g.protect("pinned conversation")
	}
	if r.Live {
		g.protect("live conversation")
	}
}
