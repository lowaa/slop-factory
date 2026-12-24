package config

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func settingsByKey(c *Config) map[string]Setting {
	out := map[string]Setting{}
	for _, s := range c.Effective() {
		out[s.Key] = s
	}
	return out
}

func TestAnOverrideReplacesItsKeyAndADerivedMaxLiveFollowsIt(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "concurrency: {max_active: 2, urgent: {max_active: 1}}\n")
	require.NoError(t, err)
	o, err := c.WithOverrides(map[string]int{KeyMaxActive: 5})
	require.NoError(t, err)
	assert.Equal(t, Concurrency{MaxActive: 5, MaxLive: 15, Urgent: Pool{MaxActive: 1}, Background: Background{MaxWeeklyUsage: DefaultMaxWeeklyUsage}, Leads: Pool{MaxActive: DefaultRoleMaxActive}, Devs: Pool{MaxActive: DefaultRoleMaxActive}, Reviewers: Pool{MaxActive: DefaultRoleMaxActive}}, o.ConcurrencyLimits())
	assert.Equal(t, Concurrency{MaxActive: 2, MaxLive: 6, Urgent: Pool{MaxActive: 1}, Background: Background{MaxWeeklyUsage: DefaultMaxWeeklyUsage}, Leads: Pool{MaxActive: DefaultRoleMaxActive}, Devs: Pool{MaxActive: DefaultRoleMaxActive}, Reviewers: Pool{MaxActive: DefaultRoleMaxActive}}, c.ConcurrencyLimits(), "the file's is unchanged")

	got := settingsByKey(o)
	assert.Equal(t, Setting{Key: KeyMaxActive, Value: "5", Source: Override}, got[KeyMaxActive])
	assert.Equal(t, Derived, got[KeyMaxLive].Source)
	assert.Equal(t, FromFile, got[KeyUrgentMaxActive].Source)
	assert.Equal(t, Setting{Key: "autonomy.budget", Value: "30", Source: Derived,
		Note: "tickets_per_agent × 3 slots (the file's: an override doesn't change it)"}, got["autonomy.budget"])

	o, err = c.WithOverrides(map[string]int{KeyMaxLive: 3})
	require.NoError(t, err)
	assert.Equal(t, Setting{Key: KeyMaxLive, Value: "3", Source: Override}, settingsByKey(o)[KeyMaxLive])
	assert.Equal(t, "tickets_per_agent × 3 slots", settingsByKey(o)["autonomy.budget"].Note)
}

// A max_live the file wrote isn't derived again: raising max_active past it
// is refused, as the file would be.
func TestAnOverrideIsValidatedAsTheFileIs(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "concurrency: {max_active: 2, max_live: 4, urgent: {max_active: 1}}\n")
	require.NoError(t, err)
	off, err := parse(t, "concurrency: {urgent: {max_active: 0}}\n")
	require.NoError(t, err)
	for name, tc := range map[string]struct {
		c    *Config
		ov   map[string]int
		want string
	}{
		"max_active zero":      {c, map[string]int{KeyMaxActive: 0}, "concurrency.max_active: 0 is below 1"},
		"urgent zero":          {c, map[string]int{KeyUrgentMaxActive: 0}, "concurrency.urgent.max_active: 0 is below 1"},
		"past a file max_live": {c, map[string]int{KeyMaxActive: 4}, "concurrency.max_live: 4 is below max_active + urgent.max_active (5)"},
		"max_live too low":     {c, map[string]int{KeyMaxLive: 2}, "concurrency.max_live: 2 is below max_active + urgent.max_active (3)"},
		"urgent pool off":      {off, map[string]int{KeyUrgentMaxActive: 1}, "the urgent pool is off in the config file"},
		"unknown key":          {c, map[string]int{"concurrency.max_idle": 1}, "concurrency.max_idle: not a concurrency key"},
		// 3 × max_active, deriving max_live, would wrap negative and pass.
		"overflowing": {off, map[string]int{KeyMaxActive: math.MaxInt}, "concurrency.max_active: 9223372036854775807 is above 65536"},
	} {
		_, err := tc.c.WithOverrides(tc.ov)
		require.ErrorIs(t, err, ErrInvalidOverride, name)
		assert.ErrorContains(t, err, tc.want, name)
	}
}

func TestRolePoolDefaultsSlotsAndOverrides(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "workflow: {enabled: true}\nconcurrency: {max_active: 2, urgent: {max_active: 1}, leads: {max_active: 2}, devs: {max_active: 3}, reviewers: {max_active: 4}}\n")
	require.NoError(t, err)
	limits := c.ConcurrencyLimits()
	assert.Equal(t, 2, limits.Leads.MaxActive)
	assert.Equal(t, 3, limits.Devs.MaxActive)
	assert.Equal(t, 4, limits.Reviewers.MaxActive)
	assert.Equal(t, 2+1+2+3+4, c.Slots())
	assert.Equal(t, c.Slots(), limits.MaxLive, "the workflow's derived max_live covers all the pools")

	o, err := c.WithOverrides(map[string]int{KeyLeadsMaxActive: 5, KeyDevsMaxActive: 6, KeyReviewMaxActive: 7})
	require.NoError(t, err)
	assert.Equal(t, 5, o.ConcurrencyLimits().Leads.MaxActive)
	assert.Equal(t, 6, o.ConcurrencyLimits().Devs.MaxActive)
	assert.Equal(t, 7, o.ConcurrencyLimits().Reviewers.MaxActive)
	got := settingsByKey(o)
	note := "used by tickets in the team workflow"
	assert.Equal(t, Setting{Key: KeyLeadsMaxActive, Value: "5", Source: Override, Note: note}, got[KeyLeadsMaxActive])
	assert.Equal(t, Setting{Key: KeyDevsMaxActive, Value: "6", Source: Override, Note: note}, got[KeyDevsMaxActive])
	assert.Equal(t, Setting{Key: KeyReviewMaxActive, Value: "7", Source: Override, Note: note}, got[KeyReviewMaxActive])

	off, err := parse(t, "concurrency: {max_active: 2, urgent: {max_active: 1}}\n")
	require.NoError(t, err)
	assert.Equal(t, 2+1, off.Slots(), "role pools don't count while the workflow is off")
	assert.Equal(t, "used by tickets in the team workflow", settingsByKey(off)[KeyLeadsMaxActive].Note)
}

func TestRolePoolConfigIsValidated(t *testing.T) {
	t.Parallel()
	for _, tc := range map[string]struct{ yaml, want string }{
		"zero lead":    {"concurrency: {leads: {max_active: 0}}\n", "concurrency.leads.max_active: must be at least 1"},
		"zero dev":     {"concurrency: {devs: {max_active: 0}}\n", "concurrency.devs.max_active: must be at least 1"},
		"zero review":  {"concurrency: {reviewers: {max_active: 0}}\n", "concurrency.reviewers.max_active: must be at least 1"},
		"max_live low": {"workflow: {enabled: true}\nconcurrency: {max_active: 1, urgent: {max_active: 0}, max_live: 5}\n", "concurrency.max_live: 5 is below the slot total (13)"},
	} {
		_, err := parse(t, tc.yaml)
		require.Error(t, err, tc.yaml)
		assert.ErrorContains(t, err, tc.want, tc.yaml)
	}
}
