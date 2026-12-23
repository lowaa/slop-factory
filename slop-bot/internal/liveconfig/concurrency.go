package liveconfig

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// ConcurrencySettings is the concurrency limits in force, each with its
// source.
func (l *Live) ConcurrencySettings() []config.Setting {
	l.mu.Lock()
	ignored := l.ignored
	l.mu.Unlock()
	var out []config.Setting
	for _, s := range l.Effective() {
		if !slices.Contains(config.ConcurrencyKeys, s.Key) {
			continue
		}
		if n, ok := ignored[s.Key]; ok {
			s.Note = fmt.Sprintf("override %d ignored since the daemon started: it doesn't validate with the file", n)
		}
		out = append(out, s)
	}
	return out
}

// SetConcurrency overrides each key in values, for by, refused as the
// config file would be refused for the same values.
func (l *Live) SetConcurrency(ctx context.Context, by ident.Principal, values map[string]int) error {
	if len(values) == 0 {
		return fmt.Errorf("%w: nothing to set", config.ErrInvalidOverride)
	}
	return l.changeConcurrency(ctx, by, &state.ConcurrencyChange{Set: values}, nil)
}

// ResetConcurrency drops keys' overrides, for by: every one when keys is
// empty.
func (l *Live) ResetConcurrency(ctx context.Context, by ident.Principal, keys []string) error {
	for _, k := range keys {
		if !slices.Contains(config.ConcurrencyKeys, k) {
			return fmt.Errorf("%w: %s isn't a concurrency key (have: %v)", config.ErrInvalidOverride, k, config.ConcurrencyKeys)
		}
	}
	if len(keys) == 0 {
		keys = config.ConcurrencyKeys
	}
	return l.changeConcurrency(ctx, by, &state.ConcurrencyChange{Reset: keys}, nil)
}

func (l *Live) OverrideConcurrency(ctx context.Context, by ident.Principal, expected *config.Setting, value *int32) error {
	if !slices.Contains(config.ConcurrencyKeys, expected.Key) {
		return config.ErrInvalidOverride
	}
	ch := &state.ConcurrencyChange{Reset: []string{expected.Key}}
	if value != nil {
		ch = &state.ConcurrencyChange{Set: map[string]int{expected.Key: int(*value)}}
	}
	return l.changeConcurrency(ctx, by, ch, expected)
}

func (l *Live) changeConcurrency(ctx context.Context, by ident.Principal, ch *state.ConcurrencyChange, expected *config.Setting) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if expected != nil {
		for _, s := range l.Effective() {
			if s.Key == expected.Key && (s.Value != expected.Value || s.Source != expected.Source) {
				return state.ErrConflict
			}
		}
	}
	var next *config.Config
	var overrides map[string]int
	ch.Check = func(before, after map[string]int) ([]*state.NewEvent, error) {
		var err error
		if next, err = compose(l.base, after, l.def, l.switches); err != nil {
			return nil, err
		}
		overrides = after
		return audit(by, l.Current(), next, before, after)
	}
	if _, err := l.opts.Concurrency.Change(ctx, ch); err != nil {
		return err
	}
	l.concurrency, l.ignored = overrides, nil
	l.cur.Store(next)
	return nil
}

// audit is an event for each key whose limit, or override, the change
// moved: a derived max_live that follows a new max_active is one too.
func audit(by ident.Principal, prev, next *config.Config, before, after map[string]int) ([]*state.NewEvent, error) {
	sources := map[string]config.Source{}
	for _, s := range next.Effective() {
		sources[s.Key] = s.Source
	}
	var evs []*state.NewEvent
	for _, key := range config.ConcurrencyKeys {
		was, is := limit(prev, key), limit(next, key)
		ob, hadOverride := before[key]
		oa, hasOverride := after[key]
		if was == is && hadOverride == hasOverride && ob == oa {
			continue
		}
		b, err := json.Marshal(&api.ConcurrencyChangedPayload{
			By: string(state.PartyOf(by)), Key: key, Old: was, New: is, Source: string(sources[key]),
		})
		if err != nil {
			return nil, err
		}
		evs = append(evs, &state.NewEvent{Type: state.EventType(api.EventConcurrencyChanged), Payload: b})
	}
	return evs, nil
}

// limit is key's value in c.
func limit(c *config.Config, key string) int {
	cc := c.ConcurrencyLimits()
	switch key {
	case config.KeyMaxActive:
		return cc.MaxActive
	case config.KeyUrgentMaxActive:
		return cc.Urgent.MaxActive
	case config.KeyLeadsMaxActive:
		return cc.Leads.MaxActive
	case config.KeyDevsMaxActive:
		return cc.Devs.MaxActive
	case config.KeyReviewMaxActive:
		return cc.Reviewers.MaxActive
	case config.KeyMaxLive:
		return cc.MaxLive
	}
	panic("concurrency: no limit " + strconv.Quote(key))
}
