// Package queue decides which waiting run may start. It is pure: the ledger
// says what is running and waiting, and the caller says what time it is.
package queue

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// callerShare is the part of the budget, in cores or memory, a caller's
// running runs may hold before its waiting ones line up behind other callers'.
const callerShare = 0.25

// never stands for the end of a run that isn't expected to end.
var never = time.Unix(1<<40, 0)

// Need is what a run reserves, or what a machine has to give.
type Need struct {
	CPUs  float64
	MemGB float64
}

func (n Need) String() string { return fmt.Sprintf("%g cores, %g GB", n.CPUs, n.MemGB) }

// Entry is a run in the ledger. Names sort urgent runs first, then oldest first.
type Entry struct {
	Name string
	Need Need
	// Hold names the thing it has to itself while it runs, or is "".
	Hold    string
	Running bool
	// Since is when it started, or when it joined the line if it is waiting.
	Since time.Time
	// Length is how long it should run, or 0 where that isn't known.
	Length time.Duration
	// Caller is whose run it is, or "" where that isn't known.
	Caller string
	// Passed is whether it started while a run ahead of it was due.
	Passed bool

	Note    string
	PID     int
	Dir     string
	Command string
}

// Urgent is whether it goes ahead of the runs that aren't.
func (e *Entry) Urgent() bool { return strings.HasPrefix(e.Name, "0-") }

// End is when a running entry should finish. It isn't known for a run of
// unknown length, or one that has outlasted its length.
func (e *Entry) End(now time.Time) (time.Time, bool) {
	end := e.Since.Add(e.Length)
	return end, e.Length > 0 && end.After(now)
}

// Rules is the machine's budget and how long a run waits before others stop
// passing it.
type Rules struct {
	Budget Need
	// Pass is how long smaller runs may pass a waiting one freely.
	Pass time.Duration
	// Hold is how much longer it may then hold them back while nobody knows
	// when it can start.
	Hold time.Duration
}

// Decision is whether a run may start, and whether it passes a due run by it.
type Decision struct {
	Start  bool
	Passes bool
}

// Decide says whether the waiting run called name may start now.
//
// Runs look one by one, in no order. So it goes through the line as if each
// run ahead that may start has: a run must not take the share an older one is
// about to, just because it looked first.
func (r *Rules) Decide(name string, entries []*Entry, now time.Time) Decision {
	running := Running(entries)
	var ahead []*Entry
	for _, e := range r.Line(entries) {
		d := r.decide(e, ahead, running, now)
		if e.Name == name {
			return d
		}
		if d.Start {
			started := *e
			started.Running, started.Passed, started.Since = true, d.Passes, now
			running = append(running, &started)
		} else {
			ahead = append(ahead, e)
		}
	}
	return Decision{}
}

func (r *Rules) decide(me *Entry, ahead, running []*Entry, now time.Time) Decision {
	if held(me.Hold, running) || !r.fit(me.Need, running) {
		return Decision{}
	}
	// While another run has its name, one ahead can't use the cores it would
	// be protecting.
	able := slices.DeleteFunc(slices.Clone(ahead), func(e *Entry) bool { return held(e.Hold, running) })
	for _, e := range r.protected(able, now) {
		if r.delays(me, e, running, now) {
			return Decision{}
		}
	}
	return Decision{Start: true, Passes: len(r.protected(ahead, now)) > 0}
}

// held is whether a running run has the name.
func held(name string, running []*Entry) bool {
	return name != "" && slices.ContainsFunc(running, func(e *Entry) bool { return e.Hold == name })
}

// protected is the runs ahead that nobody may delay: every urgent one, else
// the first that is due. The rest are held up behind that one, and protecting
// them too would leave cores idle. Each gets its turn.
func (r *Rules) protected(ahead []*Entry, now time.Time) []*Entry {
	var urgent, due []*Entry
	for _, e := range ahead {
		if e.Urgent() {
			urgent = append(urgent, e)
		}
		if now.Sub(e.Since) > r.Pass {
			due = append(due, e)
		}
	}
	if len(urgent) > 0 {
		return urgent
	}
	return due[:min(1, len(due))]
}

// Running is the entries that have started.
func Running(entries []*Entry) []*Entry {
	var running []*Entry
	for _, e := range entries {
		if e.Running {
			running = append(running, e)
		}
	}
	return running
}

// Line is the waiting runs, first in line first: urgent ones, then those of
// callers that hold little of the machine, then the rest, each oldest first.
// Without the middle rule, one caller queueing several long runs would hold
// the front of the line and most of the machine until they were all done.
func (r *Rules) Line(entries []*Entry) []*Entry {
	held := map[string]Need{}
	var line []*Entry
	for _, e := range entries {
		if e.Running {
			n := held[e.Caller]
			held[e.Caller] = Need{n.CPUs + e.Need.CPUs, n.MemGB + e.Need.MemGB}
		} else {
			line = append(line, e)
		}
	}
	rank := func(e *Entry) int {
		n := held[e.Caller]
		switch {
		case e.Urgent():
			return 0
		case e.Caller != "" && (n.CPUs >= callerShare*r.Budget.CPUs || n.MemGB >= callerShare*r.Budget.MemGB):
			return 2
		}
		return 1
	}
	slices.SortFunc(line, func(a, b *Entry) int {
		if d := rank(a) - rank(b); d != 0 {
			return d
		}
		return strings.Compare(a.Name, b.Name)
	})
	return line
}

// delays is whether starting me now could make ahead, a waiting run, start
// later than it would have.
func (r *Rules) delays(me, ahead *Entry, running []*Entry, now time.Time) bool {
	// Not even a run that would be done in time may take the name ahead wants.
	// Nothing protects ahead while the name is taken, so longer runs could take
	// its cores meanwhile, again and again.
	if me.Hold != "" && me.Hold == ahead.Hold {
		return true
	}
	// Where a run's length isn't known, both guesses err towards yes: it is
	// about to end when working out how soon ahead could start, and never
	// ends when working out what is left beside it.
	soonest := r.startOf(ahead, running, now, func(*Entry) time.Time { return now })
	if me.Length > 0 && !now.Add(me.Length).After(soonest) {
		return false
	}
	var beside []*Entry
	for _, e := range running {
		if end, known := e.End(now); !known || end.After(soonest) {
			beside = append(beside, e)
		}
	}
	if r.fit(me.Need, append(beside, ahead)) {
		return false
	}
	if ahead.Urgent() || now.Sub(ahead.Since) <= r.Pass+r.Hold {
		return true
	}
	return !r.maySlipPast(me, ahead, running, now)
}

// maySlipPast is whether me may start although it could delay ahead, which
// has held others back for long enough on the guess that a run of unknown
// length is about to end. Now the guess is that it isn't.
//
// Runs that passed ahead are still about to end, by this guess: otherwise
// each could justify the next, and ahead might never start. So once only they
// are in its way nobody passes, and it waits at most for the longest of them.
func (r *Rules) maySlipPast(me, ahead *Entry, running []*Entry, now time.Time) bool {
	start := r.startOf(ahead, running, now, func(e *Entry) time.Time {
		if e.Passed && e.Name > ahead.Name {
			return now
		}
		return never
	})
	if me.Length == 0 {
		return start.Equal(never)
	}
	return me.Length <= r.Hold && !now.Add(me.Length).After(start)
}

// startOf is when a waiting run could start if nobody passed it, with a guess
// for when the runs whose end isn't known finish.
func (r *Rules) startOf(waiting *Entry, running []*Entry, now time.Time, guess func(*Entry) time.Time) time.Time {
	ends := make(map[*Entry]time.Time, len(running))
	for _, e := range running {
		end, known := e.End(now)
		if !known {
			end = guess(e)
		}
		ends[e] = end
	}
	left := slices.SortedStableFunc(slices.Values(running), func(a, b *Entry) int { return ends[a].Compare(ends[b]) })
	start := now
	for len(left) > 0 && !r.fit(waiting.Need, left) {
		start, left = ends[left[0]], left[1:]
	}
	return start
}

// fit is whether need fits in the budget beside others.
func (r *Rules) fit(need Need, others []*Entry) bool {
	// Sums of tenths land a hair over what they should be.
	const slack = 1e-9
	for _, e := range others {
		need.CPUs += e.Need.CPUs
		need.MemGB += e.Need.MemGB
	}
	return need.CPUs <= r.Budget.CPUs+slack && need.MemGB <= r.Budget.MemGB+slack
}
