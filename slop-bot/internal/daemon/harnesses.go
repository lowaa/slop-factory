package daemon

import (
	"log/slog"
	"strings"

	"github.com/lowaa/slop-factory/go-clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/agy"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/claudecode"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/codex"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/pi"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/tuidriver"
	"github.com/lowaa/slop-factory/slop-bot/internal/version"
)

// Harnesses maps a configured harness name to its implementation.
type Harnesses map[string]harness.AIHarness

// Harness implements agents.Harnesses.
func (h Harnesses) Harness(name string) (harness.AIHarness, bool) {
	a, ok := h[name]
	return a, ok
}

// BuildKit is what every harness implementation is built with.
type BuildKit struct {
	Logger *slog.Logger
	Clock  clock.Clock
	// PreToolHook is `slop-bot hook pre-tool`, the merge guard, for the
	// harnesses whose drivers have a pre-tool hook to run it from.
	PreToolHook []string
	// TUI is the TUI drivers' kit: the daemon's tmux server and hook hub.
	// It is nil without tmux, for a builder that doesn't need it.
	TUI *tuidriver.Sessions
	// Guard is the merge guard itself, for Codex, which asks it in-process
	// through its approvals: its hooks don't run under app-server.
	Guard codex.Guard
}

// HarnessBuilder makes one harness implementation.
type HarnessBuilder struct {
	// TUI says it runs under the tui driver, and so needs BuildKit.TUI.
	TUI   bool
	Build func(*BuildKit) harness.AIHarness
}

// builders are the harness implementations this build has, by harness and
// driver.
var builders = map[[2]string]*HarnessBuilder{
	{config.ClaudeCode, claudecode.Driver}: {Build: func(k *BuildKit) harness.AIHarness {
		return &claudecode.Harness{Logger: k.Logger, Clock: k.Clock, PreToolHook: k.PreToolHook}
	}},
	{config.Codex, codex.Driver}: {Build: func(k *BuildKit) harness.AIHarness {
		return &codex.Harness{Logger: k.Logger, Clock: k.Clock, Version: version.String(), Guard: k.Guard}
	}},
	{config.Pi, pi.Driver}: {Build: func(k *BuildKit) harness.AIHarness {
		return &pi.Harness{Logger: k.Logger, Clock: k.Clock, PreToolHook: k.PreToolHook}
	}},
	{config.Agy, tuidriver.Driver}: {TUI: true, Build: func(k *BuildKit) harness.AIHarness {
		return &agy.Harness{Sessions: *k.TUI}
	}},
}

// TUIProfile is the profile of the TUI harness a session is named for, so
// `slop-bot hook tui` can answer a hook itself when the daemon can't
// (tuidriver.Profile.Offline).
func TUIProfile(session string) (*tuidriver.Profile, bool) {
	if strings.HasPrefix(session, agy.SessionPrefix) {
		return (&agy.Harness{}).Profile(), true
	}
	return nil, false
}

// Implemented reports whether this build can run the harness under the
// driver: the config accepts drivers still to come, and doctor says so.
func Implemented(name, driver string) bool {
	_, ok := builders[[2]string{name, driver}]
	return ok
}

// chosenBuilders are the builders for the configured harnesses, under their
// configured drivers, or opts' instead. A harness whose driver this build
// doesn't have yet is left out: tickets that ask for it are misconfigured.
func chosenBuilders(o *Options) map[string]*HarnessBuilder {
	if o.Harnesses != nil {
		return o.Harnesses
	}
	out := map[string]*HarnessBuilder{}
	for name, hc := range o.Config.Harnesses {
		if b, ok := builders[[2]string{name, hc.Driver}]; ok {
			out[name] = b
		}
	}
	return out
}

// buildHarnesses builds the chosen harnesses. The TUI kit, and so tmux, is
// needed only when one runs under the tui driver: without tmux a
// configured one is left out (doctor says why), and an injected one fails
// the start.
func (d *Daemon) buildHarnesses() (Harnesses, error) {
	o := d.opts
	chosen := chosenBuilders(o)
	kit := &BuildKit{Logger: o.Logger, Clock: o.Clock, PreToolHook: []string{o.CLIPath, "hook", "pre-tool"}, Guard: d.guard}
	for _, b := range chosen {
		if !b.TUI {
			continue
		}
		var err error
		if kit.TUI, err = d.tuiKit(); err != nil {
			if o.Harnesses != nil {
				return nil, err
			}
			o.Logger.Warn("daemon: no tmux, so the tui harnesses can't run", "err", err)
		}
		break
	}
	out := Harnesses{}
	for name, b := range chosen {
		if b.TUI && kit.TUI == nil {
			continue
		}
		out[name] = b.Build(kit)
	}
	return out, nil
}
