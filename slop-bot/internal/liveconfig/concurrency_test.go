package liveconfig_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	clock "github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/liveconfig"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
)

var user = ident.UserPrincipal()

type fixture struct {
	t     *testing.T
	dir   string
	cfg   *config.Config
	state *state.State
	// loaded is liveconfig.Options.Loaded; nil loads every harness.
	loaded func(string) bool
}

// newFixture is cfgYAML's config over a state.db of the test's own.
func newFixture(t *testing.T, cfgYAML string) *fixture {
	t.Helper()
	dir := t.TempDir()
	cfg, err := config.Parse([]byte(cfgYAML), dir, dir)
	require.NoError(t, err)
	st := state.New(sqlitextest.Open(t, state.Migrations()), clock.NewFake(time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)))
	t.Cleanup(func() { _ = st.Close() })
	return &fixture{t: t, dir: dir, cfg: cfg, state: st}
}

// load is a daemon's start over the fixture's state.db.
func (f *fixture) load() *liveconfig.Live {
	f.t.Helper()
	l, err := liveconfig.Load(context.Background(), &liveconfig.Options{
		Config: f.cfg, Concurrency: f.state.Concurrency, Defaults: f.state.Settings, Switches: f.state.Settings, Events: f.state.Events,
		Loaded: f.loaded, Logger: slog.New(slog.DiscardHandler),
	})
	require.NoError(f.t, err)
	return l
}

// changes are the concurrency audit events logged, in order.
func (f *fixture) changes() []api.ConcurrencyChangedPayload {
	return events[api.ConcurrencyChangedPayload](f, api.EventConcurrencyChanged)
}

// events are the payloads of the events of type typ logged, in order.
func events[P any](f *fixture, typ api.EventType) []P {
	f.t.Helper()
	evs, err := f.state.Events.ReadAfter(context.Background(), 0, 0)
	require.NoError(f.t, err)
	var out []P
	for _, e := range evs {
		if e.Type != state.EventType(typ) {
			continue
		}
		var p P
		require.NoError(f.t, json.Unmarshal(e.Payload, &p))
		out = append(out, p)
	}
	return out
}

func sources(ss []config.Setting) map[string]string {
	out := map[string]string{}
	for _, s := range ss {
		out[s.Key] = s.Value + " " + string(s.Source)
	}
	return out
}

const file = "concurrency: {max_active: 2, urgent: {max_active: 1}}\n"

func TestAnOverrideIsInForceAtOnceAndAfterARestart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, file)
	l := f.load()
	require.NoError(t, l.SetConcurrency(context.Background(), user, map[string]int{config.KeyMaxActive: 4}))
	want := config.Concurrency{MaxActive: 4, MaxLive: 12, Urgent: config.Pool{MaxActive: 1}, Background: config.Background{MaxWeeklyUsage: 80}, Leads: config.Pool{MaxActive: 4}, Devs: config.Pool{MaxActive: 4}, Reviewers: config.Pool{MaxActive: 4}}
	assert.Equal(t, want, l.ConcurrencyLimits())
	assert.Equal(t, want, f.load().ConcurrencyLimits(), "kept in state.db")
	assert.Equal(t, map[string]string{
		config.KeyMaxActive: "4 override", config.KeyUrgentMaxActive: "1 file", config.KeyMaxLive: "12 derived",
		config.KeyLeadsMaxActive: "4 default", config.KeyDevsMaxActive: "4 default", config.KeyReviewMaxActive: "4 default",
	}, sources(l.ConcurrencySettings()))
	assert.Contains(t, l.Effective(), config.Setting{Key: config.KeyMaxActive, Value: "4", Source: config.Override})

	// The derived max_live followed, so it is recorded too.
	assert.Equal(t, []api.ConcurrencyChangedPayload{
		{By: "user", Key: config.KeyMaxActive, Old: 2, New: 4, Source: "override"},
		{By: "user", Key: config.KeyMaxLive, Old: 6, New: 12, Source: "derived"},
	}, f.changes())
}

func TestResetGoesBackToTheFile(t *testing.T) {
	t.Parallel()
	f := newFixture(t, file)
	l := f.load()
	ctx := context.Background()
	require.NoError(t, l.SetConcurrency(ctx, user, map[string]int{config.KeyMaxActive: 3, config.KeyUrgentMaxActive: 2, config.KeyMaxLive: 8}))
	require.NoError(t, l.ResetConcurrency(ctx, user, []string{config.KeyUrgentMaxActive}))
	assert.Equal(t, config.Concurrency{MaxActive: 3, MaxLive: 8, Urgent: config.Pool{MaxActive: 1}, Background: config.Background{MaxWeeklyUsage: 80}, Leads: config.Pool{MaxActive: 4}, Devs: config.Pool{MaxActive: 4}, Reviewers: config.Pool{MaxActive: 4}}, l.ConcurrencyLimits())
	require.NoError(t, l.ResetConcurrency(ctx, user, nil))
	assert.Equal(t, f.cfg.ConcurrencyLimits(), l.ConcurrencyLimits())
	assert.Equal(t, f.cfg.ConcurrencyLimits(), f.load().ConcurrencyLimits())

	// A reset of what has no override changes nothing, and records nothing.
	require.NoError(t, l.ResetConcurrency(ctx, user, nil))
	assert.Equal(t, []api.ConcurrencyChangedPayload{
		{By: "user", Key: config.KeyMaxActive, Old: 2, New: 3, Source: "override"},
		{By: "user", Key: config.KeyUrgentMaxActive, Old: 1, New: 2, Source: "override"},
		{By: "user", Key: config.KeyMaxLive, Old: 6, New: 8, Source: "override"},
		{By: "user", Key: config.KeyUrgentMaxActive, Old: 2, New: 1, Source: "file"},
		{By: "user", Key: config.KeyMaxActive, Old: 3, New: 2, Source: "file"},
		{By: "user", Key: config.KeyMaxLive, Old: 8, New: 6, Source: "derived"},
	}, f.changes())
}

// What validation refuses changes nothing, in force or in state.db, and
// records nothing.
func TestARefusedChangeLeavesTheLimitsAsTheyWere(t *testing.T) {
	t.Parallel()
	f := newFixture(t, file)
	l := f.load()
	ctx := context.Background()
	require.NoError(t, l.SetConcurrency(ctx, user, map[string]int{config.KeyMaxLive: 4}))
	before := l.ConcurrencyLimits()
	for name, values := range map[string]map[string]int{
		"zero":                    {config.KeyMaxActive: 0},
		"past the set max_live":   {config.KeyMaxActive: 4},
		"below the slots":         {config.KeyMaxLive: 2},
		"unknown key":             {"concurrency.max_idle": 2},
		"nothing":                 {},
		"one bad among good ones": {config.KeyUrgentMaxActive: 2, config.KeyMaxActive: 0},
	} {
		err := l.SetConcurrency(ctx, user, values)
		require.ErrorIs(t, err, config.ErrInvalidOverride, name)
	}
	require.ErrorIs(t, l.ResetConcurrency(ctx, user, []string{"max_active"}), config.ErrInvalidOverride, "a key is the file's")
	assert.Equal(t, before, l.ConcurrencyLimits())
	assert.Equal(t, before, f.load().ConcurrencyLimits())
	assert.Len(t, f.changes(), 1, "only the first set's")
}

// Overrides the file was edited out from under are ignored at start, not
// fatal: the file's limits run, show names them, and a reset drops them.
func TestOverridesThatNoLongerValidateAreIgnoredAtStart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, file)
	require.NoError(t, f.load().SetConcurrency(context.Background(), user, map[string]int{config.KeyUrgentMaxActive: 2}))
	dir := t.TempDir()
	var err error
	f.cfg, err = config.Parse([]byte("concurrency: {max_active: 2, urgent: {max_active: 0}}\n"), dir, dir)
	require.NoError(t, err)

	l := f.load()
	assert.Equal(t, f.cfg.ConcurrencyLimits(), l.ConcurrencyLimits())
	for _, s := range l.ConcurrencySettings() {
		if s.Key == config.KeyUrgentMaxActive {
			assert.Equal(t, "override 2 ignored since the daemon started: it doesn't validate with the file", s.Note)
		}
	}
	require.NoError(t, l.ResetConcurrency(context.Background(), user, nil))
	got, err := f.state.Concurrency.Overrides(context.Background())
	require.NoError(t, err)
	assert.Empty(t, got)
	for _, s := range l.ConcurrencySettings() {
		assert.NotContains(t, s.Note, "ignored", s.Key)
	}
}
