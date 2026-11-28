package api

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

func TestAPreToolCarriesTheCanonicalCall(t *testing.T) {
	t.Parallel()
	legacy := func(tool, command, cwd string) *harness.Call {
		return &harness.Call{Kind: harness.CallShell, Tool: "legacy:" + tool, Command: command, Cwd: cwd}
	}
	call := &harness.Call{Kind: harness.CallMCP, Server: "github", Tool: "merge_pull_request", Cwd: "/wt"}
	assert.Equal(t, call, PreToolOf(call).Call(legacy), "a hook's call reaches the daemon as it was read")

	old := &PreTool{Tool: "Bash", Command: "ls", Cwd: "/wt"}
	assert.Equal(t, &harness.Call{Kind: harness.CallShell, Tool: "legacy:Bash", Command: "ls", Cwd: "/wt"}, old.Call(legacy),
		"an older hook's, with no kind, is read by the legacy rule")
}
