package daemon

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/liveconfig"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// defaultHarness is the default harness in force, and the user's runtime
// override of it (liveconfig.Live).
type defaultHarness interface {
	Current() *config.Config
	Default() *liveconfig.Default
	SetDefault(ctx context.Context, by ident.Principal, name string) error
	ResetDefault(ctx context.Context, by ident.Principal) error
}

// harnessRoutes show the harnesses and switch the default. A switch is
// read at the scheduler's next pass, which it is kicked into, so a ticket
// waiting on the old default's plan limit starts now.
type harnessRoutes struct {
	live      defaultHarness
	harnesses *Harnesses
	agents    interface {
		ListLive(ctx context.Context) ([]*state.Agent, error)
	}
	limits    interface{ Limits() []agents.HarnessLimit }
	scheduler interface {
		Kick()
		Reconfigure(func() error) error
	}
	// preview is what a reload would do now, applying nothing.
	preview func() (*config.Reload, error)
}

func (hr *harnessRoutes) register(s *control.Server) {
	control.Handle(s, api.HarnessesRoute, hr.list)
	control.Handle(s, api.DefaultHarnessRoute, hr.showDefault)
	control.Handle(s, api.SetDefaultHarnessRoute, hr.setDefault)
	control.Handle(s, api.ResetDefaultHarnessRoute, hr.resetDefault)
}

func (hr *harnessRoutes) list(r *control.Request, _ *api.None) (*api.Harnesses, error) {
	live, err := hr.agents.ListLive(r.Context())
	if err != nil {
		return nil, err
	}
	running := map[string]int{}
	for _, a := range live {
		running[a.Harness]++
	}
	limits := map[string][]agents.HarnessLimit{}
	for _, l := range hr.limits.Limits() {
		limits[l.Harness] = append(limits[l.Harness], l)
	}
	cfg := hr.live.Current()
	out := &api.Harnesses{Default: *apiDefault(hr.live.Default()), Harnesses: []api.Harness{}}
	hcs, file := cfg.Harnesses, map[string]string{}
	if plan, err := hr.preview(); err != nil {
		out.FileError = err.Error()
	} else {
		// What runs, and what the file adds, each as the file has it.
		hcs = maps.Clone(cfg.Harnesses)
		maps.Copy(hcs, plan.Running.Harnesses)
		for _, ch := range plan.Applied {
			if name, ok := strings.CutPrefix(ch.Key, config.KeyHarnesses+"."); ok {
				file[name] = ch.What
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(hcs)) {
		hc := cfg.Harnesses[name]
		if hc == nil {
			hc = hcs[name]
		}
		h := api.Harness{
			Name: name, Driver: hc.Driver, Model: hc.Model, APIKeyOptIn: hc.APIKeyOptIn,
			Loaded: hr.harnesses.Loaded(name), NotLoaded: hr.harnesses.Skipped(name),
			Default: name == cfg.DefaultHarness, LiveAgents: running[name], File: file[name],
		}
		for _, l := range limits[name] {
			h.Limits = append(h.Limits, apiLimit(&l))
			if l.Held && l.LapsesAt.After(h.HeldUntil) {
				h.HeldUntil = l.LapsesAt
			}
		}
		out.Harnesses = append(out.Harnesses, h)
	}
	return out, nil
}

func (hr *harnessRoutes) showDefault(*control.Request, *api.None) (*api.DefaultHarness, error) {
	return apiDefault(hr.live.Default()), nil
}

func (hr *harnessRoutes) setDefault(r *control.Request, in *api.DefaultHarnessSet) (*api.DefaultHarness, error) {
	if err := hr.scheduler.Reconfigure(func() error { return hr.live.SetDefault(r.Context(), r.By, in.Name) }); err != nil {
		return nil, err
	}
	hr.scheduler.Kick()
	return hr.showDefault(r, nil)
}

func (hr *harnessRoutes) resetDefault(r *control.Request, _ *api.None) (*api.DefaultHarness, error) {
	if err := hr.scheduler.Reconfigure(func() error { return hr.live.ResetDefault(r.Context(), r.By) }); err != nil {
		return nil, err
	}
	hr.scheduler.Kick()
	return hr.showDefault(r, nil)
}

// configRoutes reload the config file into the running daemon.
type configRoutes struct {
	reload func(ctx context.Context, by ident.Principal) (*config.Reload, error)
}

func (cr *configRoutes) register(s *control.Server) {
	control.Handle(s, api.ReloadConfigRoute, cr.reloadConfig)
}

func (cr *configRoutes) reloadConfig(r *control.Request, _ *api.None) (*api.ConfigReload, error) {
	plan, err := cr.reload(r.Context(), r.By)
	if err != nil {
		return nil, err
	}
	out := &api.ConfigReload{Applied: []string{}, Pending: []api.PendingSetting{}}
	for _, ch := range plan.Applied {
		out.Applied = append(out.Applied, liveconfig.Describe(&ch))
	}
	for _, p := range plan.Pending {
		out.Pending = append(out.Pending, api.PendingSetting{Key: p.Key, Running: p.Running, File: p.File})
	}
	return out, nil
}
