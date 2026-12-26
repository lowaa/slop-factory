package runlog_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/dev-tools/gate/internal/queue"
	"github.com/lowaa/slop-factory/dev-tools/gate/internal/runlog"
)

var (
	fallback = queue.Need{CPUs: 4, MemGB: 4}
	job      = runlog.JobOf("/w/t1-app", "./test.sh")
)

// ran is a good run of job: 10 s on 6.2 cores with 4.1 GB, unless changed.
func ran(change ...func(*runlog.Run)) *runlog.Run {
	r := &runlog.Run{Dir: "/w/t1-app", Command: "./test.sh", Ran: 10, CPU: 62, PeakGB: 4.1}
	for _, c := range change {
		c(r)
	}
	return r
}

func TestLearn(t *testing.T) {
	t.Parallel()
	peak := func(gb float64) func(*runlog.Run) { return func(r *runlog.Run) { r.PeakGB = gb } }
	used := func(s float64) func(*runlog.Run) { return func(r *runlog.Run) { r.CPU = s } }
	took := func(s float64) func(*runlog.Run) { return func(r *runlog.Run) { r.Ran = s } }
	failed := func(r *runlog.Run) { r.Exit = 1 }
	for name, c := range map[string]struct {
		runs []*runlog.Run
		want runlog.Learnt
	}{
		"no runs": {nil, runlog.Learnt{Need: fallback}},
		"one run": {[]*runlog.Run{ran()}, runlog.Learnt{Need: queue.Need{CPUs: 7, MemGB: 6}, Length: 10 * time.Second, CPUs: true, Mem: true}},
		"the most of several": {
			[]*runlog.Run{ran(), ran(used(90)), ran(peak(8)), ran(took(20))},
			runlog.Learnt{Need: queue.Need{CPUs: 9, MemGB: 10}, Length: 20 * time.Second, CPUs: true, Mem: true},
		},
		"only the last five": {
			[]*runlog.Run{ran(used(300), peak(30), took(30)), ran(), ran(), ran(), ran(), ran()},
			runlog.Learnt{Need: queue.Need{CPUs: 7, MemGB: 6}, Length: 10 * time.Second, CPUs: true, Mem: true},
		},
		"not failed runs": {[]*runlog.Run{ran(failed)}, runlog.Learnt{Need: fallback}},
		"not other jobs": {
			[]*runlog.Run{ran(func(r *runlog.Run) { r.Command = "./scan.sh" }), ran(func(r *runlog.Run) { r.Dir = "/w/t1-other" })},
			runlog.Learnt{Need: fallback},
		},
		"a short run says only how long": {[]*runlog.Run{ran(took(4.9))}, runlog.Learnt{Need: fallback, Length: 4900 * time.Millisecond}},
		"work in containers isn't seen":  {[]*runlog.Run{ran(used(4), peak(0.1))}, runlog.Learnt{Need: fallback, Length: 10 * time.Second}},
		"memory that wasn't measured":    {[]*runlog.Run{ran(peak(0))}, runlog.Learnt{Need: queue.Need{CPUs: 7, MemGB: 4}, Length: 10 * time.Second, CPUs: true}},
		"at least one core and one GB":   {[]*runlog.Run{ran(used(6), peak(0.2))}, runlog.Learnt{Need: queue.Need{CPUs: 1, MemGB: 1}, Length: 10 * time.Second, CPUs: true, Mem: true}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, &c.want, runlog.Learn(c.runs, job, fallback))
		})
	}
}

func TestAJobIsTheSameInEveryTicketsWorktree(t *testing.T) {
	t.Parallel()
	want := runlog.Job{Repo: "app/api", Command: "e2e.sh --name t --keep"}
	assert.Equal(t, want, runlog.JobOf("/w/t12-app/api", "e2e.sh --name t12 --keep"))
	assert.Equal(t, want, runlog.JobOf("/elsewhere/t345-app/api", "e2e.sh --name t345 --keep"))
	assert.Equal(t, want, runlog.JobOf("/w/t_50_52_4f_4a_2d123-app/api", "e2e.sh --name t_50_52_4f_4a_2d123 --keep"))
	assert.Equal(t, want, runlog.JobOf("/w/tproj_2d123-app/api", "e2e.sh --name tproj_2d123 --keep"))
	for _, dir := range []string{"/w/tax-app", "/w/test_data-app"} {
		assert.Equal(t, runlog.Job{Repo: dir, Command: "test_data"}, runlog.JobOf(dir, "test_data"), "a word, not a ticket")
	}
	assert.NotEqual(t, want, runlog.JobOf("/w/app/api", "e2e.sh --name t12 --keep"), "a plain clone is its own")
}

func TestLogKeepsItsRuns(t *testing.T) {
	t.Parallel()
	log := &runlog.Log{Path: filepath.Join(t.TempDir(), "new", "runs.jsonl")}
	runs, err := log.Runs()
	require.NoError(t, err, "no log yet")
	assert.Empty(t, runs)

	r := &runlog.Run{
		At: "2026-01-02T03:04:05+00:00", Dir: "/w", Command: "a > b", Waited: 1.26, Ran: 2.04, CPU: 3.06, PeakGB: 0.123,
		CPUs: 4, MemGB: 5, Exit: 124, TimedOut: true,
	}
	require.NoError(t, log.Append(r))
	data, err := os.ReadFile(log.Path)
	require.NoError(t, err)
	assert.Equal(t, `{"at":"2026-01-02T03:04:05+00:00","cwd":"/w","command":"a > b","waited_s":1.3,"ran_s":2,"cpu_s":3.1,`+
		`"peak_gb":0.12,"cpus":4,"mem_gb":5,"exit":124,"timed_out":true}`+"\n", string(data))

	// The script's lines, one from before it measured memory, and a torn one.
	f, err := os.OpenFile(log.Path, os.O_APPEND|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	_, err = f.WriteString(`{"at": "2026-01-02T03:05:00+00:00", "cwd": "/w", "command": "c", "waited_s": 0.0, "ran_s": 9.5, "cpu_s": 5.2, "slots": 1, "exit": 0, "timed_out": false}
{"at": "2026-01
`)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	require.NoError(t, log.Append(r))
	runs, err = log.Runs()
	require.NoError(t, err)
	require.Len(t, runs, 3)
	assert.Equal(t, &runlog.Run{At: "2026-01-02T03:05:00+00:00", Dir: "/w", Command: "c", Ran: 9.5, CPU: 5.2}, runs[1])
	assert.True(t, runs[1].Time().Equal(time.Date(2026, 1, 2, 3, 5, 0, 0, time.UTC)))
	assert.Equal(t, 124, runs[2].Exit)
}

func TestLogErrors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	_, err := (&runlog.Log{Path: dir}).Runs()
	require.ErrorContains(t, err, "reading the log")
	require.Error(t, (&runlog.Log{Path: dir}).Append(ran()))
	file := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	require.Error(t, (&runlog.Log{Path: filepath.Join(file, "log")}).Append(ran()))
}

func TestCommandIsCutToALength(t *testing.T) {
	t.Parallel()
	long := make([]rune, 600)
	for i := range long {
		long[i] = 'é'
	}
	assert.Equal(t, string(long[:500]), runlog.Command(string(long)))
	assert.Equal(t, "short", runlog.Command("short"))
}

func TestBeside(t *testing.T) {
	t.Parallel()
	run := func(at string, ran float64, hold string, as queue.Share) *runlog.Run {
		return &runlog.Run{At: "2026-01-02T03:" + at + "+00:00", Ran: ran, Hold: hold, Share: as}
	}
	render := run("10:00", 300, "gpu", queue.Heavy)
	for name, c := range map[string]struct {
		other *runlog.Run
		want  bool
	}{
		"within it":              {run("08:00", 60, "gpu", queue.Light), true},
		"it began before":        {run("05:30", 60, "gpu", queue.Light), true},
		"it ended after":         {run("10:30", 60, "gpu", queue.Light), true},
		"it was over":            {run("05:00", 60, "gpu", queue.Light), false},
		"it came next":           {run("11:00", 60, "gpu", queue.Light), false},
		"next, by rounded times": {run("10:59", 60, "gpu", queue.Light), false},
		"another name":           {run("08:00", 60, "port", queue.Light), false},
		"no name":                {run("08:00", 60, "", queue.Alone), false},
		"itself":                 {render, false},
	} {
		assert.Equal(t, c.want, render.Beside(c.other), name)
		assert.Equal(t, c.want, c.other.Beside(render), name)
	}
	assert.False(t, run("08:00", 60, "", queue.Alone).Beside(run("08:00", 60, "", queue.Alone)), "runs without a name")
}
