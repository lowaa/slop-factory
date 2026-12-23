package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/uptrace/bun"

	clock "github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// EventType names what happened. The emitters own the values.
type EventType string

// Event is one entry in the ordered event log.
type Event struct {
	// Seq orders the log, and is a follower's cursor. It only grows, and is
	// never reused, even once pruning deletes rows.
	Seq  int64
	At   time.Time
	Type EventType
	// Agent and Ticket are the subject, either or both, when there is one.
	Agent   ident.AgentID
	Ticket  ident.TicketID
	Payload json.RawMessage
}

// NewEvent is what Append needs.
type NewEvent struct {
	Type    EventType
	Agent   ident.AgentID
	Ticket  ident.TicketID
	Payload json.RawMessage
}

// DefaultEventLimit is a page of events when a read's limit is 0.
const DefaultEventLimit = 500

type eventRow struct {
	bun.BaseModel `bun:"table:events"`

	Seq      int64  `bun:"seq,pk,autoincrement"`
	At       int64  `bun:"at"`
	Type     string `bun:"type"`
	AgentID  string `bun:"agent_id"`
	TicketID string `bun:"ticket_id"`
	Payload  string `bun:"payload"`
}

func (r *eventRow) event() Event {
	return Event{
		Seq: r.Seq, At: ms.Decode(r.At), Type: EventType(r.Type),
		Agent: ident.AgentID(r.AgentID), Ticket: ident.TicketID(r.TicketID), Payload: json.RawMessage(r.Payload),
	}
}

// Events is the event log behind `slop-bot events --follow`. Followers
// block in Follow until a write commits something past their cursor, with
// no polling: tests synchronise on it.
type Events struct {
	db    *sqlitex.DB
	clock clock.Clock

	// appended is notified by every write that appended, once it commits.
	appended  *sqlitex.Notifier
	closed    chan struct{}
	closeOnce sync.Once

	// The hooks, set only by tests, pin Follow at its two race windows.
	// beforeRead runs once Follow has checked for Close, before it reads:
	// where a Close can land. beforeWait runs between finding nothing and
	// waiting: where an append must not get lost.
	beforeRead func()
	beforeWait func()
}

func newEvents(db *sqlitex.DB, clk clock.Clock) *Events {
	return &Events{db: db, clock: clk, appended: sqlitex.NewNotifier(), closed: make(chan struct{})}
}

// Append adds an event to the end of the log, wakes the followers, and
// returns its seq.
func (e *Events) Append(ctx context.Context, n *NewEvent) (int64, error) {
	var seq int64
	err := e.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		var err error
		seq, err = e.appendTx(ctx, tx, n)
		return err
	})
	return seq, err
}

// appendTx adds an event in tx, the transaction of the change it records,
// so the two commit or fail together, and wakes the followers once tx
// commits.
//
// Seq order is commit order because SQLite has one writer at a time: the
// row is numbered inside its write transaction, so no follower can see seq
// n+1 committed while n is still to come.
func (e *Events) appendTx(ctx context.Context, tx *sqlitex.Tx, n *NewEvent) (int64, error) {
	payload := "{}"
	if len(n.Payload) > 0 {
		payload = string(n.Payload)
	}
	row := &eventRow{
		At: ms.Encode(e.clock.Now()), Type: string(n.Type),
		AgentID: string(n.Agent), TicketID: string(n.Ticket), Payload: payload,
	}
	if _, err := tx.NewInsert().Model(row).Exec(ctx); err != nil {
		return 0, fmt.Errorf("state: appending %s event: %w", n.Type, err)
	}
	tx.AfterCommit(e.appended.Notify)
	return row.Seq, nil
}

// Latest is the highest seq written, or 0 when there are none: where a
// follower that wants only what happens from now on starts. Pruning every
// event doesn't take it back, so a follower starting there isn't told its
// cursor was pruned.
func (e *Events) Latest(ctx context.Context) (int64, error) {
	var seq int64
	err := e.db.Reader().NewRaw(`SELECT max(
		coalesce((SELECT max(seq) FROM events), 0),
		coalesce((SELECT through_seq FROM events_pruned), 0))`).Scan(ctx, &seq)
	if err != nil {
		return 0, fmt.Errorf("state: reading the latest event: %w", err)
	}
	return seq, nil
}

// Activity is what an agent last did in its conversation.
type Activity struct {
	// LastEventAt is when its newest conversation (harness.*) event was
	// logged.
	LastEventAt time.Time
	// LastTool is the tool it last started, "" for none.
	LastTool string
}

// Activity is each agent's newest conversation event and tool, in one
// read; an agent with no conversation event has no entry. What slop-bot
// logs about an agent (its states, nudges) isn't the agent doing anything,
// so it doesn't count.
func (e *Events) Activity(ctx context.Context, agents []ident.AgentID) (map[ident.AgentID]Activity, error) {
	out := map[ident.AgentID]Activity{}
	if len(agents) == 0 {
		return out, nil
	}
	ids, err := json.Marshal(agents)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		ID   string         `bun:"id"`
		At   sql.NullInt64  `bun:"at"`
		Tool sql.NullString `bun:"tool"`
	}
	// The subqueries' WHERE terms match the partial indexes' (migration
	// 00007), so each is one index seek, however long the history.
	err = e.db.Reader().NewRaw(`SELECT j.value AS id,
		(SELECT ev.at FROM events ev WHERE ev.agent_id = j.value AND ev.type LIKE 'harness.%'
		  ORDER BY ev.seq DESC LIMIT 1) AS at,
		(SELECT json_extract(ev.payload, '$.tool') FROM events ev WHERE ev.agent_id = j.value
		    AND ev.type = 'harness.tool_started' ORDER BY ev.seq DESC LIMIT 1) AS tool
		FROM json_each(?) j`, string(ids)).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("state: reading agents' activity: %w", err)
	}
	for _, r := range rows {
		if r.At.Valid {
			out[ident.AgentID(r.ID)] = Activity{LastEventAt: ms.Decode(r.At.Int64), LastTool: r.Tool.String}
		}
	}
	return out, nil
}

// ReadAfter returns up to limit events with seq above after, in order. A
// limit of 0 means DefaultEventLimit. It is ErrCursorPruned when pruning
// deleted an event after after; an after of 0, a follower that has seen
// nothing yet, reads whatever is kept.
func (e *Events) ReadAfter(ctx context.Context, after int64, limit int) ([]Event, error) {
	return e.readAfter(ctx, after, limit, after > 0)
}

func (e *Events) readAfter(ctx context.Context, after int64, limit int, checkPruned bool) ([]Event, error) {
	if limit <= 0 {
		limit = DefaultEventLimit
	}
	var rows []eventRow
	err := e.db.Read(ctx, func(ctx context.Context, q sqlitex.Q) error {
		if checkPruned {
			var through int64
			if _, err := sqlitex.ScanOne(ctx, q.NewRaw("SELECT through_seq FROM events_pruned"), &through); err != nil {
				return err
			}
			if after < through {
				return fmt.Errorf("%w: %d is before %d", ErrCursorPruned, after, through)
			}
		}
		return q.NewSelect().Model(&rows).Where("seq > ?", after).Order("seq").Limit(int64(limit)).Scan(ctx)
	})
	if errors.Is(err, ErrCursorPruned) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("state: reading events after %d: %w", after, err)
	}
	return sqlitex.MapRows(rows, (*eventRow).event), nil
}

// Retained pages a fresh history read up to the initial high-water mark.
// Unlike resuming a cursor, this may cross gaps left by unlinked events.
func (e *Events) Retained(ctx context.Context, after, through int64, limit int) ([]Event, error) {
	var rows []eventRow
	err := e.db.Reader().NewSelect().Model(&rows).Where("seq > ? AND seq <= ?", after, through).Order("seq").Limit(int64(limit)).Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("state: reading retained events: %w", err)
	}
	return sqlitex.MapRows(rows, (*eventRow).event), nil
}

// Recent returns up to limit of the newest non-harness events, oldest first:
// the activity view reads this instead of paging the whole conversation log.
func (e *Events) Recent(ctx context.Context, limit int, types ...EventType) ([]Event, error) {
	if limit <= 0 {
		limit = DefaultEventLimit
	}
	var rows []eventRow
	q := e.db.Reader().NewSelect().Model(&rows).Where("type NOT LIKE ?", "harness.%")
	if len(types) > 0 {
		q = q.Where("type IN (?)", bun.List(types))
	}
	err := q.OrderExpr("seq DESC").
		Limit(int64(limit)).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("state: reading recent events: %w", err)
	}
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	return sqlitex.MapRows(rows, (*eventRow).event), nil
}

// Follow is ReadAfter that waits: it returns as soon as there is at least
// one event past after. A follower resumes from the last Seq it saw. It
// returns ctx's error when ctx ends, and ErrClosed once Close is called.
func (e *Events) Follow(ctx context.Context, after int64, limit int) ([]Event, error) {
	return e.follow(ctx, after, limit, after > 0)
}

// Resume follows a snapshot cursor. Even zero means a specific point
// (an empty log), so pruning the first event must force a new snapshot.
func (e *Events) Resume(ctx context.Context, after int64, limit int) ([]Event, error) {
	return e.follow(ctx, after, limit, true)
}

func (e *Events) follow(ctx context.Context, after int64, limit int, checkPruned bool) ([]Event, error) {
	for {
		select {
		case <-e.closed:
			return nil, ErrClosed
		default:
		}
		appended := e.appended.Wait()

		if e.beforeRead != nil {
			e.beforeRead()
		}
		evs, err := e.readAfter(ctx, after, limit, checkPruned)
		if err != nil {
			// State.Close closes the database just after waking followers,
			// so a read in flight then fails with the driver's error.
			select {
			case <-e.closed:
				return nil, ErrClosed
			default:
			}
			return nil, err
		}
		if len(evs) > 0 {
			return evs, nil
		}
		if e.beforeWait != nil {
			e.beforeWait()
		}
		select {
		case <-appended:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-e.closed:
			return nil, ErrClosed
		}
	}
}

// Close wakes every follower with ErrClosed; Follow returns it from then on.
func (e *Events) Close() {
	e.closeOnce.Do(func() { close(e.closed) })
}
