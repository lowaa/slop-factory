package codex

import (
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/adapter"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/versions"
)

// Descriptor is Codex, for the registry. Its efforts aren't listed: they
// are per model, and a bad one surfaces as Codex's own error.
var Descriptor = &registry.Descriptor{
	Name: Name,
	Drivers: []*registry.Driver{{Name: Driver, Build: func(d *registry.Deps) harness.AIHarness {
		return &Harness{Base: adapter.Base{Logger: d.Logger, Clock: d.Clock, RPC: d.RPC}, Gate: d.Gate, Version: d.ClientVersion}
	}}},
	Binary: "codex",
	Install: registry.Install{
		Linux:  "npm install -g @openai/codex",
		Darwin: "brew install --cask codex (or npm install -g @openai/codex)",
	},
	Tested:     versions.Range{Min: "0.172.0", Below: "0.173"},
	APIKeyVars: []string{"OPENAI_API_KEY", "CODEX_API_KEY"},
	// Its approvals name no tool (shellTool is what they run); these are
	// the names its hooks and older releases give the shell.
	ShellTools: []string{shellTool, "shell", "local_shell"},
	MCP:        harness.MCPSlashed,
	Briefing:   "thread/start's developerInstructions",
	Probe:      probe,
}
