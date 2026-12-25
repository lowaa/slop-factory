package memcap_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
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

	noExec := errors.New("no exec")
	var got, env []string
	h.Exec = func(_ string, args, environ []string) error {
		got, env = args, environ
		return noExec
	}
	_, err = h.Enter()
	require.ErrorIs(t, err, noExec)
	self, err := os.Executable()
	require.NoError(t, err)
	at := slices.Index(got, "--")
	assert.NotContains(t, got, "--expand-environment=no")
	assert.Equal(t, append([]string{self}, os.Args[1:]...), got[at+1:], "itself, as it was called")
	assert.Contains(t, env, "GATE_SCOPED="+strconv.Itoa(os.Getpid()))

	put(t, h.SystemdRun, "#!/bin/sh\n")
	_, err = h.Enter()
	require.ErrorIs(t, err, noExec)
	assert.Contains(t, got[:slices.Index(got, "--")], "--expand-environment=no")
}

func TestACallerOutsideTheUsersSystemd(t *testing.T) {
	root := t.TempDir()
	put(t, filepath.Join(root, "cgroup.controllers"), "memory\n")
	var got []string
	h := &memcap.Host{
		Root: root, Self: filepath.Join(root, "self"), SystemdRun: "true", RuntimeDir: "/run/user/7",
		Exec: func(_ string, args, _ []string) error { got = args; return nil },
	}
	enter := func(cgroup, runtimeDir string) string {
		put(t, h.Self, cgroup)
		t.Setenv("XDG_RUNTIME_DIR", runtimeDir)
		_, err := h.Enter()
		require.NoError(t, err)
		return strings.Join(got, " ")
	}
	inside := enter("0::/user.slice/user@7.service/app.slice/x.scope\n", "/set")
	assert.Contains(t, inside, " --slice-inherit --expand-environment=no -- /")
	assert.NotContains(t, inside, "XDG_RUNTIME_DIR")
	h.SystemdRun = filepath.Join(root, "systemd-run")
	put(t, h.SystemdRun, `#!/bin/sh
case "$*" in *--slice-inherit*) echo "systemd-run: unrecognized option '--slice-inherit'" >&2; exit 1 ;; esac
`)
	require.NoError(t, os.Chmod(h.SystemdRun, 0o700)) // #nosec G302 -- a script to run
	assert.NotContains(t, enter("0::/user.slice/user@7.service/app.slice/x.scope\n", "/set"), "--slice-inherit", "one from before 246")
	h.SystemdRun = "true"
	outside := enter("0::/system.slice/cron.service\n", "")
	assert.NotContains(t, outside, "--slice-inherit")
	assert.True(t, strings.HasPrefix(outside, "env XDG_RUNTIME_DIR=/run/user/7 true --user"), outside)
	assert.Contains(t, outside, " -- env -u XDG_RUNTIME_DIR /")
}

func TestNothingToStartAProcessWith(t *testing.T) {
	root := t.TempDir()
	put(t, filepath.Join(root, "cgroup.controllers"), "memory\n")
	h := &memcap.Host{Root: root, Self: filepath.Join(root, "self"), SystemdRun: "true"}
	require.NoError(t, h.Available())
	t.Setenv("TMPDIR", filepath.Join(root, "gone"))
	require.ErrorContains(t, h.Available(), "a process can't be started in a control group: ")
}

func TestAGroupThatCannotBeMade(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "a.scope")
	put(t, file, "")
	_, err := (&memcap.Scope{Dir: file}).Limit(1)
	require.ErrorIs(t, err, syscall.ENOTDIR)

	h := &memcap.Host{Root: root, Self: filepath.Join(root, "self")}
	for cgroup, want := range map[string]string{
		"0::/a.scope\n":  "not a directory",
		"1:cpu:/a.scope": `"" isn't a scope`, // version 1 alone
	} {
		put(t, h.Self, cgroup)
		t.Setenv("GATE_SCOPED", strconv.Itoa(os.Getpid()))
		_, err = h.Enter()
		require.ErrorContains(t, err, want)
	}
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

// The files the kernel would make are there already.
func TestTheRunGetsAPartOfTheScopeWithTheLimit(t *testing.T) {
	root := t.TempDir()
	h := &memcap.Host{Root: root, Self: filepath.Join(root, "self")}
	put(t, h.Self, "0::/user/a.scope\n")
	scopeDir := filepath.Join(root, "user/a.scope")
	for _, name := range []string{"cgroup.subtree_control", "gate/cgroup.procs", "run/memory.max", "run/memory.oom.group"} {
		put(t, filepath.Join(scopeDir, name), "")
	}
	pid := strconv.Itoa(os.Getpid())
	t.Setenv("GATE_SCOPED", pid)
	scope, err := h.Enter()
	require.NoError(t, err)
	g, err := scope.Limit(1.5)
	require.NoError(t, err, "a kernel without swap accounting will do")
	require.NoError(t, g.Close())
	put(t, filepath.Join(scopeDir, "run/memory.swap.max"), "")
	g, err = scope.Limit(1.5)
	require.NoError(t, err)
	require.NoError(t, g.Close())

	for name, want := range map[string]string{
		"gate/cgroup.procs": pid, "cgroup.subtree_control": "+memory",
		"run/memory.max": "1610612736", "run/memory.swap.max": "0", "run/memory.oom.group": "1",
	} {
		got, err := os.ReadFile(filepath.Join(scopeDir, name)) // #nosec G304 -- the test's own directory
		require.NoError(t, err)
		assert.Equal(t, want, string(got), name)
	}
	require.NoError(t, os.Remove(filepath.Join(scopeDir, "run/memory.max")))
	_, err = scope.Limit(1.5)
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestExceededIsTheGroupsOwnLimit(t *testing.T) {
	dir := t.TempDir()
	f, err := os.Open(dir) // #nosec G304 -- the test's own directory
	require.NoError(t, err)
	g := &memcap.Group{Dir: f}
	defer func() { _ = g.Close() }()
	assert.False(t, g.Exceeded(), "a kernel that doesn't say")
	events := filepath.Join(dir, "memory.events.local")
	put(t, events, "low 0\n")
	assert.False(t, g.Exceeded(), "nor one that says something else")
	put(t, events, "low 0\nmax 9\noom 0\noom_kill 1\n")
	assert.False(t, g.Exceeded(), "killed, but not for this limit")
	put(t, events, "low 0\nmax 9\noom 1\noom_kill 1\n")
	assert.True(t, g.Exceeded())
}
