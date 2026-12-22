package daemon

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/liveconfig"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// errNoReload is a daemon started without a way to read its config again.
var errNoReload = errors.New("this daemon can't reload its config")

// reload reads the config file again and applies its live keys, for by:
// harnesses, default_harness, repos, debt.enabled, doctor.require and host. The rest
// wait for a restart. It is refused, with nothing applied, while an agent uses a
// harness or repo it removes or changes.
func (d *Daemon) reload(ctx context.Context, by ident.Principal) (*config.Reload, error) {
	if d.opts.LoadConfig == nil {
		return nil, errNoReload
	}
	d.reloads.Lock()
	defer d.reloads.Unlock()
	next, err := d.opts.LoadConfig()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", config.ErrInvalidReload, err)
	}
	var plan *config.Reload
	// No agent is created meanwhile, so the agents checked are all there
	// are, and none starts on what the reload takes away.
	err = d.agents.Reconfigure(func() error {
		plan, err = d.live.Reload(ctx, by, next, func(p *config.Reload) error { return d.applyHarnesses(ctx, p) })
		return err
	})
	if err != nil {
		return nil, err
	}
	// Tickets waiting on a harness, or a repo or capability, the reload added may start.
	d.agents.Kick()
	if len(plan.Applied) > 0 {
		d.opts.Logger.Info("daemon: config reloaded", "applied", len(plan.Applied), "pending", len(plan.Pending))
	}
	return plan, nil
}

// previewReload is what a reload would do now; nothing is applied.
func (d *Daemon) previewReload() (*config.Reload, error) {
	if d.opts.LoadConfig == nil {
		return nil, errNoReload
	}
	next, err := d.opts.LoadConfig()
	if err != nil {
		return nil, err
	}
	return d.live.Current().Reload(next)
}

// applyHarnesses refuses p for what is in use, or puts its harnesses in
// place: added and changed ones built, removed ones taken out. Nothing
// changes when it refuses, or a harness fails to build.
func (d *Daemon) applyHarnesses(ctx context.Context, p *config.Reload) error {
	if err := d.refuseInUse(ctx, p); err != nil {
		return err
	}
	var build []string
	out := map[string]harness.AIHarness{}
	for _, ch := range p.Applied {
		name, ok := strings.CutPrefix(ch.Key, config.KeyHarnesses+".")
		switch {
		case !ok:
		case ch.What == config.Removed:
			out[name] = nil
		default:
			build = append(build, name)
		}
	}
	built, skipped, err := d.buildEach(p.Running.Harnesses, build)
	if err != nil {
		return err
	}
	maps.Copy(out, built)
	d.harnesses.update(out, skipped)
	return nil
}

// refuseInUse refuses a reload that removes or changes a harness a live
// agent runs on (its conversation lives there), or a repo an agent, live
// or ended, has a worktree of (cleaning it up needs the repo).
func (d *Daemon) refuseInUse(ctx context.Context, p *config.Reload) error {
	live, err := d.state.Agents.ListLive(ctx)
	if err != nil {
		return err
	}
	withWorktrees, err := d.state.Agents.WithWorktrees(ctx)
	if err != nil {
		return err
	}
	var why []string
	for _, h := range p.Gone(config.KeyHarnesses) {
		if ids := agentsWhere(live, func(a *state.Agent) bool { return a.Harness == h }); len(ids) > 0 {
			why = append(why, fmt.Sprintf("harness %s has agents that haven't ended (%s)", h, strings.Join(ids, ", ")))
		}
	}
	for _, r := range p.Gone(config.KeyRepos) {
		uses := func(a *state.Agent) bool {
			return slices.ContainsFunc(a.Worktrees, func(w state.Worktree) bool { return w.Repo == r })
		}
		if ids := agentsWhere(withWorktrees, uses); len(ids) > 0 {
			why = append(why, fmt.Sprintf("repo %s has agents' worktrees (%s)", r, strings.Join(ids, ", ")))
		}
	}
	if len(why) == 0 {
		return nil
	}
	return fmt.Errorf("%w, so nothing was applied: %s. Wait for them to end, or clean the worktrees up "+
		"(`slop-bot worktrees clean <ticket>`), then reload again", liveconfig.ErrRefused, strings.Join(why, "; "))
}

func agentsWhere(agents []*state.Agent, match func(*state.Agent) bool) []string {
	var out []string
	for _, a := range agents {
		if match(a) {
			out = append(out, string(a.ID))
		}
	}
	return out
}
