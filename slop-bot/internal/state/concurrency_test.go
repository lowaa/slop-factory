package state_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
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
