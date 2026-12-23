package liveconfig

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// ErrNotLoaded is a default override naming a configured harness this
// daemon doesn't run, so no agent could start on it.
var ErrNotLoaded = errors.New("harness isn't loaded")

// Default is the default harness in force, and where it comes from.
type Default struct {
	Name string
	// Source is config.Override for the runtime override, otherwise the
	// file's (config.FromFile or config.FromDefault).
	Source config.Source
	// File is the config file's default_harness.
	File string
	// Ignored is an override state.db holds that the file didn't
	// configure when the daemon started: the file's runs instead.
	Ignored string
}

// Default is the default harness in force.
func (l *Live) Default() *Default {
	l.mu.Lock()
	defer l.mu.Unlock()
	ignored := l.ignoredDefault
	cur := l.Current()
	return &Default{Name: cur.DefaultHarness, Source: defaultSource(cur), File: cur.FileDefaultHarness(), Ignored: ignored}
}

func defaultSource(c *config.Config) config.Source {
	for _, s := range c.Effective() {
		if s.Key == config.KeyDefaultHarness {
			return s.Source
		}
	}
	return ""
}

// SetDefault makes name the default harness, for by: tickets that leave
// their harness blank and haven't started go to it. name must be
// configured and loaded. Running agents, and tickets that named a
// harness, are untouched: their spec isn't resolved again.
func (l *Live) SetDefault(ctx context.Context, by ident.Principal, name string) error {
	if name == "" {
		return fmt.Errorf("%w: specify a name or use --reset", config.ErrUnknownHarness)
	}
	return l.changeDefault(ctx, by, name)
}

// ResetDefault drops the override, for by: the file's default_harness is
// the default again.
func (l *Live) ResetDefault(ctx context.Context, by ident.Principal) error {
	return l.changeDefault(ctx, by, "")
}

func (l *Live) changeDefault(ctx context.Context, by ident.Principal, name string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	var next *config.Config
	err := l.opts.Defaults.ChangeDefaultHarness(ctx, &state.DefaultHarnessChange{Name: name, Check: func(before string) ([]*state.NewEvent, error) {
		var err error
		if next, err = compose(l.base, l.concurrency, name, l.switches); err != nil {
			return nil, err
		}
		if name != "" && !l.loaded(name) {
			return nil, fmt.Errorf("%w: %s is configured, but this daemon can't run it (`slop-bot doctor` says why)", ErrNotLoaded, name)
		}
		prev := l.Current()
		if before == name && prev.DefaultHarness == next.DefaultHarness {
			return nil, nil
		}
		b, err := json.Marshal(&api.DefaultHarnessChangedPayload{
			By: string(state.PartyOf(by)), Old: prev.DefaultHarness, New: next.DefaultHarness, Source: string(defaultSource(next)),
		})
		if err != nil {
			return nil, err
		}
		return []*state.NewEvent{{Type: state.EventType(api.EventDefaultHarnessChanged), Payload: b}}, nil
	}})
	if err != nil {
		return err
	}
	l.def, l.ignoredDefault = name, ""
	l.cur.Store(next)
	return nil
}

// SettleDefault ignores the default override when its harness isn't
// loaded, as Load ignores one the file doesn't configure: blank tickets
// would otherwise be marked misconfigured. The daemon calls it once its
// harnesses are built, which Load comes before.
func (l *Live) SettleDefault() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.settleDefault()
}

// settleDefault is SettleDefault, with l.mu held.
func (l *Live) settleDefault() {
	if l.def == "" || l.loaded(l.def) {
		return
	}
	cfg, err := compose(l.base, l.concurrency, "", l.switches)
	if err != nil {
		// The same overrides composed with the default; without it they
		// can't fail.
		l.opts.Logger.Error("liveconfig: dropping an unloaded default harness override", "harness", l.def, "err", err)
		return
	}
	l.opts.Logger.Warn("liveconfig: ignoring the default harness override, which this daemon can't run, "+
		"running on the file's default_harness", "harness", l.def)
	l.def, l.ignoredDefault = "", l.def
	l.cur.Store(cfg)
}
