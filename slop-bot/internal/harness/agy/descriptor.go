package agy

import (
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/adapter"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/tuidriver"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/versions"
)

// Descriptor is agy, for the registry.
var Descriptor = &registry.Descriptor{
	Name: Name,
	// Profile is set in init: the profile reads tool calls through this
	// descriptor, so naming it here would make its initialisation a cycle.
	Drivers: []*registry.Driver{{Name: tuidriver.Driver, TUI: true, Build: func(d *registry.Deps) harness.AIHarness {
		return &Harness{Sessions: *d.TUI, Base: adapter.Base{Logger: d.Logger, Clock: d.Clock}}
	}}},
	// What agy's --effort takes (agy --help, 1.5.18).
	Efforts: []string{"low", "medium", "high", "xhigh", "max"},
	Binary:  "agy",
	Install: registry.Install{
		Linux:  "install the Antigravity CLI, then `agy install` to put it on PATH",
		Darwin: "install the Antigravity CLI, then `agy install` to put it on PATH",
	},
	Tested:     versions.Range{Min: "1.5.18", Below: "1.6"},
	APIKeyVars: []string{apiKeyVar, "GOOGLE_API_KEY"},
	ShellTools: []string{"run_command"},
	// Not spiked: agy's MCP tools are taken to be named as Claude Code's
	// (docs/merge_guard.md).
	MCP:           harness.MCPUnderscored,
	SessionPrefix: SessionPrefix,
	Briefing:      "AGENTS.md in the session's sidecar folder (--add-dir)",
	Probe:         probe,
}

func init() {
	Descriptor.Drivers[0].Profile = func() *tuidriver.Profile { return (&Harness{}).Profile() }
}
