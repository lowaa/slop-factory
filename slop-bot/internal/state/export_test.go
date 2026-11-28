package state

import (
	"context"
	"fmt"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/ident"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
)

// SetBeforeWait and SetBeforeRead install Follow's test hooks. Call them
// before any Follow.
func SetBeforeWait(e *Events, f func()) { e.beforeWait = f }

func SetBeforeRead(e *Events, f func()) { e.beforeRead = f }

// SetPruneChunk makes Prune delete n rows per transaction, and call after
// between two of them.
func SetPruneChunk(p *Pruner, n int, after func()) { p.chunk, p.afterChunk = n, after }

// PushBack queues ticket behind everything waiting in pool, in the back
// lane. A ticket already waiting in pool keeps its place; one waiting in
// the other pool moves.
func (q *Queue) PushBack(ctx context.Context, pool Pool, ticket ident.TicketID) error {
	return q.push(ctx, pool, ticket, laneBack)
}

// Pop takes the ticket at the front of pool. ok is false when pool is
// empty.
func (q *Queue) Pop(ctx context.Context, pool Pool) (ticket ident.TicketID, ok bool, err error) {
	var id string
	err = q.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		ok, err = sqlitex.ScanOne(ctx, tx.NewRaw(`DELETE FROM queue WHERE ticket_id = (
			SELECT ticket_id FROM queue WHERE pool = ? ORDER BY lane, position LIMIT 1
		) RETURNING ticket_id`, string(pool)), &id)
		return err
	})
	if err != nil {
		return "", false, fmt.Errorf("state: popping the %s queue: %w", pool, err)
	}
	return ident.TicketID(id), ok, nil
}

// CountBetween and CountSentBy are the loop guard's counts, which
// EnqueueGuarded makes in its own write.
func (m *Messages) CountBetween(ctx context.Context, a, b Party, since time.Time) (int64, error) {
	return countBetween(ctx, m.db.Reader(), a, b, since)
}

func (m *Messages) CountSentBy(ctx context.Context, from Party, since time.Time) (int64, error) {
	return countSentBy(ctx, m.db.Reader(), from, since)
}
