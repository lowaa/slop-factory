package state

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// PruneCutoffs says what Prune deletes: rows older than each cutoff. A zero
// cutoff leaves that table alone. The sweep computes them from the
// configured retention and its clock.
type PruneCutoffs struct {
	// Events deletes unlinked events appended before it.
	Events time.Time
	// StateChanges deletes agent state history recorded before it.
	StateChanges time.Time
	// DeliveredMessages deletes messages delivered (or read) before it. A
	// message pushed into an agent's conversation is delivered but never
	// marked read, so keying on reads alone would keep it forever. Queued
	// messages are kept, as is an open ask however old: it is still the
	// user's to answer.
	DeliveredMessages time.Time
	// EndedAgents deletes agents that ended before it, with their history.
	// One that still has worktrees recorded is kept, so no worktree slop-bot
	// made is orphaned: cleanup removes the worktree first. An agent
	// released to a person (`attach --no-resume`) is never deleted: its row
	// is what keeps the scheduler from starting a new agent on work the
	// person took over (ReleasedForTicket), for as long as the ticket stays
	// assigned. Agents slop-bot gave up on block nothing, so they go.
	EndedAgents time.Time
	// CheckNotices deletes check-notice claims recorded before it: a
	// claim older than the events retention can no longer suppress a
	// live re-notification.
	CheckNotices time.Time
}

// PruneResult counts the rows Prune deleted.
type PruneResult struct {
	Events       int64
	StateChanges int64
	Messages     int64
	Agents       int64
	CheckNotices int64
}

// pruneChunk is how many rows one of Prune's transactions deletes: few
// enough that the writes queued behind it (the agents' tells, turn ends)
// wait milliseconds, not the length of a sweep that fell weeks behind.
const pruneChunk = 500

// Pruner deletes old rows from state.db.
type Pruner struct {
	db    *sqlitex.DB
	chunk int
	// afterChunk, set only by tests, runs between two of Prune's
	// transactions.
	afterChunk func()
}

// pruneStep is one table's part of a Prune.
type pruneStep struct {
	name   string
	cutoff time.Time
	n      *int64
	table  string
	// where selects the rows to delete; its one argument is the cutoff.
	where string
}

// Prune deletes the rows older than c's cutoffs. It deletes in chunks,
// each its own transaction, so other writes go between them; one that
// fails leaves the chunks before it deleted, and the next sweep carries on.
func (p *Pruner) Prune(ctx context.Context, c *PruneCutoffs) (*PruneResult, error) {
	var r PruneResult
	steps := []pruneStep{
		{"events", c.Events, &r.Events, "events", "at < ? AND ticket_id = '' AND agent_id = ''"},
		{"agent state changes", c.StateChanges, &r.StateChanges, "agent_state_changes", "at < ?"},
		{"delivered messages", c.DeliveredMessages, &r.Messages, "messages", `status <> 'queued' AND coalesce(read_at, delivered_at) < ?
			AND id NOT IN (SELECT message_id FROM asks WHERE closed_at IS NULL)`},
		{"ended agents", c.EndedAgents, &r.Agents, "agents", `ended_at < ?
			AND NOT (state = 'released' AND given_up = 0)
			AND NOT EXISTS (SELECT 1 FROM agent_worktrees w WHERE w.agent_id = agents.id)`},
		{"check notices", c.CheckNotices, &r.CheckNotices, "check_notices", "notified_at < ?"},
	}
	for i := range steps {
		if steps[i].cutoff.IsZero() {
			continue
		}
		if err := p.step(ctx, &steps[i]); err != nil {
			return nil, fmt.Errorf("state: pruning %s: %w", steps[i].name, err)
		}
	}
	return &r, nil
}

func (p *Pruner) step(ctx context.Context, s *pruneStep) error {
	query := "DELETE FROM " + s.table + " WHERE rowid IN (SELECT rowid FROM " + s.table +
		" WHERE " + s.where + " ORDER BY rowid LIMIT ?) RETURNING rowid"
	for {
		var deleted []int64
		err := p.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
			if err := tx.NewRaw(query, ms.Encode(s.cutoff), p.chunk).Scan(ctx, &deleted); err != nil {
				return err
			}
			if s.table != "events" || len(deleted) == 0 {
				return nil
			}
			// Recorded with the delete, so a follower whose cursor is
			// before an event deleted here hears so (ErrCursorPruned).
			_, err := tx.NewRaw(`INSERT INTO events_pruned (id, through_seq) VALUES (1, ?)
				ON CONFLICT (id) DO UPDATE SET through_seq = max(through_seq, EXCLUDED.through_seq)`,
				slices.Max(deleted)).Exec(ctx)
			return err
		})
		if err != nil {
			return err
		}
		*s.n += int64(len(deleted))
		if len(deleted) < p.chunk {
			return nil
		}
		if p.afterChunk != nil {
			p.afterChunk()
		}
	}
}
