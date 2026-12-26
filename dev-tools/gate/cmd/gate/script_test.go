package main

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/dev-tools/gate/internal/queue"
	"github.com/lowaa/slop-factory/dev-tools/gate/internal/runlog"
)

// The Python script this tool replaces shares its ledger and log while both
// are in use. It isn't in this repo: GATE_SCRIPT says where it is. An older
// build of gate will do too.
func script(t *testing.T) string {
	t.Helper()
	path := os.Getenv("GATE_SCRIPT")
	if path == "" {
		t.Skip("GATE_SCRIPT doesn't say where the script is")
	}
	return path
}

func (b *bench) scriptJob(path string, args ...string) *gated {
	b.t.Helper()
	return b.startAs(path, append(args, "sh", "-c", "echo on; read x || :")...)
}

func TestGateWaitsForTheScript(t *testing.T) {
	t.Parallel()
	path, b := script(t), newBench(t)
	theirs := b.scriptJob(path, "--cpus", "6")
	theirs.started()
	ours := b.job("--cpus", "5")
	assert.Contains(t, ours.refused(), "(6 cores, 4 GB)")
	assert.Zero(t, theirs.finish())
	ours.started()
	assert.Zero(t, ours.finish())
	assert.Len(t, b.runs(), 2, "one log")
}

func TestTheScriptWaitsForGate(t *testing.T) {
	t.Parallel()
	path, b := script(t), newBench(t)
	ours := b.job("--cpus", "6")
	ours.started()
	theirs := b.scriptJob(path, "--cpus", "5")
	assert.Contains(t, theirs.refused(), "(6 cores, 4 GB)")
	assert.Zero(t, ours.finish())
	theirs.started()
	assert.Zero(t, theirs.finish())
}

func TestTheScriptSharesTheLedgerWithAName(t *testing.T) {
	t.Parallel()
	path, b := script(t), newBench(t)
	holder := b.job("--cpus", "4", "--hold", "gpu")
	holder.started()
	theirs := b.scriptJob(path, "--cpus", "4")
	theirs.started()
	waiting := b.job("--cpus", "2", "--hold", "gpu")
	waiting.refused()
	big := b.scriptJob(path, "--cpus", "5")
	big.refused()
	assert.Zero(t, holder.finish())
	waiting.started()
	assert.Zero(t, waiting.finish())
	assert.Zero(t, theirs.finish())
	big.started()
	assert.Zero(t, big.finish())
}

// A gate from before --share must not take a name that ours share, nor ours
// join one that it holds. Nor may it run inside ours as if the name were held
// alone.
func TestAnOlderGateNeverSharesAName(t *testing.T) {
	t.Parallel()
	path, b := script(t), newBench(t)
	if b.startAs(path, "--hold", "gpu", "true").exit() != 0 {
		t.Skip("GATE_SCRIPT is from before --hold")
	}
	heavy := b.job("--cpus", "1", "--hold", "gpu", "--share", "heavy")
	heavy.started()
	light := b.job("--cpus", "1", "--hold", "gpu", "--share", "light")
	light.started()
	theirs := b.scriptJob(path, "--cpus", "1", "--hold", "gpu")
	theirs.refused()
	assert.Zero(t, heavy.finish())
	next := b.job("--cpus", "1", "--hold", "gpu", "--share", "heavy")
	next.refused()
	assert.Zero(t, light.finish())
	theirs.started()
	last := b.job("--cpus", "1", "--hold", "gpu", "--share", "light")
	last.refused()
	assert.Zero(t, theirs.finish())
	next.started()
	last.started()
	assert.Zero(t, next.finish())
	assert.Zero(t, last.finish())

	inside := b.start("--hold", "gpu", "--share", "light", path, "--hold", "gpu", "sh", "-c", "exit 3")
	assert.Equal(t, exitUsage, inside.exit())
}

func TestEachClearsUpAfterTheOther(t *testing.T) {
	t.Parallel()
	path, b := script(t), newBench(t)
	for _, killed := range []func() *gated{
		func() *gated { return b.job("--all") },
		func() *gated { return b.scriptJob(path, "--all") },
	} {
		g := killed()
		g.started()
		require.NoError(t, g.cmd.Process.Kill())
		theirs := b.scriptJob(path, "--all")
		theirs.started()
		require.NoError(t, theirs.cmd.Process.Kill())
		ours := b.job("--all")
		ours.started()
		assert.Zero(t, ours.finish())
	}
}

// The other way round, internal/runlog reads the script's own lines.
func TestTheScriptLearnsFromGatesRuns(t *testing.T) {
	t.Parallel()
	path, b := script(t), newBench(t)
	b.ran(func(*runlog.Run) {})
	require.Zero(t, b.startAs(path, "true").exit())
	last := b.runs()[1]
	assert.Equal(t, queue.Need{CPUs: 7, MemGB: 6}, queue.Need{CPUs: last.CPUs, MemGB: last.MemGB})
}

func TestManyOfBothNeverExceedTheBudget(t *testing.T) {
	t.Parallel()
	path := script(t)
	self, err := os.Executable()
	require.NoError(t, err)
	stress(t, 24, self, path)
}
