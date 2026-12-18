package pi

import (
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/adapter"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/versions"
)

// Descriptor is pi, for the registry.
var Descriptor = &registry.Descriptor{
	Name: Name,
	Drivers: []*registry.Driver{{Name: Driver, Build: func(d *registry.Deps) harness.AIHarness {
		return &Harness{Base: adapter.Base{Logger: d.Logger, Clock: d.Clock, RPC: d.RPC}, PreToolHook: d.PreToolHook}
	}}},
	// What pi's --thinking takes (pi --help, 1.4.0).
	Efforts:      []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"},
	DefaultModel: DefaultModel,
	Binary:       "pi",
	Install: registry.Install{
		Linux:  "install pi (see its own install docs) and put `pi` on PATH",
		Darwin: "install pi (see its own install docs) and put `pi` on PATH",
	},
	Tested: versions.Range{Min: "1.4.0", Below: "1.5"},
	// pi serves several providers; these are the ones the old global
	// opt-in let through to it.
	APIKeyVars: []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "OPENAI_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY"},
	ShellTools: []string{"bash"},
	// pi names MCP tools as Claude Code does (pi's docs/codemode.md).
	MCP:                 harness.MCPUnderscored,
	Briefing:            "--append-system-prompt (the briefing file's path)",
	NoPermissionPrompts: true,
	Probe:               probe,
}
