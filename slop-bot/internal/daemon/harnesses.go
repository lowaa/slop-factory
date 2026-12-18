package daemon

import (
	"maps"
	"slices"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"

	// The harnesses this build runs, in registry.Builtin.
	_ "github.com/lowaa/slop-factory/slop-bot/internal/harness/builtin"
)

// Harnesses maps a configured harness name to its implementation.
type Harnesses map[string]harness.AIHarness

// Harness implements agents.Harnesses.
func (h Harnesses) Harness(name string) (harness.AIHarness, bool) {
	a, ok := h[name]
	return a, ok
}

// chosenDrivers are the registry's drivers for the configured harnesses,
// under their configured drivers, or opts' instead. A harness whose driver
// this build doesn't have is left out: tickets that ask for it are
// misconfigured, and doctor says why.
func chosenDrivers(o *Options) map[string]*registry.Driver {
	if o.Harnesses != nil {
		return o.Harnesses
	}
	out := map[string]*registry.Driver{}
	for name, hc := range o.Config.Harnesses {
		if dr, ok := o.registry().Driver(name, hc.Driver); ok {
			out[name] = dr
		}
	}
	return out
}

func (o *Options) registry() *registry.Registry {
	if o.Registry != nil {
		return o.Registry
	}
	return registry.Builtin
}

// buildHarnesses builds the chosen harnesses. The TUI kit, and so tmux, is
// needed only when one runs under the tui driver: without tmux a
// configured one is left out (doctor says why), and an injected one fails
// the start. The programmatic ones run in tmux too where it is, so that
// they outlive a restart, and as the daemon's children where it isn't.
// Injected ones (tests) get the host only on a tmux server they name, so
// that no test reaches the user's own.
func (d *Daemon) buildHarnesses() (Harnesses, error) {
	o := d.opts
	chosen := chosenDrivers(o)
	deps := &registry.Deps{Logger: o.Logger, Clock: o.Clock, Gate: d.guard}
	programmatic := slices.ContainsFunc(slices.Collect(maps.Values(chosen)), func(dr *registry.Driver) bool { return !dr.TUI })
	if programmatic && (o.Harnesses == nil || o.TmuxSocket != "") {
		var err error
		if deps.RPC, err = d.rpcHost(); err != nil {
			o.Logger.Warn("daemon: no tmux, so the programmatic harnesses run as the daemon's children, "+
				"and a restart interrupts them", "err", err)
		}
	}
	for _, dr := range chosen {
		if !dr.TUI {
			continue
		}
		var err error
		if deps.TUI, err = d.tuiKit(); err != nil {
			if o.Harnesses != nil {
				return nil, err
			}
			o.Logger.Warn("daemon: no tmux, so the tui harnesses can't run", "err", err)
		}
		break
	}
	out := Harnesses{}
	for name, dr := range chosen {
		if dr.TUI && deps.TUI == nil {
			continue
		}
		// Each hook names its harness, so the hook reads the call by that
		// harness's tool names.
		own := *deps
		own.PreToolHook = []string{o.CLIPath, "hook", "pre-tool", "--harness", name}
		out[name] = dr.Build(&own)
	}
	return out, nil
}
