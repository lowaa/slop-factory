package state_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
)

const (
	maxActive = "concurrency.max_active"
	maxLive   = "concurrency.max_live"
)

// allow is a Check that refuses nothing and records the change as one
// event.
func allow(before, after map[string]int) ([]*state.NewEvent, error) {
	b, err := json.Marshal(map[string]any{"before": before, "after": after})
	if err != nil {
		return nil, err
	}
	return []*state.NewEvent{{Type: "concurrency.changed", Payload: b}}, nil
}

func TestConcurrencyOverridesAreSetAndResetWithTheirEvents(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	got, err := f.Concurrency.Overrides(ctx)
	require.NoError(t, err)
	assert.Empty(t, got)

	after, err := f.Concurrency.Change(ctx, &state.ConcurrencyChange{Set: map[string]int{maxActive: 2, maxLive: 6}, Check: allow})
	require.NoError(t, err)
	assert.Equal(t, map[string]int{maxActive: 2, maxLive: 6}, after)
	after, err = f.Concurrency.Change(ctx, &state.ConcurrencyChange{Set: map[string]int{maxActive: 3}, Reset: []string{maxLive}, Check: allow})
	require.NoError(t, err)
	assert.Equal(t, map[string]int{maxActive: 3}, after)

	got, err = f.Concurrency.Overrides(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{maxActive: 3}, got, "what was returned is what was kept")
	evs, err := f.Events.ReadAfter(ctx, 0, 0)
	require.NoError(t, err)
	require.Len(t, evs, 2)
	assert.JSONEq(t, `{"before": {}, "after": {"concurrency.max_active": 2, "concurrency.max_live": 6}}`, string(evs[0].Payload))
	assert.JSONEq(t, `{"before": {"concurrency.max_active": 2, "concurrency.max_live": 6}, "after": {"concurrency.max_active": 3}}`,
		string(evs[1].Payload))
}

// A Check that refuses writes nothing, and no event.
func TestARefusedConcurrencyChangeWritesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	_, err := f.Concurrency.Change(ctx, &state.ConcurrencyChange{Set: map[string]int{maxActive: 2}, Check: allow})
	require.NoError(t, err)
	refused := errors.New("max_live is below the slots")
	_, err = f.Concurrency.Change(ctx, &state.ConcurrencyChange{
		Set: map[string]int{maxLive: 1}, Reset: []string{maxActive},
		Check: func(before, after map[string]int) ([]*state.NewEvent, error) {
			assert.Equal(t, map[string]int{maxActive: 2}, before)
			assert.Equal(t, map[string]int{maxLive: 1}, after)
			return nil, refused
		},
	})
	require.ErrorIs(t, err, refused)
	got, err := f.Concurrency.Overrides(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{maxActive: 2}, got)
	evs, err := f.Events.ReadAfter(ctx, 0, 0)
	require.NoError(t, err)
	assert.Len(t, evs, 1, "only the first change's")
}

// The table itself refuses what no config could hold, whatever a caller's
// Check let through, and the change's event with it.
func TestTheDatabaseRefusesAnUnknownKeyOrAValueBelowOne(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]map[string]int{
		"zero":        {maxActive: 0},
		"negative":    {maxLive: -1},
		"unknown key": {"concurrency.max_idle": 3},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			ctx := context.Background()
			_, err := f.Concurrency.Change(ctx, &state.ConcurrencyChange{Set: set, Check: allow})
			require.ErrorContains(t, err, "CHECK constraint failed")
			got, err := f.Concurrency.Overrides(ctx)
			require.NoError(t, err)
			assert.Empty(t, got)
			evs, err := f.Events.ReadAfter(ctx, 0, 0)
			require.NoError(t, err)
			assert.Empty(t, evs)
		})
	}
}

// A change and its audit commit together: an override whose event can't be
// written isn't kept, nor is anything of a reset that couldn't drop its
// rows.
func TestAConcurrencyChangeThatCantBeWrittenWholeKeepsNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	_, err := f.Concurrency.Change(ctx, &state.ConcurrencyChange{Set: map[string]int{maxActive: 2}, Check: allow})
	require.NoError(t, err)
	require.NoError(t, sqlitextest.Exec(t, f.db, `CREATE TRIGGER no_events BEFORE INSERT ON events
		BEGIN SELECT RAISE(ABORT, 'events refused'); END`))
	_, err = f.Concurrency.Change(ctx, &state.ConcurrencyChange{Set: map[string]int{maxActive: 3, maxLive: 9}, Check: allow})
	require.ErrorContains(t, err, "events refused")
	require.NoError(t, sqlitextest.Exec(t, f.db, `CREATE TRIGGER no_drops BEFORE DELETE ON concurrency_overrides
		BEGIN SELECT RAISE(ABORT, 'drops refused'); END`))
	_, err = f.Concurrency.Change(ctx, &state.ConcurrencyChange{Reset: []string{maxActive}, Check: allow})
	require.ErrorContains(t, err, "state: dropping concurrency overrides")

	got, err := f.Concurrency.Overrides(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{maxActive: 2}, got)

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = f.Concurrency.Overrides(cancelled)
	require.ErrorIs(t, err, context.Canceled)
	assert.ErrorContains(t, err, "state: reading the concurrency overrides")
	_, err = f.Concurrency.Change(cancelled, &state.ConcurrencyChange{Set: map[string]int{maxActive: 3}, Check: allow})
	require.ErrorIs(t, err, context.Canceled)
}

// Migration 00026 rebuilds concurrency_overrides, queue and agents to allow the
// roles. What each held must come through, column for column: the limits a
// user set at runtime, for one, are nowhere else.
func TestTheRoleConcurrencyMigrationKeepsEveryRow(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	tables := map[string]string{
		"concurrency_overrides": "key, value, updated_at",
		"queue":                 "ticket_id, pool, lane, position, enqueued_at",
		"agents": `id, ticket_id, harness, driver, model, effort, conversation_id, mode, lease_holder, lease_expires_at,
			tui_session, pool, state, state_since, progress_note, token_hash, created_at, ended_at, given_up,
			conversation_dir, moved_to, move_model, move_effort, move_turning, handover_from, discussing`,
	}
	read := func(db *sqlitex.DB) map[string][]string {
		out := map[string][]string{}
		for table, columns := range tables {
			var rows []string
			require.NoError(t, db.Reader().NewRaw("SELECT json_array("+columns+") AS r FROM "+table+" ORDER BY r").Scan(ctx, &rows))
			out[table] = rows
		}
		return out
	}
	var before map[string][]string
	f := upgraded(t, migrationsUpTo(t, 25), func(db *sqlitex.DB) {
		insertOldAgent(t, db, "attached", "1")
		insertOldAgent(t, db, "ended", "2")
		for _, q := range []string{
			`INSERT INTO concurrency_overrides (key, value, updated_at) VALUES
				('concurrency.max_active', 3, 10), ('concurrency.urgent.max_active', 2, 20), ('concurrency.max_live', 9, 30)`,
			`INSERT INTO queue (ticket_id, pool, lane, position, enqueued_at) VALUES ('3', 'normal', 0, 7, 40), ('4', 'urgent', 1, 8, 50)`,
			// Each column its own value, so that none can be copied into another.
			`UPDATE agents SET model = 'm', effort = 'e', conversation_id = 'c', mode = 'attached', lease_holder = 'l',
				lease_expires_at = 60, tui_session = 't', pool = 'urgent', state = 'attached', state_since = 61,
				progress_note = 'p', created_at = 62, conversation_dir = 'd', moved_to = 'mt', move_model = 'mm',
				move_effort = 'me', move_turning = 1, handover_from = 'h', discussing = 2 WHERE id = 'attached'`,
			`UPDATE agents SET state = 'released', ended_at = 70, given_up = 1 WHERE id = 'ended'`,
		} {
			require.NoError(t, sqlitextest.Exec(t, db, q))
		}
		before = read(db)
	})
	for table, n := range map[string]int{"concurrency_overrides": 3, "queue": 2, "agents": 2} {
		require.Len(t, before[table], n, table)
	}
	assert.Equal(t, before, read(f.db))
}
