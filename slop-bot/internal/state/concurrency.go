package state

import (
	"context"
	"fmt"
	"maps"

	"github.com/uptrace/bun"

	clock "github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
)

type concurrencyRow struct {
	bun.BaseModel `bun:"table:concurrency_overrides"`

	Key       string `bun:"key,pk"`
	Value     int    `bun:"value"`
	UpdatedAt int64  `bun:"updated_at"`
}

// Concurrency holds the runtime overrides of the config file's concurrency
// limits, by the file's key. The table refuses an unknown key and a value
// below 1; the rules across keys, which depend on the file too, are the
// caller's, checked in the write's transaction (ConcurrencyChange.Check).
type Concurrency struct {
	db     *sqlitex.DB
	clock  clock.Clock
	events *Events
}

// ConcurrencyChange is one change to the overrides.
type ConcurrencyChange struct {
	// Set are new values by key; Reset are keys whose override is dropped.
	Set   map[string]int
	Reset []string
	// Check is given the overrides as they stand and as the change would
	// leave them, inside the write's transaction, so no other change can
	// land between what it checks and what is written. Its error refuses
	// the change, and nothing is written. Otherwise it returns the events
	// that record the change, appended in the same transaction.
	Check func(before, after map[string]int) ([]*NewEvent, error)
}

// Overrides is every override, by key.
func (c *Concurrency) Overrides(ctx context.Context) (map[string]int, error) {
	return c.overrides(ctx, c.db.Reader())
}

func (c *Concurrency) overrides(ctx context.Context, q sqlitex.Q) (map[string]int, error) {
	var rows []concurrencyRow
	if err := q.NewSelect().Model(&rows).Scan(ctx); err != nil {
		return nil, fmt.Errorf("state: reading the concurrency overrides: %w", err)
	}
	out := make(map[string]int, len(rows))
	for _, r := range rows {
		out[r.Key] = r.Value
	}
	return out, nil
}

// Change applies ch, with the events its Check returns, in one
// transaction, and returns the overrides it leaves.
func (c *Concurrency) Change(ctx context.Context, ch *ConcurrencyChange) (map[string]int, error) {
	var after map[string]int
	err := c.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		before, err := c.overrides(ctx, tx)
		if err != nil {
			return err
		}
		after = maps.Clone(before)
		for _, key := range ch.Reset {
			delete(after, key)
		}
		maps.Copy(after, ch.Set)
		evs, err := ch.Check(before, after)
		if err != nil {
			return err
		}
		return c.write(ctx, tx, ch, evs)
	})
	if err != nil {
		return nil, err
	}
	return after, nil
}

// write is ch's rows, and evs, in tx.
func (c *Concurrency) write(ctx context.Context, tx *sqlitex.Tx, ch *ConcurrencyChange, evs []*NewEvent) error {
	if len(ch.Reset) > 0 {
		if _, err := tx.NewDelete().Model((*concurrencyRow)(nil)).Where("key IN (?)", bun.List(ch.Reset)).Exec(ctx); err != nil {
			return fmt.Errorf("state: dropping concurrency overrides: %w", err)
		}
	}
	at := ms.Encode(c.clock.Now())
	for key, value := range ch.Set {
		row := &concurrencyRow{Key: key, Value: value, UpdatedAt: at}
		if _, err := sqlitex.Upsert(tx, row, "key", "value", "updated_at").Exec(ctx); err != nil {
			return fmt.Errorf("state: setting concurrency override %s: %w", key, err)
		}
	}
	for _, ev := range evs {
		if _, err := c.events.appendTx(ctx, tx, ev); err != nil {
			return err
		}
	}
	return nil
}
