// Package liveconfig holds the config the daemon runs on: the config
// file's, with the user's runtime overrides over it (`slop-bot concurrency
// set`, `slop-bot harness default`), kept in state.db so they outlive a
// restart, and the live keys of the file reloaded into it (`slop-bot
// config reload`).
package liveconfig

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// ConcurrencyStore is where the concurrency overrides are kept
// (state.Concurrency).
type ConcurrencyStore interface {
	Overrides(ctx context.Context) (map[string]int, error)
	Change(ctx context.Context, ch *state.ConcurrencyChange) (map[string]int, error)
}

// DefaultStore is where the default harness override is kept
// (state.Settings).
type DefaultStore interface {
	DefaultHarness(ctx context.Context) (string, error)
	ChangeDefaultHarness(ctx context.Context, ch *state.DefaultHarnessChange) error
}

// SwitchStore is where the overrides of the config's switches, the safe
// deletion settings, are kept (state.Settings).
type SwitchStore interface {
	SwitchOverrides(ctx context.Context) (map[string]bool, error)
	ChangeSwitch(ctx context.Context, ch *state.SwitchChange) (map[string]bool, error)
}

// Options configures Load.
type Options struct {
	// Config is the file's, as the daemon started on it.
	Config      *config.Config
	Concurrency ConcurrencyStore
	Defaults    DefaultStore
	// Switches is nil where nothing overrides them.
	Switches SwitchStore
	// Events records reloads.
	Events EventLog
	// Loaded reports whether this daemon runs a harness: a default must
	// name one that can start agents. Nil takes every configured harness
	// as loaded.
	Loaded func(name string) bool
	Logger *slog.Logger
}

// Live is the config in force. Reads are a memory load: the pools read the
// limits at every admission, on the one goroutine every scheduling request
// waits on, so they never touch the database.
type Live struct {
	opts *Options
	// mu orders the changes, so the config held follows the order they
	// committed in, and guards the fields below.
	mu sync.Mutex
	// base is the file's config as it runs: the one the daemon started on,
	// with the live keys of every reload since.
	base *config.Config
	// concurrency and def are the overrides in force over base.
	concurrency map[string]int
	def         string
	switches    map[string]bool
	// ignored are concurrency overrides state.db holds that didn't
	// validate with the file at Load, and ignoredDefault the default
	// override likewise: the file's values run instead (see Load).
	ignored        map[string]int
	ignoredDefault string
	cur            atomic.Pointer[config.Config]
}

// Load reads the overrides and applies them over the file's config.
//
// Overrides that no longer validate with the file (it was edited since
// they were set) are ignored, with a warning, rather than stopping the
// daemon: they stay in state.db, so `concurrency show` and `harness
// default` name them, and a reset drops them; the file's values run
// meanwhile.
func Load(ctx context.Context, o *Options) (*Live, error) {
	ov, err := o.Concurrency.Overrides(ctx)
	if err != nil {
		return nil, err
	}
	def, err := o.Defaults.DefaultHarness(ctx)
	if err != nil {
		return nil, err
	}
	var switches map[string]bool
	if o.Switches != nil {
		if switches, err = o.Switches.SwitchOverrides(ctx); err != nil {
			return nil, err
		}
	}
	l := &Live{opts: o, base: o.Config, concurrency: ov, def: def, switches: switches}
	if _, err := o.Config.WithDeletionOverrides(switches); err != nil {
		// Only OverrideSwitch writes them, and it validates the key: this is
		// a state.db from a later slop-bot.
		o.Logger.Warn("liveconfig: ignoring the setting overrides, running on the config file's", "overrides", switches, "err", err)
		l.switches = nil
	}
	if _, err := o.Config.WithOverrides(ov); err != nil {
		o.Logger.Warn("liveconfig: ignoring the concurrency overrides, running on the config file's limits", "overrides", ov, "err", err)
		l.concurrency, l.ignored = nil, ov
	}
	if _, ok := o.Config.Harnesses[def]; def != "" && !ok {
		o.Logger.Warn("liveconfig: ignoring the default harness override, which the config file no longer configures, "+
			"running on the file's default_harness", "harness", def)
		l.def, l.ignoredDefault = "", def
	}
	cfg, err := compose(l.base, l.concurrency, l.def, l.switches)
	if err != nil {
		return nil, err
	}
	l.cur.Store(cfg)
	return l, nil
}

// compose is base with the overrides over it.
func compose(base *config.Config, concurrency map[string]int, def string, switches map[string]bool) (*config.Config, error) {
	cfg, err := base.WithOverrides(concurrency)
	if err == nil && def != "" {
		cfg, err = cfg.WithDefaultHarness(def)
	}
	if err != nil || len(switches) == 0 {
		return cfg, err
	}
	return cfg.WithDeletionOverrides(switches)
}

// Current is the config in force now.
func (l *Live) Current() *config.Config { return l.cur.Load() }

// Repo looks a repo up in the config in force (worktree.Repos).
func (l *Live) Repo(name string) (*config.Repo, bool) { return l.Current().Repo(name) }

// ConcurrencyLimits is the limits in force now.
func (l *Live) ConcurrencyLimits() config.Concurrency { return l.Current().ConcurrencyLimits() }

// Effective is every effective setting (config.Config.Effective), the
// overrides' sources among them.
func (l *Live) Effective() []config.Setting { return l.Current().Effective() }

// loaded reports whether name can start agents.
func (l *Live) loaded(name string) bool {
	return l.opts.Loaded == nil || l.opts.Loaded(name)
}
