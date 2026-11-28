package sqlitex

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"github.com/uptrace/bun"
)

// Notifier wakes everyone waiting for a change, with no polling: a store
// calls Notify once a write commits (Tx.AfterCommit), and a follower takes
// Wait's channel before it reads, so a write that commits after the read
// still closes the channel it then waits on.
type Notifier struct {
	mu sync.Mutex
	ch chan struct{}
}

// NewNotifier returns a Notifier with nobody waiting.
func NewNotifier() *Notifier { return &Notifier{ch: make(chan struct{})} }

// Wait returns a channel the next Notify closes.
func (n *Notifier) Wait() <-chan struct{} {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.ch
}

// Notify wakes every Wait so far.
func (n *Notifier) Notify() {
	n.mu.Lock()
	defer n.mu.Unlock()
	close(n.ch)
	n.ch = make(chan struct{})
}

// Upsert inserts model, or, when a row with the same conflict key exists,
// sets that row's update columns to model's.
func Upsert(q Q, model any, conflict string, update ...string) *bun.InsertQuery {
	ins := q.NewInsert().Model(model).On("CONFLICT (" + conflict + ") DO UPDATE")
	for _, col := range update {
		ins = ins.Set(col + " = EXCLUDED." + col)
	}
	return ins
}

// MapRows converts each of rows with conv, in order. It never returns nil,
// so an empty result encodes as [] rather than null.
func MapRows[R, T any](rows []R, conv func(*R) T) []T {
	out := make([]T, len(rows))
	for i := range rows {
		out[i] = conv(&rows[i])
	}
	return out
}

// Scanner is a query that scans into dest: bun's select and raw queries.
type Scanner interface {
	Scan(ctx context.Context, dest ...any) error
}

// ScanOne runs a query expected to find at most one row. found is false,
// with no error, when it finds none.
func ScanOne(ctx context.Context, q Scanner, dest ...any) (found bool, err error) {
	err = q.Scan(ctx, dest...)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// TimeCodec stores a time.Time as an INTEGER count of unit since the unix
// epoch, UTC. Integers order and compare numerically, where text timestamps
// order correctly only while every writer formats them alike. Each database
// keeps the unit its schema documents: Millis in state.db, Nanos in
// tickets.db.
type TimeCodec struct{ unit time.Duration }

var (
	// Millis is state.db's unit.
	Millis = TimeCodec{unit: time.Millisecond}
	// Nanos is tickets.db's unit.
	Nanos = TimeCodec{unit: time.Nanosecond}
)

// Encode is t as stored.
func (c TimeCodec) Encode(t time.Time) int64 {
	if c.unit == time.Nanosecond {
		return t.UnixNano()
	}
	return t.UnixMilli()
}

// Decode is the time n stores, in UTC.
func (c TimeCodec) Decode(n int64) time.Time {
	if c.unit == time.Nanosecond {
		return time.Unix(0, n).UTC()
	}
	return time.UnixMilli(n).UTC()
}

// EncodePtr is Encode for a nullable column: nil stays NULL.
func (c TimeCodec) EncodePtr(t *time.Time) *int64 {
	if t == nil {
		return nil
	}
	n := c.Encode(*t)
	return &n
}

// DecodePtr is Decode for a nullable column: NULL is nil.
func (c TimeCodec) DecodePtr(n *int64) *time.Time {
	if n == nil {
		return nil
	}
	t := c.Decode(*n)
	return &t
}

// Round is t at the precision it is stored at, so what a write returns
// equals what a later read returns.
func (c TimeCodec) Round(t time.Time) time.Time { return c.Decode(c.Encode(t)) }
