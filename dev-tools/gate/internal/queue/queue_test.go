package queue_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/dev-tools/gate/internal/queue"
)

var (
	now   = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	rules = &queue.Rules{Budget: queue.Need{CPUs: 10, MemGB: 20}, Pass: 5 * time.Minute, Hold: 10 * time.Minute}
)

// run is an entry that started, or joined the line, ago minutes back.
func run(name string, cpus float64, ago int, change ...func(*queue.Entry)) *queue.Entry {
	e := &queue.Entry{Name: name, Need: queue.Need{CPUs: cpus, MemGB: 1}, Since: now.Add(-time.Duration(ago) * time.Minute)}
	for _, c := range change {
		c(e)
	}
	return e
}

func running(e *queue.Entry) { e.Running = true }
func passed(e *queue.Entry)  { e.Passed = true }
func takes(minutes int) func(*queue.Entry) {
	return func(e *queue.Entry) { e.Length = time.Duration(minutes) * time.Minute }
}
func mem(gb float64) func(*queue.Entry)   { return func(e *queue.Entry) { e.Need.MemGB = gb } }
func of(caller string) func(*queue.Entry) { return func(e *queue.Entry) { e.Caller = caller } }

func hold(name string) func(*queue.Entry) { return func(e *queue.Entry) { e.Hold = name } }

func light(name string) func(*queue.Entry) { return shares(name, queue.Light) }
func heavy(name string) func(*queue.Entry) { return shares(name, queue.Heavy) }
func shares(name string, as queue.Share) func(*queue.Entry) {
	return func(e *queue.Entry) { e.Hold, e.Share = name, as }
}

func TestDecide(t *testing.T) {
	start, passes, wait := queue.Decision{Start: true}, queue.Decision{Start: true, Passes: true}, queue.Decision{}
	// Each case asks about the run called 1-me.
	for name, c := range map[string]struct {
		entries []*queue.Entry
		want    queue.Decision
	}{
		"an empty machine":                       {[]*queue.Entry{run("1-me", 10, 0)}, start},
		"the budget exactly":                     {[]*queue.Entry{run("1-a", 7, 1, running), run("1-me", 3, 0)}, start},
		"tenths that add up to the budget":       {[]*queue.Entry{run("1-a", 9.7, 1, running), run("1-b", 0.1, 1, running), run("1-me", 0.2, 0)}, start},
		"a core over the budget":                 {[]*queue.Entry{run("1-a", 7, 1, running), run("1-me", 4, 0)}, wait},
		"memory over the budget":                 {[]*queue.Entry{run("1-a", 1, 1, running, mem(15)), run("1-me", 1, 0, mem(6))}, wait},
		"not in the ledger":                      {[]*queue.Entry{run("1-a", 1, 1)}, wait},
		"the first in line starts":               {[]*queue.Entry{run("1-me", 5, 60), run("1-z", 5, 50)}, start},
		"an older one is about to take the room": {[]*queue.Entry{run("1-a", 5, 1), run("1-me", 6, 0)}, wait},
		"an older one leaves room":               {[]*queue.Entry{run("1-a", 5, 1), run("1-me", 5, 0)}, start},
		"a small one passes a big one freely":    {[]*queue.Entry{run("1-a", 6, 9, running), run("1-big", 8, 5), run("1-me", 2, 0)}, start},
		"but not one that is due":                {[]*queue.Entry{run("1-a", 6, 9, running), run("1-big", 8, 6), run("1-me", 3, 0)}, wait},

		"passing a due run: done before it can start": {[]*queue.Entry{run("1-a", 5, 0, running, takes(20)), run("1-big", 8, 6), run("1-me", 3, 0, takes(20))}, passes},
		"passing a due run: not done by then":         {[]*queue.Entry{run("1-a", 5, 0, running, takes(20)), run("1-big", 8, 6), run("1-me", 3, 0, takes(21))}, wait},
		"passing a due run: length unknown":           {[]*queue.Entry{run("1-a", 5, 0, running, takes(20)), run("1-big", 8, 6), run("1-me", 3, 0)}, wait},
		"passing a due run: room beside it":           {[]*queue.Entry{run("1-a", 5, 0, running, takes(20)), run("1-big", 8, 6), run("1-me", 2, 0)}, passes},
		"passing a due run: the room is taken":        {[]*queue.Entry{run("1-a", 5, 0, running, takes(20)), run("1-b", 2, 0, running, takes(90)), run("1-big", 8, 6), run("1-me", 2, 0)}, wait},
		"passing a due run: nobody knows when it can": {[]*queue.Entry{run("1-a", 5, 0, running), run("1-big", 8, 6), run("1-me", 3, 0, takes(1))}, wait},
		"passing a due run: what runs is overdue too": {[]*queue.Entry{run("1-a", 5, 9, running, takes(8)), run("1-big", 8, 6), run("1-me", 3, 0, takes(1))}, wait},
		"it can start when the second of two ends": {[]*queue.Entry{
			run("1-a", 5, 0, running, takes(5)), run("1-b", 3, 0, running, takes(30)), run("1-big", 8, 6), run("1-me", 2, 0, takes(25)),
		}, passes},

		// Protecting 1-second as well as 1-first would leave two cores idle.
		"only the first due run is protected": {[]*queue.Entry{
			run("1-a", 5, 0, running, takes(20)), run("1-b1st", 8, 9), run("1-b2nd", 9, 8), run("1-me", 2, 0, takes(90)),
		}, passes},

		"nobody delays an urgent run": {[]*queue.Entry{run("1-a", 8, 9, running), run("0-u", 9, 0), run("1-me", 1, 0, takes(1))}, wait},
		"nor one that just came":      {[]*queue.Entry{run("1-a", 8, 9, running), run("0-u", 9, 0), run("1-me", 2, 60)}, wait},
		"however long it has waited":  {[]*queue.Entry{run("1-a", 8, 99, running), run("0-u", 9, 90), run("1-me", 2, 60)}, wait},
		"nor the second of two": {[]*queue.Entry{
			run("1-a", 5, 0, running, takes(20)), run("0-u", 8, 0), run("0-v", 9, 0), run("1-me", 2, 0, takes(90)),
		}, wait},

		// 1-big has waited 5 minutes, held others back for 10 more, and
		// nobody knows when 1-a ends.
		"held long enough: a short one passes":          {[]*queue.Entry{run("1-a", 5, 50, running), run("1-big", 8, 16), run("1-me", 3, 0, takes(10))}, passes},
		"held long enough: an unknown one passes":       {[]*queue.Entry{run("1-a", 5, 50, running), run("1-big", 8, 16), run("1-me", 3, 0)}, passes},
		"held long enough: a long one doesn't":          {[]*queue.Entry{run("1-a", 5, 50, running), run("1-big", 8, 16), run("1-me", 3, 0, takes(11))}, wait},
		"not held long enough":                          {[]*queue.Entry{run("1-a", 5, 50, running), run("1-big", 8, 15), run("1-me", 3, 0, takes(10))}, wait},
		"held long, but it can start soon":              {[]*queue.Entry{run("1-a", 5, 0, running, takes(9)), run("1-big", 8, 16), run("1-me", 3, 0, takes(10))}, wait},
		"held long, unknown, but it can start soon":     {[]*queue.Entry{run("1-a", 5, 0, running, takes(9)), run("1-big", 8, 16), run("1-me", 3, 0)}, wait},
		"only a run that passed it is in its way":       {[]*queue.Entry{run("1-late", 5, 50, running, passed), run("1-big", 8, 60), run("1-me", 3, 0)}, wait},
		"the run in its way passed another, not it":     {[]*queue.Entry{run("1-a", 5, 50, running, passed), run("1-big", 8, 16), run("1-me", 3, 0)}, passes},
		"a passer with minutes left leaves room to end": {[]*queue.Entry{run("1-late", 5, 0, running, passed, takes(9)), run("1-big", 8, 60), run("1-me", 3, 0, takes(9))}, passes},

		"its name is held":                          {[]*queue.Entry{run("1-a", 1, 9, running, hold("gpu")), run("1-me", 1, 9, hold("gpu"))}, wait},
		"another name is held":                      {[]*queue.Entry{run("1-a", 1, 9, running, hold("gpu")), run("1-me", 1, 9, hold("port"))}, start},
		"its name is free, the cores aren't":        {[]*queue.Entry{run("1-a", 9, 9, running), run("1-me", 2, 9, hold("gpu"))}, wait},
		"an older one is about to take its name":    {[]*queue.Entry{run("1-a", 1, 1, hold("gpu")), run("1-me", 1, 0, hold("gpu"))}, wait},
		"it takes the name past one that isn't due": {[]*queue.Entry{run("1-a", 6, 9, running), run("1-big", 8, 5, hold("gpu")), run("1-me", 2, 0, hold("gpu"))}, start},

		// 1-gpu could start but for its name, or lacks cores as well.
		"a due run waits only for its name": {[]*queue.Entry{
			run("1-a", 1, 9, running, hold("gpu")), run("1-gpu", 3, 6, hold("gpu")), run("1-me", 9, 0),
		}, passes},
		"a due run waits for its name and cores": {[]*queue.Entry{
			run("1-a", 5, 9, running, hold("gpu")), run("1-gpu", 8, 6, hold("gpu")), run("1-me", 5, 0),
		}, passes},
		"an urgent run waits only for its name": {[]*queue.Entry{
			run("1-a", 1, 9, running, hold("gpu")), run("0-gpu", 3, 6, hold("gpu")), run("1-me", 9, 0),
		}, passes},
		"its name is free again: it is protected": {[]*queue.Entry{
			run("1-a", 5, 9, running), run("1-gpu", 8, 6, hold("gpu")), run("1-me", 5, 0),
		}, wait},
		"the next due run is protected instead": {[]*queue.Entry{
			run("1-a", 5, 9, running, hold("gpu")), run("1-b-gpu", 3, 8, hold("gpu")), run("1-big", 8, 6), run("1-me", 3, 0),
		}, wait},
		"nobody takes a due run's name, though done in time": {[]*queue.Entry{
			run("1-a", 5, 0, running, takes(20)), run("1-gpu", 8, 6, hold("gpu")), run("1-me", 2, 0, takes(1), hold("gpu")),
		}, wait},
		"nor when it has held others back for long": {[]*queue.Entry{
			run("1-a", 5, 50, running), run("1-gpu", 8, 16, hold("gpu")), run("1-me", 2, 0, takes(1), hold("gpu")),
		}, wait},

		"a light run joins a heavy one":    {[]*queue.Entry{run("1-a", 1, 9, running, heavy("gpu")), run("1-me", 1, 0, light("gpu"))}, start},
		"a heavy run joins a light one":    {[]*queue.Entry{run("1-a", 1, 9, running, light("gpu")), run("1-me", 1, 0, heavy("gpu"))}, start},
		"two heavy runs don't share":       {[]*queue.Entry{run("1-a", 1, 9, running, heavy("gpu")), run("1-me", 1, 0, heavy("gpu"))}, wait},
		"two light runs don't share":       {[]*queue.Entry{run("1-a", 1, 9, running, light("gpu")), run("1-me", 1, 0, light("gpu"))}, wait},
		"nobody joins a run that is alone": {[]*queue.Entry{run("1-a", 1, 9, running, hold("gpu")), run("1-me", 1, 0, light("gpu"))}, wait},
		"nor does that join a light run":   {[]*queue.Entry{run("1-a", 1, 9, running, light("gpu")), run("1-me", 1, 0, hold("gpu"))}, wait},
		"nor a heavy one":                  {[]*queue.Entry{run("1-a", 1, 9, running, heavy("gpu")), run("1-me", 1, 0, hold("gpu"))}, wait},
		"a share this gate doesn't know is alone": {[]*queue.Entry{
			run("1-a", 1, 9, running, shares("gpu", "feather")), run("1-me", 1, 0, light("gpu")),
		}, wait},
		"two at once is the most": {[]*queue.Entry{
			run("1-a", 1, 9, running, heavy("gpu")), run("1-b", 1, 9, running, light("gpu")), run("1-me", 1, 0, light("gpu")),
		}, wait},
		"an older one is about to join": {[]*queue.Entry{
			run("1-a", 1, 9, running, heavy("gpu")), run("1-b", 1, 1, light("gpu")), run("1-me", 1, 0, light("gpu")),
		}, wait},
		"joining needs cores too": {[]*queue.Entry{run("1-a", 8, 9, running, heavy("gpu")), run("1-me", 3, 0, light("gpu"))}, wait},
		"it passes the heavy runs that wait for a heavy one": {[]*queue.Entry{
			run("1-a", 1, 9, running, heavy("gpu")), run("1-b", 1, 60, heavy("gpu")), run("1-me", 1, 0, light("gpu")),
		}, passes},

		// 1-b needs the name alone, and waits for 1-a to end.
		"joining past one that must be alone: done by then": {[]*queue.Entry{
			run("1-a", 1, 0, running, heavy("gpu"), takes(20)), run("1-b", 1, 0, hold("gpu")), run("1-me", 1, 0, light("gpu"), takes(20)),
		}, start},
		"joining past one that must be alone: not done by then": {[]*queue.Entry{
			run("1-a", 1, 0, running, heavy("gpu"), takes(20)), run("1-b", 1, 0, hold("gpu")), run("1-me", 1, 0, light("gpu"), takes(21)),
		}, wait},
		"joining past one that must be alone: length unknown": {[]*queue.Entry{
			run("1-a", 1, 0, running, heavy("gpu"), takes(20)), run("1-b", 1, 0, hold("gpu")), run("1-me", 1, 0, light("gpu")),
		}, wait},
		"joining past one that must be alone: nobody knows when it can start": {[]*queue.Entry{
			run("1-a", 1, 0, running, heavy("gpu")), run("1-b", 1, 0, hold("gpu")), run("1-me", 1, 0, light("gpu"), takes(1)),
		}, wait},
		"joining past one that wants another name": {[]*queue.Entry{
			run("1-a", 1, 0, running, heavy("gpu")), run("1-c", 1, 0, running, hold("port")), run("1-b", 1, 0, hold("port")), run("1-me", 1, 0, light("gpu")),
		}, start},
		"a heavy run joins past a heavy one that waits for cores": {[]*queue.Entry{
			run("1-a", 5, 0, running, light("gpu")), run("1-big", 8, 5, heavy("gpu")), run("1-me", 2, 0, heavy("gpu")),
		}, start},
		"a due run it can share with has no claim to the name": {[]*queue.Entry{
			run("1-a", 5, 0, running, takes(20)), run("1-big", 8, 6, light("gpu")), run("1-me", 2, 0, takes(1), heavy("gpu")),
		}, passes},
		"but not once that is due": {[]*queue.Entry{
			run("1-a", 5, 0, running, light("gpu"), takes(20)), run("1-big", 8, 6, heavy("gpu")), run("1-me", 2, 0, heavy("gpu"), takes(1)),
		}, wait},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, rules.Decide("1-me", c.entries, now))
		})
	}
}

func TestLineLetsOtherCallersGoFirst(t *testing.T) {
	t.Parallel()
	names := func(entries ...*queue.Entry) []string {
		var got []string
		for _, e := range rules.Line(entries) {
			got = append(got, e.Name)
		}
		return got
	}
	waiting := []*queue.Entry{run("1-1", 1, 9, of("a")), run("1-2", 1, 8, of("b")), run("1-3", 1, 7), run("0-4", 1, 6, of("a"))}

	assert.Equal(t, []string{"0-4", "1-1", "1-2", "1-3"}, names(waiting...), "oldest first, urgent ones before")
	assert.Equal(t, []string{"0-4", "1-1", "1-2", "1-3"}, names(append(waiting, run("1-0", 2.4, 9, running, of("a")))...),
		"a holds under a quarter")
	assert.Equal(t, []string{"0-4", "1-2", "1-3", "1-1"}, names(append(waiting, run("1-0", 2.5, 9, running, of("a")))...),
		"a holds a quarter of the cores")
	assert.Equal(t, []string{"0-4", "1-2", "1-3", "1-1"}, names(append(waiting, run("1-0", 1, 9, running, of("a"), mem(5)))...),
		"a holds a quarter of the memory")
	assert.Equal(t, []string{"0-4", "1-1", "1-2", "1-3"}, names(append(waiting, run("1-0", 9, 9, running))...),
		"runs of unknown callers aren't one caller")
}
