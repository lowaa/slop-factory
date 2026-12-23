package config

import (
	"errors"
	"fmt"
	"maps"
	"slices"
)

// The concurrency keys a runtime override (`slop-bot concurrency set`) may
// change: the config file's own, so an override and the line it stands in
// for read the same.
const (
	KeyMaxActive       = "concurrency.max_active"
	KeyUrgentMaxActive = "concurrency.urgent.max_active"
	KeyMaxLive         = "concurrency.max_live"
	KeyLeadsMaxActive  = "concurrency.leads.max_active"
	KeyDevsMaxActive   = "concurrency.devs.max_active"
	KeyReviewMaxActive = "concurrency.reviewers.max_active"
)

// ConcurrencyKeys is every key an override may change, in Effective's
// order.
var ConcurrencyKeys = []string{KeyMaxActive, KeyUrgentMaxActive, KeyLeadsMaxActive, KeyDevsMaxActive, KeyReviewMaxActive, KeyMaxLive}

// MaxOverride bounds an override far above any machine's agents, so the
// arithmetic deriving max_live and summing the slots can't wrap round and
// pass the checks.
const MaxOverride = 1 << 16

// ErrInvalidOverride is a concurrency override refused, as the config file
// would be refused for the same values.
var ErrInvalidOverride = errors.New("invalid concurrency override")

// ConcurrencyLimits is the config file's limits, defaulted and derived:
// what runs with no override.
func (c *Config) ConcurrencyLimits() Concurrency { return c.Concurrency }

// WithOverrides is c with overrides (a value by key) in place of its
// concurrency limits, validated as Parse validates the file, and each at
// least 1. A max_live neither the file nor an override sets is derived
// again from the limits that result, as Parse derives it, so raising
// max_active alone doesn't leave max_live below it.
//
// An urgent.max_active override needs the urgent pool on in the file: 0
// there routes urgent tickets to the normal pool, and which pool a ticket
// belongs to isn't changed at run time.
//
// The result is a copy: c is unchanged. Its Effective names each
// overridden value's source as Override.
func (c *Config) WithOverrides(overrides map[string]int) (*Config, error) {
	out := *c
	out.file = c.fileConfig()
	out.overrides = maps.Clone(overrides)
	v := &validation{}
	for _, key := range slices.Sorted(maps.Keys(overrides)) {
		n := overrides[key]
		switch {
		case n < 1:
			v.add("%s: %d is below 1", key, n)
		case n > MaxOverride:
			v.add("%s: %d is above %d", key, n, MaxOverride)
		}
		switch key {
		case KeyMaxActive:
			out.Concurrency.MaxActive = n
		case KeyUrgentMaxActive:
			if !c.UrgentPool() {
				v.add("%s: the urgent pool is off in the config file (0); turn it on there", key)
			}
			out.Concurrency.Urgent.MaxActive = n
		case KeyLeadsMaxActive:
			out.Concurrency.Leads.MaxActive = n
		case KeyDevsMaxActive:
			out.Concurrency.Devs.MaxActive = n
		case KeyReviewMaxActive:
			out.Concurrency.Reviewers.MaxActive = n
		case KeyMaxLive:
			out.Concurrency.MaxLive = n
		default:
			v.add("%s: not a concurrency key (have: %v)", key, ConcurrencyKeys)
		}
	}
	if _, ok := overrides[KeyMaxLive]; !ok && !c.set[KeyMaxLive] {
		out.Concurrency.MaxLive = out.derivedMaxLive()
	}
	out.validateConcurrency(v)
	if len(v.errs) > 0 {
		return nil, fmt.Errorf("%w: %w", ErrInvalidOverride, errors.Join(v.errs...))
	}
	return &out, nil
}

// overridden reports whether key's value is a runtime override's.
func (c *Config) overridden(key string) bool {
	if key == KeyDefaultHarness {
		return c.defaultOverride
	}
	if _, ok := c.deletionOverrides[key]; ok {
		return true
	}
	_, ok := c.overrides[key]
	return ok
}

// fileConfig is the config the file made: c, or what c overrides.
func (c *Config) fileConfig() *Config {
	if c.file != nil {
		return c.file
	}
	return c
}
