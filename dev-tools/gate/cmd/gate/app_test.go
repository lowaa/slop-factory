package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/dev-tools/gate/internal/ledger"
	"github.com/lowaa/slop-factory/dev-tools/gate/internal/memcap"
	"github.com/lowaa/slop-factory/dev-tools/gate/internal/proc"
	"github.com/lowaa/slop-factory/dev-tools/gate/internal/queue"
	"github.com/lowaa/slop-factory/dev-tools/gate/internal/runlog"
	"github.com/lowaa/slop-factory/dev-tools/gate/internal/settings"
)

const (
	// asGate makes the test binary be gate, for tests that need a process.
	asGate = "GATE_TEST_AS_GATE"
	// asMeter makes it be stress_test.go's job.
	asMeter = "GATE_TEST_AS_METER"
	// long is a limit no test reaches.
	long = 20 * time.Second
	poll = 50 * time.Millisecond
)

func TestMain(m *testing.M) {
	switch {
	case os.Getenv(asMeter) != "":
		os.Exit(meter(os.Args[1:]))
	case os.Getenv(asGate) != "":
		home, _ := os.UserHomeDir()
		app := &App{
			Poll: poll, In: os.Stdin, Out: os.Stdout, Err: os.Stderr,
			Machine: &settings.Machine{Getenv: os.Getenv, Home: home, CPUs: 1, MemGB: 1},
			Limits:  memcap.System(),
		}
		os.Exit(app.Run(os.Args[1:]))
	}
	// The tests may themselves run under a gate, on an urgent ticket.
	for _, name := range []string{heldEnv, heldNameEnv, heldLightEnv, heldHeavyEnv, "GATE_URGENT", "GATE_CONFIG"} {
		_ = os.Unsetenv(name)
	}
	os.Exit(m.Run())
}

// bench is a machine of 10 cores and 20 GB with an empty ledger.
type bench struct {
	t   *testing.T
	dir string
	env map[string]string
	// limits is what a gate in this process has: a real one would start the
	// test binary again.
	limits *fakeLimits
}

func newBench(t *testing.T) *bench {
	t.Helper()
	dir := t.TempDir()
	return &bench{t: t, dir: dir, limits: &fakeLimits{}, env: map[string]string{
		"HOME": dir, "GATE_DIR": dir, "GATE_LOG": filepath.Join(dir, "log"), "GATE_CPUS": "10", "GATE_MEM_GB": "20",
	}}
}

// run is a gate in this process, to its end.
func (b *bench) run(args ...string) (code int, out, errs string) {
	b.t.Helper()
	files := make([]*os.File, 2)
	for i := range files {
		f, err := os.CreateTemp(b.dir, "out")
		require.NoError(b.t, err)
		defer func() { _ = f.Close() }()
		files[i] = f
	}
	app := &App{
		Poll: poll, Out: files[0], Err: files[1],
		Machine: &settings.Machine{Getenv: func(k string) string { return b.env[k] }, Home: b.dir, CPUs: 1, MemGB: 1},
		Limits:  b.limits,
	}
	code = app.Run(args)
	text := make([]string, 2)
	for i, f := range files {
		data, err := os.ReadFile(f.Name())
		require.NoError(b.t, err)
		text[i] = string(data)
	}
	return code, text[0], text[1]
}

// gated is a gate in a process of its own.
type gated struct {
	t    *testing.T
	cmd  *exec.Cmd
	in   io.WriteCloser // closing it ends a job
	out  *bufio.Reader
	errs *bufio.Reader
}

// job is a gate whose command says "on" and then runs until its input ends.
func (b *bench) job(args ...string) *gated {
	return b.start(append(args, "sh", "-c", "echo on; read x || :")...)
}

func (b *bench) start(args ...string) *gated {
	b.t.Helper()
	self, err := os.Executable()
	require.NoError(b.t, err)
	return b.startAs(self, args...)
}

func (b *bench) startAs(gate string, args ...string) *gated {
	b.t.Helper()
	cmd := exec.Command(gate, args...) // #nosec G204 -- the test binary, or the script under test
	// The race detector would hold each process for a second as it exits.
	cmd.Env = append(os.Environ(), asGate+"=1", "GORACE=atexit_sleep_ms=0")
	for k, v := range b.env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	in, err := cmd.StdinPipe()
	require.NoError(b.t, err)
	out, err := cmd.StdoutPipe()
	require.NoError(b.t, err)
	errs, err := cmd.StderrPipe()
	require.NoError(b.t, err)
	require.NoError(b.t, cmd.Start())
	// A test that hangs ends here, saying which wait it was.
	late := time.AfterFunc(long, func() { _ = cmd.Process.Kill() })
	b.t.Cleanup(func() {
		late.Stop()
		_ = in.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return &gated{t: b.t, cmd: cmd, in: in, out: bufio.NewReader(out), errs: bufio.NewReader(errs)}
}

// started returns once the command runs.
func (g *gated) started() {
	g.t.Helper()
	line, err := g.out.ReadString('\n')
	require.NoError(g.t, err, "it starts")
	require.Equal(g.t, "on\n", line)
}

// refused returns once it has looked, and may not start yet.
func (g *gated) refused() string {
	g.t.Helper()
	line, err := g.errs.ReadString('\n')
	require.NoError(g.t, err, "it says it waits")
	require.Contains(g.t, line, "gate: waiting for ")
	return line
}

// finish lets the command end, and is gate's exit code.
func (g *gated) finish() int {
	g.t.Helper()
	require.NoError(g.t, g.in.Close())
	return g.exit()
}

func (g *gated) exit() int {
	g.t.Helper()
	_, err := io.Copy(io.Discard, g.out)
	require.NoError(g.t, err)
	_ = g.cmd.Wait() // the exit code says it
	return g.cmd.ProcessState.ExitCode()
}

func (b *bench) runs() []*runlog.Run {
	b.t.Helper()
	runs, err := (&runlog.Log{Path: b.env["GATE_LOG"]}).Runs()
	require.NoError(b.t, err)
	return runs
}

func (b *bench) entries() []*queue.Entry {
	b.t.Helper()
	l, err := ledger.Open(b.dir)
	require.NoError(b.t, err)
	entries, err := l.Entries()
	require.NoError(b.t, err)
	return entries
}

// reserved runs a command, and is what it reserved.
func (b *bench) reserved(args ...string) queue.Need {
	b.t.Helper()
	code, _, errs := b.run(args...)
	require.Zero(b.t, code, errs)
	last := b.runs()[len(b.runs())-1]
	return queue.Need{CPUs: last.CPUs, MemGB: last.MemGB}
}

// ran adds an earlier run of `true` here to the log.
func (b *bench) ran(change func(*runlog.Run)) {
	b.t.Helper()
	dir, err := here()
	require.NoError(b.t, err)
	r := &runlog.Run{Dir: dir, Command: "true", Ran: 10, CPU: 62, PeakGB: 4.1, At: time.Now().UTC().Format(time.RFC3339)}
	change(r)
	require.NoError(b.t, (&runlog.Log{Path: b.env["GATE_LOG"]}).Append(r))
}

func TestARunTakesItsTurn(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	a := b.job("--cpus", "6")
	a.started()
	waiting := b.job("--cpus", "5")
	assert.Regexp(t, `^gate: waiting for 5 cores, 4 GB. Running: pid \d+ in .*: sh -c echo on; read x \|\| : \(6 cores, 4 GB\)\n$`, waiting.refused())
	small := b.job("--cpus", "4")
	small.started()
	assert.Zero(t, small.finish())
	assert.Zero(t, a.finish())
	waiting.started()
	assert.Zero(t, waiting.finish())
	assert.Empty(t, b.entries())
	assert.Len(t, b.runs(), 3)
}

func TestOneRunAtATimeHoldsAName(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	a := b.job("--cpus", "2", "--hold", "gpu")
	a.started()
	waiting := b.job("--cpus", "2", "--hold", "gpu")
	assert.Regexp(t, `^gate: waiting for 2 cores, 4 GB, gpu\. Running: .* \(2 cores, 4 GB, holds gpu\)\n$`, waiting.refused())
	// The waiting one reserves nothing: all that a leaves is free.
	other := b.job("--cpus", "8", "--hold", "another thing")
	other.started()
	assert.Zero(t, other.finish())
	assert.Zero(t, a.finish())
	waiting.started()
	assert.Zero(t, waiting.finish())
}

func TestALightAndAHeavyRunShareAName(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	render := b.job("--cpus", "1", "--hold", "gpu", "--share", "heavy")
	render.started()
	test := b.job("--cpus", "1", "--hold", "gpu", "--share", "light")
	test.started()
	timing := b.job("--cpus", "1", "--hold", "gpu")
	assert.Regexp(t, `^gate: waiting for 1 cores, 4 GB, gpu\. Running: .*, holds gpu \(heavy\)\); .*, holds gpu \(light\)\)\n$`, timing.refused())
	next := b.job("--cpus", "1", "--hold", "gpu", "--share", "light")
	assert.Contains(t, next.refused(), "gate: waiting for 1 cores, 4 GB, gpu (light). ")

	_, out, _ := b.run("--status")
	assert.Regexp(t, `
  running 0m  1 cores, 4 GB, holds gpu \(heavy\)  pid .*
  running 0m  1 cores, 4 GB, holds gpu \(light\)  pid .*
  waiting 0m  1 cores, 4 GB, wants gpu  pid .*
  waiting 0m  1 cores, 4 GB, wants gpu \(light\)  pid .*
$`, out)
	_, out, _ = b.run("--status", "-o", "json")
	var got struct{ Runs []map[string]any }
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	require.Len(t, got.Runs, 4)
	for i, want := range []any{"heavy", "light", nil, "light"} {
		assert.Equal(t, []any{"gpu", want}, []any{got.Runs[i]["hold"], got.Runs[i]["share"]})
	}

	assert.Zero(t, test.finish())
	assert.Zero(t, render.finish())
	timing.started()
	assert.Zero(t, timing.finish())
	next.started()
	assert.Zero(t, next.finish())
	var logged []string
	for _, r := range b.runs() {
		logged = append(logged, named(r.Hold, r.Share))
	}
	assert.Equal(t, []string{"gpu (light)", "gpu (heavy)", "gpu", "gpu (light)"}, logged)
}

func TestAKilledGateFreesItsName(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	a := b.job("--cpus", "1", "--hold", "gpu")
	a.started()
	next := b.job("--cpus", "1", "--hold", "gpu")
	next.refused()
	require.NoError(t, a.cmd.Process.Kill())
	next.started()
	assert.Zero(t, next.finish())
}

func TestUrgentFromTheFlagOrTheEnvironment(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	a := b.job("--all")
	a.started()
	normal := b.job("--all")
	normal.refused()
	flagged := b.job("--all", "--urgent")
	flagged.refused()
	b.env["GATE_URGENT"] = "1"
	told := b.job("--all")
	told.refused()
	untold := b.job("--all", "--urgent=false")
	untold.refused()
	for _, next := range []*gated{a, flagged, told, normal} {
		if next != a {
			next.started()
		}
		assert.Zero(t, next.finish())
	}
	untold.started()
	assert.Zero(t, untold.finish())
}

func TestAKilledGateFreesItsShareAndEndsItsCommand(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	a := b.job("--all")
	a.started()
	require.NoError(t, a.cmd.Process.Kill())
	next := b.job("--all")
	next.started()
	if parentDeathSignals {
		_, err := io.Copy(io.Discard, a.out)
		require.NoError(t, err, "its command ends, and with it the output")
	}
	assert.Zero(t, next.finish())
}

func TestStoppingGateStopsTheTree(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	g := b.start("sh", "-c", "sleep 300 & echo on; wait")
	g.started()
	require.NoError(t, g.cmd.Process.Signal(syscall.SIGTERM))
	assert.Equal(t, 143, g.exit(), "and exit reads the output to its end: nothing has it open")
	assert.Equal(t, 143, b.runs()[0].Exit)
	assert.Empty(t, b.entries())
}

func TestStoppingAWaitingGateLeavesTheLine(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	a := b.job("--all")
	a.started()
	waiting := b.job()
	waiting.refused()
	require.NoError(t, waiting.cmd.Process.Signal(syscall.SIGINT))
	assert.Equal(t, 130, waiting.exit())
	assert.Len(t, b.entries(), 1)
	assert.Zero(t, a.finish())
	assert.Len(t, b.runs(), 1, "it never ran")
}

func TestAnIgnoredHangupStaysIgnored(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	self, err := os.Executable()
	require.NoError(t, err)
	g := b.startAs("sh", "-c", `trap '' HUP; exec "$@"`, "sh", self, "sh", "-c", "echo on; read x || :")
	g.started()
	require.NoError(t, g.cmd.Process.Signal(syscall.SIGHUP))
	assert.Zero(t, g.finish())
}

func TestANestedGateRunsStraightThrough(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	self, err := os.Executable()
	require.NoError(t, err)
	g := b.start("--all", self, "--all", "sh", "-c", "exit 3")
	assert.Equal(t, 3, g.exit())
	assert.Len(t, b.runs(), 1)

	b.env[heldEnv] = "1"
	code, _, errs := b.run("no-such-command")
	assert.Equal(t, proc.NotStarted, code)
	assert.Contains(t, errs, "no-such-command")
}

func TestANestedGateHasOnlyTheNameItIsIn(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	self, err := os.Executable()
	require.NoError(t, err)
	inner := []string{self, "--hold", "gpu", "sh", "-c", "exit 3"}
	assert.Equal(t, 3, b.start(append([]string{"--hold", "gpu"}, inner...)...).exit())

	for _, outer := range [][]string{{"--all"}, {"--hold", "port"}} {
		g := b.start(append(outer, inner...)...)
		errs, err := io.ReadAll(g.errs)
		require.NoError(t, err)
		assert.Contains(t, string(errs), "gate: the gate this runs in doesn't hold gpu: give --hold gpu to that one")
		assert.Equal(t, exitUsage, g.exit())
	}
}

func TestANestedGateSharesOnlyAsTheOneItIsIn(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	self, err := os.Executable()
	require.NoError(t, err)
	alone, light, heavy := []string{"--hold", "gpu"}, []string{"--hold", "gpu", "--share", "light"}, []string{"--hold", "gpu", "--share", "heavy"}
	for _, c := range []struct {
		outer, inner []string
		runs         bool
	}{
		{alone, light, true}, {alone, heavy, true}, {light, light, true}, {heavy, heavy, true},
		{light, alone, false}, {heavy, alone, false}, {light, heavy, false}, {heavy, light, false},
	} {
		g := b.start(slices.Concat(c.outer, []string{self}, c.inner, []string{"sh", "-c", "exit 3"})...)
		errs, err := io.ReadAll(g.errs)
		require.NoError(t, err)
		if c.runs {
			assert.Equal(t, 3, g.exit(), "%v in %v: %s", c.inner, c.outer, errs)
			continue
		}
		assert.Contains(t, string(errs), "gate: the gate this runs in shares gpu in another way", "%v in %v", c.inner, c.outer)
		assert.Equal(t, exitUsage, g.exit())
	}
}

func TestExitCodes(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	code, _, _ := b.run("sh", "-c", "exit 7")
	assert.Equal(t, 7, code)
	code, _, errs := b.run("--timeout", "0.001", "sleep", "300")
	assert.Equal(t, 124, code)
	assert.Contains(t, errs, "gate: stopped after 0.001 min: sleep 300")
	assert.True(t, b.runs()[1].TimedOut)
	code, _, errs = b.run("no-such-command")
	assert.Equal(t, 127, code)
	assert.Contains(t, errs, "no-such-command")
	assert.Len(t, b.runs(), 2, "it didn't wait to find that out")
}

func TestUsage(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	code, _, errs := b.run("--help")
	assert.Zero(t, code)
	assert.Contains(t, errs, "usage: gate ")
	assert.Contains(t, errs, "-expect")
	for want, args := range map[string][]string{
		"no command":                 {"--cpus", "2"},
		"--cpus must be more than 0": {"--cpus", "0", "true"},
		"--mem must be more than 0":  {"--mem", "NaN", "true"},
		"it needs a name":            {"--hold", "", "true"},
		"hold only one name":         {"--hold", "gpu", "--hold", "port", "true"},
		"it is light or heavy":       {"--hold", "gpu", "--share", "medium", "true"},
		"--share needs --hold":       {"--share", "light", "true"},
		"-slots":                     {"--slots", "2", "true"},
		"--status takes no command":  {"--status", "true"},
		"-o is text, or json":        {"-o", "json", "true"},
	} {
		code, _, errs := b.run(args...)
		assert.Equal(t, exitUsage, code, args)
		assert.Contains(t, errs, want)
		assert.Equal(t, 1, strings.Count(errs, "\n"), "one line: %s", errs)
	}
	b.env["GATE_CPUS"] = "lots"
	code, _, errs = b.run("true")
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, errs, "GATE_CPUS")
}

func TestItLearnsFromTheLog(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	assert.Equal(t, queue.Need{CPUs: 4, MemGB: 4}, b.reserved("true"))
	b.ran(func(*runlog.Run) {})
	assert.Equal(t, queue.Need{CPUs: 7, MemGB: 6}, b.reserved("true"))
	b.ran(func(r *runlog.Run) { r.Exit, r.PeakGB = 137, 12 })
	assert.Equal(t, queue.Need{CPUs: 7, MemGB: 6}, b.reserved("true"), "one stopped for memory teaches nothing")
	assert.Equal(t, queue.Need{CPUs: 2, MemGB: 6}, b.reserved("--cpus", "2", "true"))
	assert.Equal(t, queue.Need{CPUs: 7, MemGB: 3}, b.reserved("--mem", "3", "true"))
	assert.Equal(t, queue.Need{CPUs: 10, MemGB: 20}, b.reserved("--all", "true"))
	b.ran(func(r *runlog.Run) { r.CPU = 990 })
	assert.Equal(t, queue.Need{CPUs: 10, MemGB: 6}, b.reserved("true"), "no more than there is")
	b.env["GATE_DEFAULT_CPUS"] = "3"
	assert.Equal(t, queue.Need{CPUs: 3, MemGB: 4}, b.reserved("echo", "new"))
}

func TestExpectWinsOverWhatWasLearnt(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	expected := func(args ...string) time.Duration {
		g := b.job(args...)
		g.started()
		length := b.entries()[0].Length
		require.Zero(t, g.finish())
		return length
	}
	b.ran(func(r *runlog.Run) { r.Command = "sh -c echo on; read x || :" })
	assert.Equal(t, 10*time.Second, expected())
	assert.Equal(t, 90*time.Minute, expected("--expect", "90"))
}

func TestALogThatCannotBeUsedDoesNotStopTheRun(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.env["GATE_LOG"] = b.dir
	code, _, errs := b.run("sh", "-c", "exit 5")
	assert.Equal(t, 5, code)
	assert.Contains(t, errs, "gate: reading the log")
	code, _, _ = b.run("--history")
	assert.Equal(t, exitError, code)
}

func TestALedgerThatCannotBeUsedDoes(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.env["GATE_DIR"] = filepath.Join(b.dir, "file")
	require.NoError(t, os.WriteFile(b.env["GATE_DIR"], nil, 0o600))
	code, _, errs := b.run("true")
	assert.Equal(t, exitError, code)
	assert.Contains(t, errs, "gate: making the ledger")
}

func TestStatus(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	code, out, _ := b.run("--status")
	assert.Zero(t, code)
	assert.Equal(t, "reserved: 0 of 10 cores, 0 of 20 GB\nmemory limit: 3 times what a run reserved, at least 8 GB\n", out)
	_, out, _ = b.run("--status", "-o", "json")
	assert.JSONEq(t, `{"budget": {"cpus": 10, "mem_gb": 20}, "reserved": {"cpus": 0, "mem_gb": 0}, "runs": [],
		"mem_limit": {"enforced": true, "factor": 3, "min_gb": 8}}`, out)

	a := b.job("--cpus", "6", "--mem", "7.5", "--expect", "3")
	a.started()
	b.job("--cpus", "9").refused()
	b.job("--cpus", "9", "--urgent").refused()

	_, out, _ = b.run("--status")
	assert.Regexp(t, `^reserved: 6 of 10 cores, 7.5 of 20 GB
memory limit: 3 times what a run reserved, at least 8 GB
  running 0m  6 cores, 7.5 GB  pid \d+ in .*: sh -c echo on; read x \|\| :
  waiting 0m  9 cores, 4 GB  .*
  waiting 0m  9 cores, 4 GB  .*
$`, out)

	_, out, _ = b.run("--status", "-o", "json")
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	runs, _ := got["runs"].([]any)
	require.Len(t, runs, 3)
	first, _ := runs[0].(map[string]any)
	assert.Equal(t, map[string]any{"cpus": 6.0, "mem_gb": 7.5}, got["reserved"])
	since, err := time.Parse(time.RFC3339, first["since"].(string))
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now(), since, long)
	dir, err := here()
	require.NoError(t, err)
	assert.Contains(t, first["note"], "sh -c echo on")
	delete(first, "since")
	delete(first, "note")
	assert.Equal(t, map[string]any{
		"state": "running", "urgent": false, "expected_seconds": 180.0, "cpus": 6.0, "mem_gb": 7.5,
		"pid": float64(a.cmd.Process.Pid), "cwd": dir, "command": "sh -c echo on; read x || :",
	}, first)
	second, _ := runs[1].(map[string]any)
	assert.Equal(t, []any{"waiting", true, nil}, []any{second["state"], second["urgent"], second["expected_seconds"]})
}

func TestStatusSaysWhoHasAName(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.job("--cpus", "1", "--hold", "gpu").started()
	b.job("--cpus", "2", "--hold", "gpu").refused()
	b.job("--cpus", "3").started()

	_, out, _ := b.run("--status")
	assert.Regexp(t, `
  running 0m  1 cores, 4 GB, holds gpu  pid .*
  running 0m  3 cores, 4 GB  pid .*
  waiting 0m  2 cores, 4 GB, wants gpu  pid .*
$`, out)

	_, out, _ = b.run("--status", "-o", "json")
	var got struct{ Runs []map[string]any }
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	require.Len(t, got.Runs, 3)
	for i, want := range [][]any{{"running", "gpu"}, {"running", nil}, {"waiting", "gpu"}} {
		assert.Equal(t, want, []any{got.Runs[i]["state"], got.Runs[i]["hold"]})
	}
}

func TestHistory(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	_, out, _ := b.run("--history")
	assert.Equal(t, "no runs in the last day\n", out)
	_, out, _ = b.run("--history", "true")
	assert.Contains(t, out, "reserves 4 cores (the default), 4 GB (the default), takes unknown\nit hasn't run here yet\n")

	repo := func(name string, waited float64) func(*runlog.Run) {
		return func(r *runlog.Run) { r.Dir, r.Waited = name, waited }
	}
	b.ran(repo("/w/t1-app", 30))
	b.ran(repo("/w/t2-app", 90))
	b.ran(repo("/w/t2-lib", 600))
	b.ran(func(r *runlog.Run) { r.At, r.Waited = "2020-01-01T00:00:00+00:00", 9999 })
	_, out, _ = b.run("--history")
	assert.Equal(t, `last day: 3 runs. Half waited up to 2m, 90% up to 10m, the longest 10m

WAITED  LONGEST  RUNS  RESERVES       TAKES      HOLDS  SHARED  JOB
10m     10m      1     7 cores, 6 GB  up to 10s  -      0       lib: true
2m      2m       2     7 cores, 6 GB  up to 10s  -      0       app: true
`, out)

	b.ran(func(r *runlog.Run) { r.At, r.Exit = "2026-01-02T03:04:05+00:00", 1 })
	_, out, _ = b.run("--history", "true")
	assert.Contains(t, out, "reserves 7 cores (learnt), 6 GB (learnt), takes up to 10s\n")
	assert.Contains(t, out, `
ENDED                      EXIT  WAITED  RAN  CORES USED  PEAK GB  HELD  BESIDE
2020-01-01T00:00:00+00:00  0     167m    10s  6.2         4.1      -     -
2026-01-02T03:04:05+00:00  1     0s      10s  6.2         4.1      -     -
`)
}

func TestHistorySaysWhoShared(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	ended := time.Now().UTC().Truncate(time.Second)
	for _, r := range []struct {
		command string
		share   queue.Share
		ago     time.Duration
	}{{"render", queue.Heavy, time.Minute}, {"test", queue.Light, time.Minute + 5*time.Second}, {"timing", queue.Alone, 0}} {
		b.ran(func(run *runlog.Run) {
			run.Dir, run.Command, run.Hold, run.Share = "/w/t1-app", r.command, "gpu", r.share
			run.At = ended.Add(-r.ago).Format(time.RFC3339)
		})
	}
	_, out, _ := b.run("--history")
	assert.Regexp(t, `HOLDS +SHARED  JOB
.*  gpu \(heavy\)  1       app: render
.*  gpu \(light\)  1       app: test
.*  gpu          0       app: timing
$`, out)

	b.ran(func(r *runlog.Run) { r.Hold, r.Share, r.Ran = "gpu", queue.Heavy, 3600 })
	_, out, _ = b.run("--history", "true")
	assert.Regexp(t, `PEAK GB  HELD         BESIDE
.*  gpu \(heavy\)  app: test
$`, out)
}

func TestQuantile(t *testing.T) {
	t.Parallel()
	ten := []float64{10, 9, 8, 7, 6, 5, 4, 3, 2, 1}
	assert.Equal(t, []float64{5, 9, 10}, []float64{quantile(ten, 0.5), quantile(ten, 0.9), quantile(ten, 1)})
	assert.Equal(t, 7.0, quantile([]float64{7}, 0.5))
}

// A suite that leaves a daemon behind must not hold its share for good.
func TestWhatACommandLeavesBehindHoldsNoShare(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	left := b.start("--all", "sh", "-c", "exec 3<&0; (read x <&3) & echo on")
	left.started()
	next := b.job("--all")
	next.started()
	assert.Zero(t, next.finish())
	assert.Zero(t, left.finish())
}

func TestHistoryIsKeptShort(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	for i := range 22 {
		b.ran(func(r *runlog.Run) { r.Command = strings.Repeat("x", 70+i) + "\ny" })
	}
	_, out, _ := b.run("--history")
	assert.Contains(t, out, "\nand 2 jobs that waited less\n")
	assert.Contains(t, out, strings.Repeat("x", 80)+"...\n")
	assert.Contains(t, out, strings.Repeat("x", 70)+" y\n")
}
