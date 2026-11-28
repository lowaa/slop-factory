package harness_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/ident"
)

func TestMCPNamings(t *testing.T) {
	t.Parallel()
	type parsed struct {
		server, tool string
		ok           bool
	}
	read := func(n harness.MCPNaming, s string) parsed {
		server, tool, ok := n(s)
		return parsed{server, tool, ok}
	}
	for in, want := range map[string]parsed{
		"mcp__github__merge_pull_request": {"github", "merge_pull_request", true},
		"MCP__github__merge_pull_request": {"github", "merge_pull_request", true},
		// A server whose own name holds "__": the tool is what follows the
		// last, as the guard's merge rule has always read it.
		"mcp__my__srv__merge_pr": {"my__srv", "merge_pr", true},
		"mcp__github":            {},
		"mcp__github__":          {},
		"mcp____tool":            {},
		"Bash":                   {},
	} {
		assert.Equal(t, want, read(harness.MCPUnderscored, in), in)
	}
	for in, want := range map[string]parsed{
		"github/merge_pull_request": {"github", "merge_pull_request", true},
		"github/":                   {},
		"/merge":                    {},
		"exec_command":              {},
	} {
		assert.Equal(t, want, read(harness.MCPSlashed, in), in)
	}
}

func TestCallerRidesTheContext(t *testing.T) {
	t.Parallel()
	by := ident.AgentPrincipal("a1", "7")
	assert.Equal(t, by, harness.CallerFrom(harness.WithCaller(context.Background(), by)))
	none := harness.CallerFrom(context.Background())
	assert.False(t, none.IsUser(), "no caller is never taken for the user, who may merge")
	assert.False(t, none.Valid())
}
