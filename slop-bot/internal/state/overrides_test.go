package state_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

func TestSwitchOverridesAreSetAndDroppedWithTheirEvents(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	var seen [][2]map[string]bool
	change := func(key string, v *bool) (map[string]bool, error) {
		return f.Settings.ChangeSwitch(ctx, &state.SwitchChange{Key: key, Value: v, Check: func(before, after map[string]bool) ([]*state.NewEvent, error) {
			seen = append(seen, [2]map[string]bool{before, after})
			return []*state.NewEvent{{Type: "setting.changed"}}, nil
		}})
	}
	off, on := false, true
	after, err := change("ticketing.a", &off)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"ticketing.a": false}, after)
	_, err = change("ticketing.b", &on)
	require.NoError(t, err)
	got, err := f.Settings.SwitchOverrides(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"ticketing.a": false, "ticketing.b": true}, got)

	after, err = change("ticketing.a", nil)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"ticketing.b": true}, after)
	got, err = f.Settings.SwitchOverrides(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"ticketing.b": true}, got)
	assert.Equal(t, map[string]bool{"ticketing.a": false, "ticketing.b": true}, seen[2][0], "Check sees what stood")
	evs, err := f.Events.ReadAfter(ctx, 0, 0)
	require.NoError(t, err)
	assert.Len(t, evs, 3)

	// Only the overrides: the table's other settings aren't among them.
	require.NoError(t, f.Settings.SetAutonomy(ctx, true))
	got, err = f.Settings.SwitchOverrides(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"ticketing.b": true}, got)
}

func TestARefusedSwitchChangeWritesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	refused := errors.New("refused")
	off := false
	_, err := f.Settings.ChangeSwitch(ctx, &state.SwitchChange{Key: "ticketing.a", Value: &off, Check: func(_, _ map[string]bool) ([]*state.NewEvent, error) {
		return nil, refused
	}})
	require.ErrorIs(t, err, refused)
	got, err := f.Settings.SwitchOverrides(ctx)
	require.NoError(t, err)
	assert.Empty(t, got)
	evs, err := f.Events.ReadAfter(ctx, 0, 0)
	require.NoError(t, err)
	assert.Empty(t, evs)
}

// A change and its audit commit together, as a concurrency override's do.
func TestASwitchChangeWhoseEventCantBeWrittenIsntKept(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	require.NoError(t, f.exec(t, `CREATE TRIGGER no_events BEFORE INSERT ON events
		BEGIN SELECT RAISE(ABORT, 'events refused'); END`))
	off := false
	_, err := f.Settings.ChangeSwitch(t.Context(), &state.SwitchChange{Key: "ticketing.a", Value: &off, Check: func(_, _ map[string]bool) ([]*state.NewEvent, error) {
		return []*state.NewEvent{{Type: "setting.changed"}}, nil
	}})
	require.ErrorContains(t, err, "events refused")
	got, err := f.Settings.SwitchOverrides(t.Context())
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestAnUnreadableSwitchOverrideIsAnError(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	require.NoError(t, f.exec(t, `INSERT INTO settings (key, value, updated_at) VALUES ('override.ticketing.a', 'maybe', 1)`))
	_, err := f.Settings.SwitchOverrides(ctx)
	require.ErrorContains(t, err, "override.ticketing.a")
	require.NoError(t, f.exec(t, "DROP TABLE settings"))
	_, err = f.Settings.SwitchOverrides(ctx)
	require.ErrorContains(t, err, "reading the switch overrides")
	_, err = f.Settings.ChangeSwitch(ctx, &state.SwitchChange{Key: "ticketing.a", Check: func(_, _ map[string]bool) ([]*state.NewEvent, error) {
		t.Fatal("cannot change an unreadable override")
		return nil, nil
	}})
	require.ErrorContains(t, err, "reading the switch overrides")
}
