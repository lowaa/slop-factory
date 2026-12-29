package state_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

func TestDeparturesAreRecordedReplacedAndCleared(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	all, err := f.Settings.Departures(ctx)
	require.NoError(t, err)
	assert.Empty(t, all)

	require.NoError(t, f.Settings.SetDeparture(ctx, "7", &state.Departure{Agent: "t7-a", Since: t0}))
	require.NoError(t, f.Settings.SetDeparture(ctx, "8", &state.Departure{Agent: "t8-a", Since: t0}))
	gone := state.Departure{Agent: "t7-a", WIP: true, Since: t0, Deadline: t0.Add(time.Minute), LeftAt: t0.Add(time.Hour)}
	require.NoError(t, f.Settings.SetDeparture(ctx, "7", &gone))
	all, err = f.Settings.Departures(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[ident.TicketID]state.Departure{"7": gone, "8": {Agent: "t8-a", Since: t0}}, all)

	require.NoError(t, f.Settings.ClearDeparture(ctx, "7"))
	require.NoError(t, f.Settings.ClearDeparture(ctx, "7"), "clearing nothing")
	all, err = f.Settings.Departures(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"8"}, keys(all))
}

func TestDepartureStorageFailures(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newFixture(t)
	require.NoError(t, f.exec(t, "INSERT INTO settings (key, value, updated_at) VALUES ('host.departures', 'not json', 0)"))
	_, err := f.Settings.Departures(ctx)
	require.ErrorContains(t, err, "host.departures")
	require.Error(t, f.Settings.SetDeparture(ctx, "7", &state.Departure{}), "what is there isn't overwritten")
	require.NoError(t, f.exec(t, "DROP TABLE settings"))
	_, err = f.Settings.Departures(ctx)
	require.Error(t, err)
	require.Error(t, f.Settings.ClearDeparture(ctx, "7"))
}
