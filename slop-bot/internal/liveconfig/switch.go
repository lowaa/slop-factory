package liveconfig

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// DeletionSettings is the safe deletion settings in force, each with its
// source.
func (l *Live) DeletionSettings() []config.Setting {
	var out []config.Setting
	for _, s := range l.Effective() {
		if slices.Contains(config.DeletionKeys, s.Key) {
			out = append(out, s)
		}
	}
	return out
}

// WorkflowDefault is the team workflow default for new tickets the user files, with its source.
func (l *Live) WorkflowDefault() config.Setting {
	return setting(l.Current(), config.KeyWorkflowEnabled)
}

// OverrideSwitch overrides the switch setting expected names with value,
// or puts the file's back when value is nil. Only the user may: the
// settings guard what an agent could delete and which new tickets the user
// files enter the workflow. expected is the setting as the caller saw it; a change
// since is state.ErrConflict.
func (l *Live) OverrideSwitch(ctx context.Context, by ident.Principal, expected *config.Setting, value *bool) error {
	if !by.IsUser() {
		return fmt.Errorf("%w: the switch settings are the user's", tickets.ErrUserOnly)
	}
	if !slices.Contains(config.SwitchKeys, expected.Key) {
		return fmt.Errorf("%w: %s isn't one (have: %v)", config.ErrInvalidSwitchOverride, expected.Key, config.SwitchKeys)
	}
	if l.opts.Switches == nil {
		return fmt.Errorf("%w: nowhere to keep it", config.ErrInvalidSwitchOverride)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	prev := setting(l.Current(), expected.Key)
	if prev.Value != expected.Value || prev.Source != expected.Source {
		return state.ErrConflict
	}
	var next *config.Config
	var overrides map[string]bool
	_, err := l.opts.Switches.ChangeSwitch(ctx, &state.SwitchChange{Key: expected.Key, Value: value, Check: func(before, after map[string]bool) ([]*state.NewEvent, error) {
		overrides = knownSwitches(after)
		var err error
		if next, err = compose(l.base, l.concurrency, l.def, overrides); err != nil {
			return nil, err
		}
		was, is := setting(l.Current(), expected.Key), setting(next, expected.Key)
		if was.Value == is.Value && was.Source == is.Source {
			return nil, nil
		}
		// Strings and bools always marshal.
		b, _ := json.Marshal(&api.SettingChangedPayload{
			By: string(state.PartyOf(by)), Key: expected.Key, Old: was.Value == "true", New: is.Value == "true", Source: string(is.Source),
		})
		return []*state.NewEvent{{Type: state.EventType(api.EventSettingChanged), Payload: b}}, nil
	}})
	if err != nil {
		return err
	}
	l.switches = overrides
	l.cur.Store(next)
	return nil
}

// knownSwitches is overrides without the keys this slop-bot has no setting
// for: a later one's, left in state.db, must not stop the user changing
// the settings this one has.
func knownSwitches(overrides map[string]bool) map[string]bool {
	out := maps.Clone(overrides)
	maps.DeleteFunc(out, func(key string, _ bool) bool { return !slices.Contains(config.SwitchKeys, key) })
	return out
}

// setting is key's effective setting in c; the zero setting for a key c
// doesn't have.
func setting(c *config.Config, key string) config.Setting {
	for _, s := range c.Effective() {
		if s.Key == key {
			return s
		}
	}
	return config.Setting{Key: key}
}
