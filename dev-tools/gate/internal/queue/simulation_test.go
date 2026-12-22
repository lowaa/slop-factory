package queue_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/dev-tools/gate/internal/queue"
)

// job is a run of a simulated day. Times are in minutes.
type job struct {
	name    string
	caller  string
	need    queue.Need
	arrives float64
	takes   float64
	expect  float64 // 0 where nobody knows
}

// machine plays jobs through the rules on a clock of its own.
type machine struct {
	rules   *queue.Rules
	started map[string]float64 // by the job's name, in minutes
}

const step = 0.25

func minutes(m float64) time.Duration { return time.Duration(m * float64(time.Minute)) }

// play runs the jobs until those named, or all of them, have started, checking
// the budget at every step.
func (m *machine) play(t *testing.T, jobs []job, until ...string) {
	t.Helper()
	m.started = map[string]float64{}
	entries, byName := []*queue.Entry{}, map[string]*job{}
	done := func() bool {
		for _, name := range until {
			if _, ok := m.started[name]; !ok {
				return false
			}
		}
		return len(until) > 0 || len(m.started) == len(jobs)
	}
	for at := 0.0; !done(); at += step {
		require.Less(t, at, 24*60.0, "every run starts")
		clock := now.Add(minutes(at))
		var live []*queue.Entry
		for _, e := range entries {
			if j := byName[e.Name]; !e.Running || at < m.started[j.name]+j.takes {
				live = append(live, e)
			}
		}
		entries = live
		for i := range jobs {
			if j := &jobs[i]; j.arrives <= at && j.arrives > at-step {
				e := &queue.Entry{Name: fmt.Sprintf("1-%06d", i), Caller: j.caller, Need: j.need, Since: clock, Length: minutes(j.expect)}
				byName[e.Name] = j
				entries = append(entries, e)
			}
		}
		for _, e := range entries {
			if e.Running {
				continue
			}
			if d := m.rules.Decide(e.Name, entries, clock); d.Start {
				e.Running, e.Passed, e.Since = true, d.Passes, clock
				m.started[byName[e.Name].name] = at
			}
		}
		used := queue.Need{}
		for _, e := range queue.Running(entries) {
			used.CPUs += e.Need.CPUs
			used.MemGB += e.Need.MemGB
		}
		require.LessOrEqual(t, used.CPUs, m.rules.Budget.CPUs+1e-6)
		require.LessOrEqual(t, used.MemGB, m.rules.Budget.MemGB+1e-6)
	}
}

func sixteenCores() *machine {
	return &machine{rules: &queue.Rules{Budget: queue.Need{CPUs: 16, MemGB: 40}, Pass: 5 * time.Minute, Hold: 10 * time.Minute}}
}

// incident is the case that asked for the hold limit and for fairness: two
// 85-minute runs whose arguments change each time, so their length isn't
// known, a third first in line, and eleven small checks behind it with four
// cores idle. They waited over 45 minutes.
func incident(third string, expect, checksExpect float64) []job {
	long := queue.Need{CPUs: 6, MemGB: 10}
	jobs := []job{
		{name: "long1", caller: "long", need: long, takes: 85, expect: expect},
		{name: "long2", caller: "long", need: long, takes: 85, expect: expect},
		{name: "third", caller: third, need: long, arrives: 1, takes: 85, expect: expect},
	}
	for i := range 11 {
		jobs = append(jobs, job{
			name: fmt.Sprintf("check%d", i), caller: fmt.Sprintf("t%d", i%4), arrives: float64(10 + i),
			need: queue.Need{CPUs: float64(2 + i%2), MemGB: 2}, takes: 3, expect: checksExpect,
		})
	}
	return jobs
}

func (m *machine) longestCheckWait() float64 {
	longest := 0.0
	for i := range 11 {
		longest = max(longest, m.started[fmt.Sprintf("check%d", i)]-float64(10+i))
	}
	return longest
}

func TestChecksGetThroughBehindLongRuns(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		third                string
		expect, checksExpect float64
		extra                float64 // minutes the third may add to a check's wait
	}{
		"the long runs are one caller's": {third: "long"},
		// It is due at 6 and lets go at 16; the first check comes at 10.
		"the third is another's":               {third: "other", extra: 6 + step},
		"the third is another's, known checks": {third: "other", checksExpect: 3, extra: 6 + step},
		// Only the first due run is protected, so while that is the third, one
		// check may pass another.
		"the third is another's, long runs say --expect": {third: "other", expect: 85, checksExpect: 3, extra: 3},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			jobs := incident(c.third, c.expect, c.checksExpect)
			// The checks queue for the four free cores in any case.
			alone := sixteenCores()
			alone.play(t, append(slices.Clone(jobs[:2]), jobs[3:]...))

			m := sixteenCores()
			m.play(t, jobs)
			assert.LessOrEqual(t, m.longestCheckWait(), alone.longestCheckWait()+c.extra)
			assert.LessOrEqual(t, m.started["third"], 85.0+3, "the third isn't starved for it")
		})
	}
}

// Without the hold limit and callers, the simulation shows what was seen.
func TestTheIncidentWithoutItsRules(t *testing.T) {
	t.Parallel()
	jobs := incident("", 0, 3)
	for i := range jobs {
		jobs[i].caller = ""
	}
	m := sixteenCores()
	m.rules.Hold = 24 * time.Hour
	m.play(t, jobs)
	assert.Greater(t, m.longestCheckWait(), 45.0)
}

// One caller queues long runs before another's big one. When the first long
// run ends its share goes to the big one, not to the next long run.
func TestACallerWithLongRunsDoesNotKeepTheMachine(t *testing.T) {
	t.Parallel()
	long := queue.Need{CPUs: 6, MemGB: 10}
	jobs := []job{
		{name: "long1", caller: "long", need: long, takes: 60},
		{name: "long2", caller: "long", need: long, takes: 85},
	}
	for i := range 4 {
		jobs = append(jobs, job{name: fmt.Sprintf("next%d", i), caller: "long", need: long, arrives: 1, takes: 85})
	}
	jobs = append(jobs, job{name: "big", caller: "other", need: queue.Need{CPUs: 10, MemGB: 10}, arrives: 2, takes: 5})

	m := sixteenCores()
	m.play(t, jobs)
	assert.Equal(t, 60.0, m.started["big"])
	assert.Equal(t, 65.0, m.started["next0"], "and then it is the long runs' turn again")
}

// A run that needs the whole machine, behind one of unknown length and before
// checks that never stop coming, a third of which outlast what was expected.
func TestTheFirstInLineIsNotStarved(t *testing.T) {
	t.Parallel()
	for seed := range uint64(10) {
		random := rand.New(rand.NewPCG(seed, 1)) // #nosec G404 -- a simulation
		jobs := []job{
			{name: "old", caller: "x", need: queue.Need{CPUs: 6, MemGB: 6}, takes: 50},
			{name: "all", caller: "y", need: queue.Need{CPUs: 16, MemGB: 40}, arrives: 1, takes: 5},
		}
		longest := 0.0
		for at := 2.0; at < 120; at += 1 {
			j := job{
				name: fmt.Sprintf("check%g", at), caller: fmt.Sprint(int(at) % 7), arrives: at,
				need: queue.Need{CPUs: float64(1 + random.IntN(8)), MemGB: 2}, takes: 1 + 11*random.Float64(),
			}
			longest = max(longest, j.takes)
			switch random.IntN(3) {
			case 0:
				j.expect = j.takes / 2
			case 1:
				j.expect = j.takes
			}
			jobs = append(jobs, j)
		}
		m := sixteenCores()
		m.play(t, jobs, "all")
		assert.LessOrEqual(t, m.started["all"], 50+longest+step, "seed %d: it waits for one passer at most", seed)
	}
}
