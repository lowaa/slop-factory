package main

import (
	"errors"
	"io"
	"os"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/dev-tools/gate/internal/memcap"
)

// fakeLimits is a machine that says it can limit runs, or why not.
type fakeLimits struct {
	unavailable, enter error
	scope              *memcap.Scope
}

func (f *fakeLimits) Available() error              { return f.unavailable }
func (f *fakeLimits) Enter() (*memcap.Scope, error) { return f.scope, f.enter }

// hoard keeps 200 MB, says so, and runs until its input ends.
const hoard = `x=$(head -c 200000000 /dev/zero | tr '\0' x); echo on; read y || :`

// limited is a bench whose runs may have 100 MB, on a machine that can hold
// them to it.
func limited(t *testing.T) *bench {
	t.Helper()
	if err := memcap.System().Available(); err != nil {
		// Where nobody would see that they were skipped.
		require.Empty(t, os.Getenv("CI"), "%v", err)
		t.Skipf("runs can't be limited here: %v", err)
	}
	b := newBench(t)
	b.env["GATE_MEM_LIMIT_MIN_GB"] = "0.1"
	return b
}

func TestARunPastItsLimitIsKilledAlone(t *testing.T) {
	t.Parallel()
	b := limited(t)
	beside := b.job("--mem", "0.01")
	beside.started()

	// The shell that would go on after the kill goes with the rest.
	runaway := b.start("--mem", "0.01", "bash", "-c", "("+hoard+"); echo survived")
	// Without a limit it ends too, and the test fails rather than hangs.
	require.NoError(t, runaway.in.Close())
	errs, err := io.ReadAll(runaway.errs)
	require.NoError(t, err)
	out, err := io.ReadAll(runaway.out)
	require.NoError(t, err)
	assert.Equal(t, 137, runaway.exit())
	assert.Contains(t, string(errs), "gate: stopped for memory: it reached its limit of 0.1 GB, having reserved 0.01 GB.")
	assert.Empty(t, string(out))
	assert.Len(t, b.entries(), 1, "its share is free")

	assert.Zero(t, beside.finish())
	runs := b.runs()
	require.Len(t, runs, 2)
	assert.Equal(t, []int{137, 0}, []int{runs[0].Exit, runs[1].Exit})
}

func TestTheLimitGrowsWithTheReservation(t *testing.T) {
	t.Parallel()
	b := limited(t)
	g := b.start("--mem", "0.2", "bash", "-c", hoard)
	g.started()
	assert.Zero(t, g.finish())
}

func TestTheLimitCanBeTurnedOff(t *testing.T) {
	t.Parallel()
	b := limited(t)
	b.env["GATE_MEM_LIMIT_FACTOR"] = "0"
	g := b.start("--mem", "0.01", "bash", "-c", hoard)
	g.started()
	assert.Zero(t, g.finish())
}

func TestARunWithinItsLimitIsAsWithoutOne(t *testing.T) {
	t.Parallel()
	b := limited(t)
	for script, want := range map[string]int{
		"exit 7":     7,
		"kill -9 $$": 137, // by itself, not for memory
	} {
		g := b.start("sh", "-c", script)
		errs, err := io.ReadAll(g.errs)
		require.NoError(t, err)
		assert.Equal(t, want, g.exit(), script)
		assert.Empty(t, string(errs), script)
	}
	g := b.start("sh", "-c", `echo on; [ -z "$GATE_SCOPED" ] || echo leaked; sleep 300 & wait`)
	g.started()
	require.NoError(t, g.cmd.Process.Signal(syscall.SIGTERM), "gate still has the pid it was started with")
	rest, err := io.ReadAll(g.out)
	require.NoError(t, err)
	assert.Empty(t, string(rest))
	assert.Equal(t, 143, g.exit())
}

// As cron and services start it.
func TestTheLimitNeedsNoLoginEnvironment(t *testing.T) {
	t.Parallel()
	b := limited(t)
	b.env["XDG_RUNTIME_DIR"], b.env["DBUS_SESSION_BUS_ADDRESS"] = "", ""
	g := b.start("--mem", "0.01", "bash", "-c", hoard)
	require.NoError(t, g.in.Close())
	assert.Equal(t, 137, g.exit())
	g = b.start("sh", "-c", `echo "on${XDG_RUNTIME_DIR}"`)
	g.started()
	assert.Zero(t, g.exit())
}

func TestWithoutLimitsARunIsAsBefore(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.limits.unavailable = errors.New("there is no cgroup v2")
	code, _, errs := b.run("sh", "-c", "exit 7")
	assert.Equal(t, 7, code)
	assert.Empty(t, errs)
	_, out, _ := b.run("--status")
	assert.Contains(t, out, "\nno memory limit on runs: there is no cgroup v2\n")
	_, out, _ = b.run("--status", "-o", "json")
	assert.Contains(t, out, `"reason": "there is no cgroup v2"`)

	b.limits.unavailable = nil
	b.env["GATE_MEM_LIMIT_FACTOR"] = "0"
	_, out, _ = b.run("--status")
	assert.Contains(t, out, "\nno memory limit on runs: mem_limit_factor is 0\n")
}

func TestALimitThatCannotBeSetIsAWarning(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.limits.enter = errors.New("no scope")
	code, _, errs := b.run("sh", "-c", "exit 7")
	assert.Equal(t, 7, code)
	assert.Equal(t, "gate: this run has no memory limit: no scope\n", errs)

	b.limits = &fakeLimits{scope: &memcap.Scope{Dir: b.dir + "/gone"}}
	code, _, errs = b.run("sh", "-c", "exit 7")
	assert.Equal(t, 7, code)
	assert.Contains(t, errs, "gate: this run has no memory limit: ")
}

func TestNoSystemdRunIsNoLimit(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.env["XDG_RUNTIME_DIR"], b.env["DBUS_SESSION_BUS_ADDRESS"] = b.dir, "unix:path="+b.dir+"/none"
	b.env["GATE_MEM_LIMIT_MIN_GB"] = "0.1"
	g := b.start("--mem", "0.01", "bash", "-c", hoard)
	g.started()
	assert.Zero(t, g.finish())
	status := b.start("--status")
	out, err := io.ReadAll(status.out)
	require.NoError(t, err)
	assert.Contains(t, string(out), "no memory limit on runs: ")
}
