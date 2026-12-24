package conversation

import (
	"context"

	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

type Filter struct {
	Scope      Scope
	AllScopes  bool
	Archived   bool
	PinnedOnly bool
	Search     string
	// Recent orders by activity, in place of creation.
	Recent bool
}

type Cursor struct {
	Before int64
	// Activity is that of Before, when ordered by it.
	Activity    int64
	LastMessage int64
	Filter      Filter
}

type Page struct {
	Items []Conversation
	Next  *Cursor
}

func (f Filter) valid(after *Cursor, limit int) bool {
	if (f.AllScopes && f.Scope != (Scope{})) || (!f.AllScopes && !f.Scope.Valid()) || !validText(f.Search) || limit < 1 || limit > MaxPage {
		return false
	}
	return after == nil || (after.Filter == f && after.Before > 0 && after.LastMessage >= 0)
}

// from is the condition for what comes after a cursor in f's order.
func (f *Filter) from(after *Cursor) (condition string, args []any) {
	if f.Recent {
		return "(activity, id) < (?, ?)", []any{after.Activity, after.Before}
	}
	return "id < ?", []any{after.Before}
}

func (f *Filter) order() string {
	if f.Recent {
		return "activity DESC, id DESC"
	}
	return "id DESC"
}

// List uses immutable creation order, unless asked for the most recently
// active, which writes can reorder between pages. Freeze the searchable message range
// on page one so replies cannot pull older conversations into the result.
func (s *Service) List(ctx context.Context, f Filter, after *Cursor, limit int) (*Page, error) {
	if !f.valid(after, limit) {
		return nil, ErrInvalid
	}
	page := &Page{Items: []Conversation{}}
	err := s.db.Read(ctx, func(ctx context.Context, q sqlitex.Q) error {
		query := q.NewSelect().Table("conversations").Where("archived=?", f.Archived)
		if !f.AllScopes {
			query = query.Where("scope=? AND target=?", f.Scope.Kind, f.Scope.Target)
		}
		if f.PinnedOnly {
			query = query.Where("pinned=1")
		}
		var last int64
		if after != nil {
			condition, args := f.from(after)
			query = query.Where(condition, args...)
			last = after.LastMessage
		} else if f.Search != "" {
			if err := q.NewRaw("SELECT coalesce(max(id),0) FROM messages").Scan(ctx, &last); err != nil {
				return err
			}
		}
		if f.Search != "" {
			query = query.Where(`(instr(lower(title),lower(?)) > 0 OR EXISTS (
                SELECT 1 FROM messages m WHERE m.conversation_id=conversations.id AND m.id<=?
                AND instr(lower(m.body),lower(?)) > 0))`, f.Search, last, f.Search)
		}
		if err := query.OrderExpr(f.order()).Limit(int64(limit+1)).Scan(ctx, &page.Items); err != nil {
			return err
		}
		if len(page.Items) > limit {
			page.Items = page.Items[:limit]
			end := page.Items[limit-1]
			page.Next = &Cursor{Before: end.ID, Activity: end.Activity, LastMessage: last, Filter: f}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return page, nil
}
