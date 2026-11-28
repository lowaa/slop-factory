package adapter_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/adapter"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
)

func TestEnvLayersTheWorkspaceOverTheHarness(t *testing.T) {
	t.Parallel()
	d := &registry.Descriptor{Name: "h", APIKeyVars: []string{"OPENAI_API_KEY"}}
	b := &adapter.Base{Environ: func() []string { return []string{"PATH=/bin", "OPENAI_API_KEY=placeholder", "MODE=user"} }}
	ws := &harness.Workspace{Env: map[string]string{"SLOP_BOT_AGENT_TOKEN": "tok", "MODE": "workspace"}}
	got := b.Env(d, ws, map[string]string{"MODE": "harness", "HARNESS_ONLY": "1"})
	assert.Equal(t, []string{"PATH=/bin", "HARNESS_ONLY=1", "MODE=workspace", "SLOP_BOT_AGENT_TOKEN=tok"}, got,
		"the workspace's settings win over the harness's, and the key stays out")

	ws.APIKeyOptIn = true
	assert.Contains(t, b.Env(d, ws, nil), "OPENAI_API_KEY=placeholder")
	assert.NotEmpty(t, (&adapter.Base{}).Env(d, &harness.Workspace{}, nil), "nil Environ is the process's own environment")
}
