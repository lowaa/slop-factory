package daemon

import (
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
	"github.com/lowaa/slop-factory/slop-bot/internal/version"

	// The harnesses this build runs, in registry.Builtin.
	_ "github.com/lowaa/slop-factory/slop-bot/internal/harness/builtin"
)

// Harnesses is the harnesses the daemon runs, by configured name. A reload
// (`slop-bot config reload`) changes the set while agents look harnesses up
// in it.
type Harnesses struct {
	mu sync.RWMutex
	m  map[string]harness.AIHarness
	// skipped says why a configured harness isn't in m.
	skipped map[string]string
}

// Harness implements agents.Harnesses.
func (h *Harnesses) Harness(name string) (harness.AIHarness, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	a, ok := h.m[name]
	return a, ok
}

// Loaded reports whether name is in the set.
func (h *Harnesses) Loaded(name string) bool {
	_, ok := h.Harness(name)
	return ok
}

// Skipped is why a configured harness isn't loaded; "" when it is, or
// isn't configured.
func (h *Harnesses) Skipped(name string) string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.skipped[name]
}

// Names are the loaded harnesses, sorted.
func (h *Harnesses) Names() []string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return slices.Sorted(maps.Keys(h.m))
}

// update replaces the named harnesses: each in built is put in place (nil
// takes it out), each in skipped is out, and why.
func (h *Harnesses) update(built map[string]harness.AIHarness, skipped map[string]string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for name, a := range built {
		delete(h.skipped, name)
		if a == nil {
			delete(h.m, name)
			continue
		}
		h.m[name] = a
	}
	for name, why := range skipped {
		delete(h.m, name)
		h.skipped[name] = why
	}
}

// Reasons a configured harness isn't loaded.
const (
	skipNoDriver = "this build has no %s driver for it"
	skipNoTmux   = "it runs under the tui driver, and tmux isn't there"
)

// driver is the registry's driver for name under hc's, or opts' instead.
// False when there is none: tickets that ask for name are misconfigured,
// and doctor says why.
func (d *Daemon) driver(name string, hc *config.HarnessConfig) (*registry.Driver, bool) {
	o := d.opts
	if o.Harnesses != nil {
		dr, ok := o.Harnesses[name]
		return dr, ok
	}
	return o.registry().Driver(name, hc.Driver)
}

func (o *Options) registry() *registry.Registry {
	if o.Registry != nil {
		return o.Registry
	}
	return registry.Builtin
}

// buildHarnesses builds the configured harnesses into the daemon's set.
// The TUI kit, and so tmux, is needed only when one runs under the tui
// driver: without tmux a configured one is left out (doctor says why), and
// an injected one fails the start.
func (d *Daemon) buildHarnesses() (*Harnesses, error) {
	d.harnesses = &Harnesses{m: map[string]harness.AIHarness{}, skipped: map[string]string{}}
	built, skipped, err := d.buildEach(d.opts.Config.Harnesses, slices.Collect(maps.Keys(d.opts.Config.Harnesses)))
	if err != nil {
		return nil, err
	}
	d.harnesses.update(built, skipped)
	return d.harnesses, nil
}

// buildEach builds names, each as hcs configures it: those that can't be
// built are in skipped, with why.
func (d *Daemon) buildEach(hcs map[string]*config.HarnessConfig, names []string) (built map[string]harness.AIHarness, skipped map[string]string, err error) {
	built, skipped = map[string]harness.AIHarness{}, map[string]string{}
	deps := &registry.Deps{Logger: d.opts.Logger, Clock: d.opts.Clock, ClientVersion: version.String(), Gate: d.guard}
	var noTUI, noRPC error
	for _, name := range names {
		hc := hcs[name]
		dr, ok := d.driver(name, hc)
		if !ok {
			skipped[name] = fmt.Sprintf(skipNoDriver, hc.Driver)
			continue
		}
		if dr.TUI {
			if deps.TUI == nil && noTUI == nil {
				deps.TUI, noTUI = d.tuiKit()
			}
			if noTUI != nil {
				if d.opts.Harnesses != nil {
					return nil, nil, noTUI
				}
				skipped[name] = skipNoTmux
				continue
			}
		} else if deps.RPC == nil && noRPC == nil {
			deps.RPC, noRPC = d.rpcHost()
		}
		// Each hook names its harness, so the hook reads the call by that
		// harness's tool names.
		own := *deps
		own.PreToolHook = []string{d.opts.CLIPath, "hook", "pre-tool", "--harness", name}
		built[name] = dr.Build(&own)
	}
	if noTUI != nil {
		d.opts.Logger.Warn("daemon: no tmux, so the tui harnesses can't run", "err", noTUI)
	}
	if noRPC != nil {
		d.opts.Logger.Warn("daemon: no tmux, so the programmatic harnesses run as the daemon's children, "+
			"and a restart interrupts them", "err", noRPC)
	}
	return built, skipped, nil
}

// Developer sessions use direct children. Worker hooks, the merge
// gate and the worker session host all assume a ticket identity.
func (d *Daemon) chatDriver(name string, hc *config.HarnessConfig) harness.AIHarness {
	dr, ok := d.driver(name, hc)
	if !ok || dr.TUI {
		return nil
	}
	return dr.Build(&registry.Deps{Logger: d.opts.Logger, Clock: d.opts.Clock, ClientVersion: version.String()})
}
