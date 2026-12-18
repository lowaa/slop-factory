package claudecode

import (
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/adapter"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/versions"
)

// Descriptor is Claude Code, for the registry.
var Descriptor = &registry.Descriptor{
	Name: Name,
	Drivers: []*registry.Driver{{Name: Driver, Build: func(d *registry.Deps) harness.AIHarness {
		return &Harness{Base: adapter.Base{Logger: d.Logger, Clock: d.Clock, RPC: d.RPC}, PreToolHook: d.PreToolHook, Gate: d.Gate}
	}}},
	Efforts: []string{"low", "medium", "high", "xhigh", "max"},
	Binary:  "claude",
	Install: registry.Install{
		Linux:  "curl -fsSL https://claude.ai/install.sh | bash",
		Darwin: "curl -fsSL https://claude.ai/install.sh | bash (or brew install --cask claude-code)",
	},
	Tested:     versions.Range{Min: "2.1.332", Below: "2.2"},
	APIKeyVars: []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"},
	ShellTools: []string{"Bash"},
	MCP:        harness.MCPUnderscored,
	Briefing:   "--append-system-prompt-file",
	Probe:      probe,
}
