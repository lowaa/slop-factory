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

// ErrRefused is a reload refused for what runs: nothing of it is applied.
var ErrRefused = errors.New("config reload refused")

// EventLog records a reload (state.Events).
type EventLog interface {
	Append(ctx context.Context, n *state.NewEvent) (int64, error)
}

// Reload applies next's live keys (config.Config.Reload) over the config
// in force, for by; the keys that wait for a restart are left as they run,
// and listed in the result.
//
// apply is the daemon's part, given the plan before anything changes here:
// it refuses the reload (with ErrRefused) for what is using a harness or
// repo the plan drops, or puts the plan's harnesses in place. It runs under
// the lock that orders every change here, so no override lands between
// what it checks and what is applied.
func (l *Live) Reload(ctx context.Context, by ident.Principal, next *config.Config, apply func(*config.Reload) error) (*config.Reload, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	plan, err := l.base.Reload(next)
	if err != nil {
		return nil, err
	}
	if _, ok := plan.Running.Harnesses[l.def]; l.def != "" && !ok {
		return nil, fmt.Errorf("%w: the default harness override is %s, which the file no longer configures: "+
			"switch it (`slop-bot harness default <name>`) or reset it first", ErrRefused, l.def)
	}
	cfg, err := compose(plan.Running, l.concurrency, l.def, l.switches)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", config.ErrInvalidReload, err)
	}
	if err := apply(plan); err != nil {
		return nil, err
	}
	l.base = plan.Running
	l.cur.Store(cfg)
	// A changed harness that no longer builds leaves an override on it
	// ignored.
	l.settleDefault()
	l.record(ctx, by, plan)
	return plan, nil
}

// record logs the reload. It has been applied by now, so a failure to log
// it is only warned about.
func (l *Live) record(ctx context.Context, by ident.Principal, plan *config.Reload) {
	p := &api.ConfigReloadedPayload{By: string(state.PartyOf(by)), Applied: []string{}}
	for _, ch := range plan.Applied {
		p.Applied = append(p.Applied, Describe(&ch))
	}
	for _, pd := range plan.Pending {
		p.Pending = append(p.Pending, pd.Key)
	}
	b, err := json.Marshal(p)
	if err == nil {
		_, err = l.opts.Events.Append(ctx, &state.NewEvent{Type: state.EventType(api.EventConfigReloaded), Payload: b})
	}
	if err != nil {
		l.opts.Logger.Warn("liveconfig: recording a reload", "err", err)
	}
}

// Describe is ch as one line: "harnesses.codex added", "default_harness
// claude-code → codex".
func Describe(ch *config.Change) string {
	if ch.Old != "" || ch.New != "" {
		return fmt.Sprintf("%s %s → %s", ch.Key, ch.Old, ch.New)
	}
	return ch.Key + " " + ch.What
}
