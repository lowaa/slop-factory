package adapter_test

import (
	"bufio"
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/adapter"
	"github.com/lowaa/slop-factory/harness/registry"
	"github.com/lowaa/slop-factory/harness/rpchost/rpchosttest"
	"github.com/lowaa/slop-factory/harness/testwait"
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

func TestToolBinaryRefusesAToolFreeWorkspace(t *testing.T) {
	t.Parallel()
	d := &registry.Descriptor{Name: "h"}
	b := &adapter.Base{Binary: "/bin/h"}
	got, err := b.ToolBinary(d, "rpc", &harness.Workspace{})
	require.NoError(t, err)
	assert.Equal(t, "/bin/h", got)
	_, err = b.ToolBinary(d, "rpc", &harness.Workspace{ToolFree: true})
	assert.ErrorIs(t, err, harness.ErrToolFree)
}

func TestMain(m *testing.M) {
	rpchosttest.ExecIfWrapper()
	os.Exit(m.Run())
}

func TestTheLauncherIsTheHostsWhenThereIsOne(t *testing.T) {
	t.Parallel()
	assert.Nil(t, (&adapter.Base{}).Launcher("a1"), "none: rpcdriver runs a child")

	host, _ := rpchosttest.Host(t, &rpchosttest.Options{})
	launch := (&adapter.Base{RPC: host}).Launcher("a1")
	ctx := testwait.Context(t, "the hosted process")
	sh, err := exec.LookPath("sh")
	require.NoError(t, err)
	p, err := launch(ctx, &harness.LaunchSpec{Path: sh, Args: []string{"-c", "echo hosted"}, Dir: t.TempDir()})
	require.NoError(t, err)
	line, err := bufio.NewReader(p.Stdout()).ReadString('\n')
	require.NoError(t, err)
	assert.Equal(t, "hosted\n", line)
	assert.Equal(t, 0, p.ExitCode())
	p.(interface{ Release() }).Release()

	p, err = launch(ctx, &harness.LaunchSpec{Path: "/nonexistent"})
	assert.Error(t, err)
	assert.Nil(t, p, "no Process holding a nil pointer")
}
