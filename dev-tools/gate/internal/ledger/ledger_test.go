package ledger_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/dev-tools/gate/internal/ledger"
	"github.com/lowaa/slop-factory/dev-tools/gate/internal/queue"
)

var rules = &queue.Rules{Budget: queue.Need{CPUs: 10, MemGB: 20}, Pass: 5 * time.Minute, Hold: 10 * time.Minute}

func open(t *testing.T, cache string) *ledger.Ledger {
	t.Helper()
	l, err := ledger.Open(cache)
	require.NoError(t, err)
	return l
}

func join(t *testing.T, l *ledger.Ledger, q *ledger.Request) *ledger.Place {
	t.Helper()
	p, err := l.Join(q)
	require.NoError(t, err)
	return p
}

func tryStart(t *testing.T, p *ledger.Place) bool {
	t.Helper()
	started, err := p.TryStart(rules)
	require.NoError(t, err)
	return started
}

func cores(n float64) *ledger.Request {
	return &ledger.Request{Need: queue.Need{CPUs: n, MemGB: 1}, Dir: "/w", Command: "check"}
}

func TestPlacesShareTheBudget(t *testing.T) {
	t.Parallel()
	l := open(t, t.TempDir())
	a, b := join(t, l, cores(6)), join(t, l, cores(5))
	assert.True(t, tryStart(t, a))
	assert.False(t, tryStart(t, b))
	require.NoError(t, a.Release())
	assert.True(t, tryStart(t, b))
	require.NoError(t, b.Release())

	entries, err := l.Entries()
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestEntriesSayWhatWasAskedFor(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(repo, "a", "b"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".git"), nil, 0o600))
	dir := filepath.Join(repo, "a", "b")
	l := open(t, t.TempDir())
	at := time.Unix(1_700_000_000, 250_000_000)
	l.Now = func() time.Time { return at }

	first := join(t, l, cores(1))
	urgent := join(t, l, &ledger.Request{
		Need: queue.Need{CPUs: 2.5, MemGB: 3}, Hold: "gpu", Length: 90 * time.Second, Urgent: true, Dir: dir, Command: "./test.sh: it",
	})
	at = at.Add(time.Minute)
	require.True(t, tryStart(t, urgent))
	entries, err := l.Entries()
	require.NoError(t, err)
	require.Len(t, entries, 2)

	got := entries[0]
	assert.Regexp(t, `^0-01700000000250000000-\d+$`, got.Name)
	got.Name = ""
	assert.Equal(t, &queue.Entry{
		Need: queue.Need{CPUs: 2.5, MemGB: 3}, Hold: "gpu", Running: true, Since: at, Length: 90 * time.Second,
		Caller: repo, PID: os.Getpid(), Dir: dir, Command: "./test.sh: it",
		Note: fmt.Sprintf("pid %d in %s: ./test.sh: it", os.Getpid(), dir),
	}, got)
	assert.False(t, entries[1].Running)
	assert.Equal(t, "/w", entries[1].Caller, "outside a worktree, the directory")
	require.NoError(t, first.Release())
	require.NoError(t, urgent.Release())
}

// held writes a file as another process would hold it.
func held(t *testing.T, path, text string) *os.File {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
	f, err := os.Open(path) // #nosec G304 -- in the test's directory
	require.NoError(t, err)
	require.NoError(t, syscall.Flock(int(f.Fd()), syscall.LOCK_EX)) // #nosec G115 -- a file descriptor
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// The script's own text: both tools share the directory.
const scriptEntry = `{"cpus": 6.0, "mem_gb": 4, "running": true, "since": 1700000000.25, "note": "pid 7 in /w: ./test.sh", "seconds": 12.5}`

func TestReadsTheScriptsEntriesAndWritesWhatItReads(t *testing.T) {
	t.Parallel()
	cache := t.TempDir()
	held(t, filepath.Join(cache, "slop-gates.d", "1-01700000000000000000-7"), scriptEntry)
	l := open(t, cache)
	entries, err := l.Entries()
	require.NoError(t, err)
	assert.Equal(t, []*queue.Entry{{
		Name: "1-01700000000000000000-7", Need: queue.Need{CPUs: 6, MemGB: 4}, Running: true,
		Since: time.Unix(1_700_000_000, 250_000_000), Length: 12500 * time.Millisecond,
		Caller: "/w", PID: 7, Dir: "/w", Command: "./test.sh", Note: "pid 7 in /w: ./test.sh",
	}}, entries)

	mine := join(t, l, cores(5))
	assert.False(t, tryStart(t, mine), "the script's run has 6 of the 10")
	files, err := filepath.Glob(filepath.Join(cache, "slop-gates.d", "1-*"))
	require.NoError(t, err)
	data, err := os.ReadFile(files[1])
	require.NoError(t, err)
	assert.Contains(t, string(data), `"running": false`, "with its space, which the script's users grep for")
	assert.NotContains(t, string(data), "passed")
	assert.NotContains(t, string(data), "hold")
	for _, field := range []string{"cpus", "mem_gb", "since", "note", "seconds"} {
		assert.Contains(t, string(data), `"`+field+`": `)
	}
	require.NoError(t, mine.Release())
}

// olderRecord is all that a gate from before --hold reads of a file.
type olderRecord struct {
	CPUs    float64 `json:"cpus"`
	MemGB   float64 `json:"mem_gb"`
	Running bool    `json:"running"`
	Since   float64 `json:"since"`
	Note    string  `json:"note"`
	Seconds float64 `json:"seconds"`
	Passed  bool    `json:"passed,omitempty"`
}

func TestAnOlderGateReadsARunWithAName(t *testing.T) {
	t.Parallel()
	cache := t.TempDir()
	l := open(t, cache)
	at := time.Unix(1_700_000_000, 0)
	l.Now = func() time.Time { return at }
	p := join(t, l, &ledger.Request{Need: queue.Need{CPUs: 2, MemGB: 3}, Hold: "gpu", Length: time.Minute, Dir: "/w", Command: "check"})
	require.True(t, tryStart(t, p))

	files, err := filepath.Glob(filepath.Join(cache, "slop-gates.d", "1-*"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	data, err := os.ReadFile(files[0])
	require.NoError(t, err)
	assert.Contains(t, string(data), `"hold": "gpu"`)
	var older olderRecord
	require.NoError(t, json.Unmarshal(data, &older))
	assert.Equal(t, olderRecord{
		CPUs: 2, MemGB: 3, Running: true, Since: 1_700_000_000, Seconds: 60,
		Note: fmt.Sprintf("pid %d in /w: check", os.Getpid()),
	}, older)
	require.NoError(t, p.Release())
}

// namingRecord is all that a gate from before --share reads of a file.
type namingRecord struct {
	olderRecord
	Hold string `json:"hold,omitempty"`
}

func TestRunsThatShareANameAreInTheLedger(t *testing.T) {
	t.Parallel()
	cache := t.TempDir()
	l := open(t, cache)
	gpu := func(as queue.Share) *ledger.Request {
		return &ledger.Request{Need: queue.Need{CPUs: 1, MemGB: 1}, Hold: "gpu", Share: as, Dir: "/w", Command: "check"}
	}
	heavy, light, alone := join(t, l, gpu(queue.Heavy)), join(t, l, gpu(queue.Light)), join(t, l, gpu(queue.Alone))
	require.True(t, tryStart(t, heavy))
	require.True(t, tryStart(t, light))
	assert.False(t, tryStart(t, alone))

	entries, err := l.Entries()
	require.NoError(t, err)
	require.Len(t, entries, 3)
	assert.Equal(t, []queue.Share{queue.Heavy, queue.Light, queue.Alone}, []queue.Share{entries[0].Share, entries[1].Share, entries[2].Share})

	files, err := filepath.Glob(filepath.Join(cache, "slop-gates.d", "1-*"))
	require.NoError(t, err)
	for i, running := range []bool{true, true, false} {
		data, err := os.ReadFile(files[i])
		require.NoError(t, err)
		var older namingRecord
		require.NoError(t, json.Unmarshal(data, &older))
		assert.Equal(t, []any{"gpu", running}, []any{older.Hold, older.Running}, "an older gate sees the name held by each")
	}

	require.NoError(t, heavy.Release())
	assert.False(t, tryStart(t, alone))
	require.NoError(t, light.Release())
	assert.True(t, tryStart(t, alone))
	require.NoError(t, alone.Release())
}

func TestARunWithANameSharesTheLedgerWithOlderEntries(t *testing.T) {
	t.Parallel()
	cache := t.TempDir()
	held(t, filepath.Join(cache, "slop-gates.d", "1-01700000000000000000-7"), scriptEntry)
	l := open(t, cache)
	gpu := func(cpus float64) *ledger.Request {
		return &ledger.Request{Need: queue.Need{CPUs: cpus, MemGB: 1}, Hold: "gpu", Dir: "/w", Command: "check"}
	}
	first, second := join(t, l, gpu(2)), join(t, l, gpu(2))
	assert.True(t, tryStart(t, first), "an entry without a name holds none")
	assert.False(t, tryStart(t, second))
	require.NoError(t, first.Release())
	assert.True(t, tryStart(t, second))
	require.NoError(t, second.Release())
}

func TestARunThatDiedIsRemoved(t *testing.T) {
	t.Parallel()
	cache := t.TempDir()
	path := filepath.Join(cache, "slop-gates.d", "1-01700000000000000000-7")
	// Killed while writing, too.
	f := held(t, path, `{"cpus": 10`)
	l := open(t, cache)
	_, err := l.Entries()
	require.ErrorContains(t, err, "1-01700000000000000000-7", "a live run's file must be readable")

	require.NoError(t, f.Close())
	p := join(t, l, cores(10))
	assert.True(t, tryStart(t, p))
	assert.NoFileExists(t, path)
	require.NoError(t, p.Release())
}

func TestAnOldLockCounts(t *testing.T) {
	t.Parallel()
	cache := t.TempDir()
	first := held(t, filepath.Join(cache, "slop-gates.lock"), "")
	l := open(t, cache)
	small, big := join(t, l, cores(2)), join(t, l, cores(3))
	assert.True(t, tryStart(t, small))
	assert.False(t, tryStart(t, big), "a lock counts as 8 cores")
	require.NoError(t, small.Release())
	require.NoError(t, first.Close())
	assert.True(t, tryStart(t, big))
	require.NoError(t, big.Release())
}

func TestPassingADueRunIsWrittenDown(t *testing.T) {
	t.Parallel()
	l := open(t, t.TempDir())
	at := time.Unix(1_700_000_000, 0)
	l.Now = func() time.Time { return at }
	a := join(t, l, cores(8))
	at = at.Add(time.Second)
	big := join(t, l, cores(9))
	require.True(t, tryStart(t, a))
	at = at.Add(16 * time.Minute)
	late := join(t, l, cores(2))
	require.True(t, tryStart(t, late))
	entries, err := l.Entries()
	require.NoError(t, err)
	require.Len(t, entries, 3)
	assert.Equal(t, []bool{false, false, true}, []bool{entries[0].Passed, entries[1].Passed, entries[2].Passed})
	for _, p := range []*ledger.Place{a, big, late} {
		require.NoError(t, p.Release())
	}
}

func TestErrorsSayWhatFailed(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	_, err := ledger.Open(file)
	require.ErrorContains(t, err, "making the ledger")

	cache := t.TempDir()
	l := open(t, cache)
	require.NoError(t, os.RemoveAll(filepath.Join(cache, "slop-gates.d")))
	_, err = l.Join(cores(1))
	require.ErrorContains(t, err, "joining the line")
	_, err = l.Entries()
	require.ErrorContains(t, err, "locking the ledger")
}

// tally is what the runs that hold a share add up to, counted apart from the
// ledger.
type tally struct {
	mu       sync.Mutex
	used     queue.Need
	most     queue.Need
	at       int
	mostRuns int
	freed    chan struct{} // closed when a run next gives up its share
}

func (c *tally) take(n queue.Need) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.used.CPUs += n.CPUs
	c.used.MemGB += n.MemGB
	c.at++
	c.most.CPUs, c.most.MemGB = max(c.most.CPUs, c.used.CPUs), max(c.most.MemGB, c.used.MemGB)
	c.mostRuns = max(c.mostRuns, c.at)
}

// give is take undone. It comes before the release, as another run may start
// the moment that is done.
func (c *tally) give(n queue.Need) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.used.CPUs -= n.CPUs
	c.used.MemGB -= n.MemGB
	c.at--
}

func (c *tally) released() {
	c.mu.Lock()
	defer c.mu.Unlock()
	close(c.freed)
	c.freed = make(chan struct{})
}

func (c *tally) nextFreed() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.freed
}

func (c *tally) run(cache string, q *ledger.Request) error {
	l, err := ledger.Open(cache) // each its own, as each gate has
	if err != nil {
		return err
	}
	p, err := l.Join(q)
	if err != nil {
		return err
	}
	for {
		freed := c.nextFreed()
		started, err := p.TryStart(rules)
		if err != nil {
			return err
		}
		if started {
			break
		}
		<-freed
	}
	c.take(q.Need)
	_, err = l.Entries() // the others get to try meanwhile
	c.give(q.Need)
	err = errors.Join(err, p.Release())
	c.released()
	return err
}

func TestManyRunsNeverExceedTheBudget(t *testing.T) {
	t.Parallel()
	cache := t.TempDir()
	count := &tally{freed: make(chan struct{})}
	var all sync.WaitGroup
	for i := range 40 {
		all.Go(func() {
			assert.NoError(t, count.run(cache, &ledger.Request{
				Need: queue.Need{CPUs: float64(1 + i%6), MemGB: float64(1 + i%9)}, Urgent: i%10 == 0,
				Dir: fmt.Sprintf("/w%d", i%5), Command: "check",
			}))
		})
	}
	all.Wait()
	assert.LessOrEqual(t, count.most.CPUs, rules.Budget.CPUs)
	assert.LessOrEqual(t, count.most.MemGB, rules.Budget.MemGB)
	assert.Zero(t, count.at)
}
