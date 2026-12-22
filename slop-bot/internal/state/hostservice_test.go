package state_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

func TestTheHostsStateIsKeptWithItsEvent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	h, err := f.Settings.HostService(ctx)
	require.NoError(t, err)
	assert.Equal(t, &state.HostService{State: state.HostInService}, h, "in service until it is set")

	draining := &state.HostService{State: state.HostDraining, Since: t0, Deadline: t0.Add(time.Hour), DrainedAt: t0.Add(time.Minute)}
	require.NoError(t, f.Settings.SetHostService(ctx, draining, &state.NewEvent{Type: "host.draining"}))
	h, err = f.Settings.HostService(ctx)
	require.NoError(t, err)
	assert.Equal(t, draining, h)

	require.NoError(t, f.Settings.SetHostService(ctx, &state.HostService{State: state.HostInService}, &state.NewEvent{Type: "host.uncordoned"}))
	h, err = f.Settings.HostService(ctx)
	require.NoError(t, err)
	assert.Equal(t, state.HostInService, h.State)

	evs, err := f.Events.ReadAfter(ctx, 0, 0)
	require.NoError(t, err)
	require.Len(t, evs, 2)
	assert.Equal(t, state.EventType("host.uncordoned"), evs[1].Type)
}

// A state that can't be read is an error, never a host back in service.
func TestAnUnreadableHostStateIsAnError(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	require.NoError(t, f.exec(t, `INSERT INTO settings (key, value, updated_at) VALUES ('host.service', 'broken', 1)`))
	h, err := f.Settings.HostService(context.Background())
	assert.Nil(t, h)
	assert.ErrorContains(t, err, `state: setting host.service is "broken"`)
}
