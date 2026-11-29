package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

func settingOf(t *testing.T, ss []api.Setting, key string) api.Setting {
	t.Helper()
	for _, s := range ss {
		if s.Key == key {
			return s
		}
	}
	require.Failf(t, "no setting", "%s isn't among %v", key, ss)
	return api.Setting{}
}

func TestConcurrencyIsShownSetAndResetOverTheSocket(t *testing.T) {
	t.Parallel()
	s := startAgentDaemon(t)
	ctx := context.Background()

	got, err := control.Call(ctx, s.agent, api.ConcurrencyRoute, nil)
	require.NoError(t, err, "an agent reads them, as it reads status")
	assert.Equal(t, api.Setting{Key: config.KeyMaxActive, Value: "4", Source: "default"}, settingOf(t, got.Settings, config.KeyMaxActive))
	assert.Len(t, got.Settings, len(config.ConcurrencyKeys), "the concurrency keys only")

	set, err := control.Call(ctx, s.user, api.SetConcurrencyRoute, &api.ConcurrencySet{Set: map[string]int{config.KeyMaxActive: 2}})
	require.NoError(t, err)
	assert.Equal(t, api.Setting{Key: config.KeyMaxActive, Value: "2", Source: "override"}, settingOf(t, set.Settings, config.KeyMaxActive))
	status, err := control.Call(ctx, s.user, api.StatusRoute, nil)
	require.NoError(t, err)
	assert.Equal(t, "override", settingOf(t, status.Settings, config.KeyMaxActive).Source, "status --settings names it")
	assert.Equal(t, 2, status.Pools[0].Max, "the pool admits by it")

	// Refused as the config file would be: a 400, coded, so the CLI says
	// what was wrong.
	_, err = control.Call(ctx, s.user, api.SetConcurrencyRoute, &api.ConcurrencySet{Set: map[string]int{config.KeyMaxLive: 1}})
	require.ErrorIs(t, err, config.ErrInvalidOverride)
	assert.Equal(t, http.StatusBadRequest, errStatus(t, err))
	assert.ErrorContains(t, err, "concurrency.max_live: 1 is below max_active + urgent.max_active (3)")

	reset, err := control.Call(ctx, s.user, api.ResetConcurrencyRoute, &api.ConcurrencyReset{})
	require.NoError(t, err)
	assert.Equal(t, "default", settingOf(t, reset.Settings, config.KeyMaxActive).Source)

	evs, err := s.d.state.Events.ReadAfter(ctx, 0, 0)
	require.NoError(t, err)
	var changes []api.ConcurrencyChangedPayload
	for i := range evs {
		if evs[i].Type == state.EventType(api.EventConcurrencyChanged) {
			changes = append(changes, payloadOf[api.ConcurrencyChangedPayload](t, &evs[i]))
		}
	}
	assert.Contains(t, changes, api.ConcurrencyChangedPayload{By: "user", Key: config.KeyMaxActive, Old: 4, New: 2, Source: "override"})
	assert.Contains(t, changes, api.ConcurrencyChangedPayload{By: "user", Key: config.KeyMaxActive, Old: 2, New: 4, Source: "default"})
}

type countingKicker struct{ n atomic.Int32 }

func (k *countingKicker) Kick() { k.n.Add(1) }

// A change kicks the scheduler, so what a raised limit has room for starts
// now; a refused one doesn't.
func TestAConcurrencyChangeKicksTheScheduler(t *testing.T) {
	t.Parallel()
	s := startAgentDaemon(t)
	kicks := &countingKicker{}
	cr := &concurrencyRoutes{limits: s.d.limits, scheduler: kicks}
	r := &control.Request{Request: httptest.NewRequest(http.MethodPost, "/v1/concurrency", nil), By: ident.UserPrincipal()}

	_, err := cr.set(r, &api.ConcurrencySet{Set: map[string]int{config.KeyMaxActive: 0}})
	require.ErrorIs(t, err, config.ErrInvalidOverride)
	_, err = cr.reset(r, &api.ConcurrencyReset{Keys: []string{"max_active"}})
	require.ErrorIs(t, err, config.ErrInvalidOverride)
	assert.Zero(t, kicks.n.Load())
	_, err = cr.set(r, &api.ConcurrencySet{Set: map[string]int{config.KeyMaxActive: 6}})
	require.NoError(t, err)
	assert.Equal(t, int32(1), kicks.n.Load())
	_, err = cr.reset(r, &api.ConcurrencyReset{})
	require.NoError(t, err)
	assert.Equal(t, int32(2), kicks.n.Load())
}
