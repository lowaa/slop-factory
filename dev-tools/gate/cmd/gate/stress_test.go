package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tally is what the meters that are running add up to, in a file of its own:
// it knows nothing of the ledger it checks.
type tally struct {
	CPUs, MemGB, MostCPUs, MostMemGB float64
	Runs, MostRuns, Total            int
}

// meter is the stress test's job: it adds its share to the file while it runs.
func meter(args []string) int {
	path := args[0]
	cpus, _ := strconv.ParseFloat(args[1], 64)
	mem, _ := strconv.ParseFloat(args[2], 64)
	err := change(path, func(u *tally) {
		u.CPUs, u.MemGB, u.Runs, u.Total = u.CPUs+cpus, u.MemGB+mem, u.Runs+1, u.Total+1
		u.MostCPUs, u.MostMemGB, u.MostRuns = max(u.MostCPUs, u.CPUs), max(u.MostMemGB, u.MemGB), max(u.MostRuns, u.Runs)
	})
	if err == nil {
		time.Sleep(20 * time.Millisecond) // work, for others to overlap with
		err = change(path, func(u *tally) { u.CPUs, u.MemGB, u.Runs = u.CPUs-cpus, u.MemGB-mem, u.Runs-1 })
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func change(path string, do func(*tally)) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0) // #nosec G304 G703 -- the test's own file
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil { // #nosec G115 -- a file descriptor
		return err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	u := &tally{}
	if err := json.Unmarshal(data, u); err != nil {
		return err
	}
	do(u)
	if data, err = json.Marshal(u); err != nil {
		return err
	}
	if err := f.Truncate(0); err != nil {
		return err
	}
	_, err = f.WriteAt(data, 0)
	return err
}

// stress runs many gates at once, each of the given programs in turn.
func stress(t *testing.T, runs int, gates ...string) {
	t.Helper()
	b := newBench(t)
	path := filepath.Join(b.dir, "usage")
	require.NoError(t, os.WriteFile(path, []byte("{}"), 0o600))
	self, err := os.Executable()
	require.NoError(t, err)
	b.env[asMeter] = "" // for the gates: only their commands are meters
	var all []*gated
	for i := range runs {
		cpus, mem := fmt.Sprint(1+i%6), fmt.Sprint(1+i%9)
		all = append(all, b.startAs(gates[i%len(gates)], "--cpus", cpus, "--mem", mem,
			"env", asMeter+"=1", self, path, cpus, mem))
	}
	for _, g := range all {
		assert.Zero(t, g.exit())
	}
	data, err := os.ReadFile(path) // #nosec G304 -- the test's own file
	require.NoError(t, err)
	u := &tally{}
	require.NoError(t, json.Unmarshal(data, u))
	t.Logf("%+v", *u)
	assert.LessOrEqual(t, u.MostCPUs, 10.0)
	assert.LessOrEqual(t, u.MostMemGB, 20.0)
	assert.Equal(t, runs, u.Total)
	assert.Zero(t, u.Runs)
}

func TestManyGatesNeverExceedTheBudget(t *testing.T) {
	t.Parallel()
	self, err := os.Executable()
	require.NoError(t, err)
	stress(t, 40, self)
}
