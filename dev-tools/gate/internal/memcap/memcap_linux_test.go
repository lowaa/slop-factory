package memcap_test

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/dev-tools/gate/internal/memcap"
)

// The kill itself is tested in cmd/gate, through real scopes.

func put(t *testing.T, path, text string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
}

func TestAMachineThatCannotLimitRuns(t *testing.T) {
	root := t.TempDir()
	h := &memcap.Host{Root: root, SystemdRun: "false"}
	require.EqualError(t, h.Available(), "there is no cgroup v2")

	put(t, filepath.Join(root, "cgroup.controllers"), "memory\n")
	require.EqualError(t, h.Available(), "systemd can't make a scope with a memory limit: exit status 1")

	h.SystemdRun = filepath.Join(root, "systemd-run")
	put(t, h.SystemdRun, "#!/bin/sh\necho no bus >&2\necho more >&2\nexit 1\n")
	require.NoError(t, os.Chmod(h.SystemdRun, 0o700)) // #nosec G302 -- a script to run
	require.EqualError(t, h.Available(), "systemd can't make a scope with a memory limit: no bus")

	scope, err := h.Enter()
	require.NoError(t, err)
	assert.Nil(t, scope)

	put(t, h.SystemdRun, `#!/bin/sh
case "$*" in *--expand-environment*) echo "systemd-run: unrecognized option '--expand-environment=no'" >&2; exit 1 ;; esac
`)
	require.NoError(t, h.Available(), "one from before that option")
}

func TestAScopeMustBeItsOwn(t *testing.T) {
	root := t.TempDir()
	h := &memcap.Host{Root: root, Self: filepath.Join(root, "self")}
	enter := func() error {
		t.Setenv("GATE_SCOPED", strconv.Itoa(os.Getpid()))
		scope, err := h.Enter()
		assert.True(t, scope == nil || err == nil)
		return err
	}
	require.ErrorIs(t, enter(), os.ErrNotExist)
	put(t, h.Self, "1:cpu:/x\n0::/app.service\n")
	require.EqualError(t, enter(), `"/app.service" isn't a scope`)
	assert.Empty(t, os.Getenv("GATE_SCOPED"), "the command doesn't see it")
	put(t, h.Self, "0::/a.scope\n")
	require.ErrorIs(t, enter(), os.ErrNotExist, "there is no such group")
}

func TestExceededIsTheGroupsOwnLimit(t *testing.T) {
	dir := t.TempDir()
	f, err := os.Open(dir) // #nosec G304 -- the test's own directory
	require.NoError(t, err)
	g := &memcap.Group{Dir: f}
	defer func() { _ = g.Close() }()
	assert.False(t, g.Exceeded(), "a kernel that doesn't say")
	events := filepath.Join(dir, "memory.events.local")
	put(t, events, "low 0\nmax 9\noom 0\noom_kill 1\n")
	assert.False(t, g.Exceeded(), "killed, but not for this limit")
	put(t, events, "low 0\nmax 9\noom 1\noom_kill 1\n")
	assert.True(t, g.Exceeded())
}
