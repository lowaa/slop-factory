package daemon

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
)

func TestTheHostIsCordonedAndUncordonedOverTheSocket(t *testing.T) {
	t.Parallel()
	s := startAgentDaemon(t)
	ctx := context.Background()
	shown := func() *api.Host {
		t.Helper()
		st, err := control.Call(ctx, s.agent, api.StatusRoute, nil)
		require.NoError(t, err)
		h, err := control.Call(ctx, s.user, api.HealthRoute, nil)
		require.NoError(t, err)
		assert.Equal(t, st.Host, h.Host, "health and status agree")
		return st.Host
	}
	assert.Nil(t, shown(), "a host in service says nothing")

	got, err := control.Call(ctx, s.user, api.CordonRoute, nil)
	require.NoError(t, err)
	assert.True(t, got.Changed)
	assert.Equal(t, api.HostCordoned, got.Host.State)
	assert.False(t, got.Host.Since.IsZero())
	assert.Equal(t, &got.Host, shown())

	got, err = control.Call(ctx, s.user, api.UncordonRoute, nil)
	require.NoError(t, err)
	assert.Equal(t, api.HostChange{Host: api.Host{State: api.HostInService}, Changed: true}, *got)
	assert.Nil(t, shown())
}

func TestAnAgentCantTakeTheHostOutOfService(t *testing.T) {
	t.Parallel()
	s := startAgentDaemon(t)
	ctx := context.Background()
	_, err := control.Call(ctx, s.agent, api.CordonRoute, nil)
	require.ErrorIs(t, err, control.ErrUserOnlyRoute)
	_, err = control.Call(ctx, s.agent, api.DrainRoute, &api.HostDrain{})
	require.ErrorIs(t, err, control.ErrUserOnlyRoute)
	_, err = control.Call(ctx, s.agent, api.UncordonRoute, nil)
	require.ErrorIs(t, err, control.ErrUserOnlyRoute)

	_, err = control.Call(ctx, s.user, api.DrainRoute, &api.HostDrain{TimeoutMS: -1})
	require.ErrorIs(t, err, agents.ErrDrainTimeout)
	assert.Equal(t, http.StatusBadRequest, errStatus(t, err))
}
