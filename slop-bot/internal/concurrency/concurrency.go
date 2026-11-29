// Package concurrency holds the concurrency limits the agent pools admit
// by: the config file's, with the user's runtime overrides (`slop-bot
// concurrency set`) over them, kept in state.db so they outlive a restart.
package concurrency

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// Store is where the overrides are kept (state.Concurrency).
type Store interface {
	Overrides(ctx context.Context) (map[string]int, error)
	Change(ctx context.Context, ch *state.ConcurrencyChange) (map[string]int, error)
}

// Options configures Load.
type Options struct {
	Config *config.Config
	Store  Store
	Logger *slog.Logger
}

// Limits is the limits in force. Reads are a memory load: the pool reads
// them at every admission, on the one goroutine every scheduling request
// waits on, so they never touch the database.
type Limits struct {
	file   *config.Config
	store  Store
	logger *slog.Logger
	// mu orders the changes, so the config held follows the order they
	// committed in.
	mu  sync.Mutex
	cur atomic.Pointer[config.Config]
	// ignored are overrides state.db holds that didn't validate with the
	// file at Load; the file's values run instead (see Load).
	ignored map[string]int
}

// Load reads the overrides and applies them over the file's limits.
//
// Overrides that no longer validate with the file (it was edited since
// they were set) are ignored, with a warning, rather than stopping the
// daemon: they stay in state.db, so `concurrency show` names them and
// `concurrency reset` can drop them, and the file's limits run meanwhile.
func Load(ctx context.Context, o *Options) (*Limits, error) {
	ov, err := o.Store.Overrides(ctx)
	if err != nil {
		return nil, err
	}
	l := &Limits{file: o.Config, store: o.Store, logger: o.Logger}
	cfg, err := o.Config.WithOverrides(ov)
	if err != nil {
		o.Logger.Warn("concurrency: ignoring the runtime overrides, running on the config file's limits", "overrides", ov, "err", err)
		cfg, l.ignored = o.Config, ov
	}
	l.cur.Store(cfg)
	return l, nil
}

// ConcurrencyLimits is the limits in force now.
func (l *Limits) ConcurrencyLimits() config.Concurrency { return l.cur.Load().ConcurrencyLimits() }

// Effective is every effective setting (config.Config.Effective), the
// overrides' sources among them.
func (l *Limits) Effective() []config.Setting { return l.cur.Load().Effective() }

// Settings is the concurrency limits in force, each with its source.
func (l *Limits) Settings() []config.Setting {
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

// Set overrides each key in values, for by, refused as the config file
// would be refused for the same values.
func (l *Limits) Set(ctx context.Context, by ident.Principal, values map[string]int) error {
	if len(values) == 0 {
		return fmt.Errorf("%w: nothing to set", config.ErrInvalidOverride)
	}
	return l.change(ctx, by, &state.ConcurrencyChange{Set: values})
}

// Reset drops keys' overrides, for by: every one when keys is empty.
func (l *Limits) Reset(ctx context.Context, by ident.Principal, keys []string) error {
	for _, k := range keys {
		if !slices.Contains(config.ConcurrencyKeys, k) {
			return fmt.Errorf("%w: %s isn't a concurrency key (have: %v)", config.ErrInvalidOverride, k, config.ConcurrencyKeys)
		}
	}
	if len(keys) == 0 {
		keys = config.ConcurrencyKeys
	}
	return l.change(ctx, by, &state.ConcurrencyChange{Reset: keys})
}

func (l *Limits) change(ctx context.Context, by ident.Principal, ch *state.ConcurrencyChange) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	var next *config.Config
	ch.Check = func(before, after map[string]int) ([]*state.NewEvent, error) {
		var err error
		if next, err = l.file.WithOverrides(after); err != nil {
			return nil, err
		}
		return audit(by, l.cur.Load(), next, before, after)
	}
	if _, err := l.store.Change(ctx, ch); err != nil {
		return err
	}
	l.cur.Store(next)
	l.ignored = nil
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
	case config.KeyMaxLive:
		return cc.MaxLive
	}
	panic("concurrency: no limit " + strconv.Quote(key))
}
