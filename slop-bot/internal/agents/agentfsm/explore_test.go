package agentfsm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/lowaa/go-statechart"
	"github.com/lowaa/go-statechart/charttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
)

// One exploration of the machine serves every test that reads it: it
// starts from a start and from a restore into each recorded state (a
// daemon restart), the mid-turn steer on for one seeded start and off for
// the rest; it
// checks the invariants in every configuration it reaches (invariant), and
// the properties of each microstep (observer); and it records every move of
// the Activity region, for the canMove port. Every commit it makes goes
// through moveHook, so the mapping to a state.db row is checked everywhere.

// seedHolder is the holder the explorations' attaches and hand-backs name.
const seedHolder = "h"

// exploration is what the shared run explores.
func exploration(t testing.TB, obs statechart.Observer[State, Event]) *charttest.Exploration[State, Event, *agentCtx, Effect] {
	leaves := make([]State, 0, len(persisted))
	for s := range persisted {
		leaves = append(leaves, s)
	}
	return &charttest.Exploration[State, Event, *agentCtx, Effect]{
		NewCtx:    newCtx,
		Start:     Spawned{now()},
		Key:       ctxKey,
		Events:    staticEvents(),
		EventsFor: genEvents,
		From:      seeds(t),
		Invariant: invariant,
		Observer:  obs,
		OnCommit:  moveHook(mustDefinition(t)),
		Reach: append(leaves, LifeLive, Attaching, Finishing, Parking, Parked, Stopping, EndUnderWay, Over,
			NoTurn, Turning, Settling),
	}
}

// seeds are a started agent with the harness's mid-turn steer on (Start
// gives one with it off), and a restore into each recorded state, as a
// restart restores them: an attached agent with its lease held, for its CLI
// to reconnect, and a dead one owed its recovery. The steer only picks a
// Tell's effect, so the started agents explore it both ways, and the
// restores, which would double the run, explore it off.
func seeds(t testing.TB) []charttest.Seed[State, *agentCtx] {
	def := mustDefinition(t)
	steering := newCtx()
	steering.Caps.MidTurnSteer = true
	m := def.New(steering, nil)
	_, err := m.Start(context.Background(), Spawned{now()})
	require.NoError(t, err)
	out := []charttest.Seed[State, *agentCtx]{{Snapshot: m.Snapshot(), Ctx: m.Context().Clone()}}
	for s := range persisted {
		c := newCtx()
		switch s {
		case Attached:
			c.Holder, c.Lease = seedHolder, true
		case Exited, Crashed:
			c.Recovering = true
		}
		snap, err := def.Complete(&statechart.Snapshot[State]{Leaves: []State{s}})
		require.NoError(t, err)
		out = append(out, charttest.Seed[State, *agentCtx]{Snapshot: snap, Ctx: c})
	}
	return out
}

// run is what the shared exploration found.
type run struct {
	report     *charttest.Report[State, Event]
	violations []string
	moves      map[move]bool
}

var (
	runOnce  sync.Once
	theRun   *run
	quickErr error
)

// exploreEnv turns the shared exploration on. It takes a few minutes under
// -race, so the default suite skips it and CI runs it as its own job
// (slop-bot-explore), as does the mutation run (mutation_baseline/env),
// whose agentfsm score rests on it.
const exploreEnv = "SLOP_BOT_EXPLORE"

// explored is the shared exploration's result, run once for all the tests
// that read it.
func explored(t testing.TB) *run {
	t.Helper()
	if os.Getenv(exploreEnv) != "1" {
		t.Skip("the exhaustive exploration runs only with " + exploreEnv + "=1")
	}
	runOnce.Do(func() {
		if testwait.Mutating() {
			if quickErr = quickTests(t); quickErr != nil {
				return
			}
		}
		def := mustDefinition(t)
		o := &observer{def: def, moves: map[move]bool{}}
		r := charttest.Exhaust(def, exploration(t, o))
		t.Logf("explored %d configurations, %d events", r.Configurations, r.Events)
		theRun = &run{report: r, violations: o.violations, moves: o.moves}
	})
	require.NoError(t, quickErr, "not explored: a quicker test fails")
	return theRun
}

// quickTests runs this package's tests without the exploration, in a process
// of their own. In a mutation run the exploration costs minutes a mutant, of
// hundreds, and most mutants fail one of these within a second: that is
// verdict enough. A process, because a test can't wait for the others: they
// run in parallel, and those that explore could hold every slot.
func quickTests(t testing.TB) error {
	t.Helper()
	cmd := exec.CommandContext(testwait.Step(t, "the tests that don't explore"), os.Args[0])
	cmd.Env = append(os.Environ(), exploreEnv+"=")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w\n%s", err, out)
	}
	return nil
}

// Every event in every configuration the agent can reach is handled:
// nothing panics, no two guards on a state pass together, no two regions
// conflict, nothing goes unhandled, and every state is reached.
func TestEveryEventIsHandledEverywhere(t *testing.T) {
	t.Parallel()
	r := explored(t)
	for _, p := range r.report.Problems {
		if !charttest.IsCheckFailure(p) {
			t.Errorf("%v (seed %d): event %#v in %v: %v", p.Kind, p.Seed, p.Event, leavesOf(p.Snapshot), p.Err)
		}
	}
	assert.Empty(t, r.report.Unvisited(exploration(t, nil).Reach), "states never visited")
}

// The invariants hold in every configuration reached, and the microstep
// properties of every step taken.
func TestTheInvariantsHoldEverywhere(t *testing.T) {
	t.Parallel()
	r := explored(t)
	shown := 0
	for _, p := range r.report.Problems {
		if charttest.IsCheckFailure(p) && shown < 10 {
			shown++
			t.Errorf("after %#v in %v: %v", p.Event, leavesOf(p.Snapshot), p.Err)
		}
	}
	for i, v := range r.violations {
		if i < 10 {
			t.Error(v)
		}
	}
}

// moveHook is the commit hook of every explored machine: MoveOf's row for a
// commit must agree with what the commit says, whatever the configuration.
func moveHook(def *Definition) statechart.CommitFunc[State, Event, *agentCtx] {
	return func(_ context.Context, c *Commit) error {
		mv, ok := MoveOf(def, c)
		leaf, hasLeaf := def.LeafIn(c.To, Activity)
		if ok != hasLeaf {
			return fmt.Errorf("MoveOf ok is %v with the Activity leaf %v", ok, hasLeaf)
		}
		if !ok {
			return nil
		}
		a := c.After
		says := Persisted{
			State: persisted[leaf], LimitWait: leaf == LimitWait, Decl: a.Decl, Summary: a.Summary, HoldsSlot: a.HoldsSlot,
			Nudges: a.Nudges, Recoveries: a.Recoveries, BlockedTold: a.BlockedTold, ParkedAt: a.ParkedAt,
			NetworkSince: a.NetworkSince, NetworkTries: a.NetworkTries, NetworkRetryAt: a.NetworkRetryAt,
		}
		if mv.Persisted != says {
			return fmt.Errorf("MoveOf persisted %+v, the commit's context says %+v", mv.Persisted, says)
		}
		if mv.Agent != c.After.ID || mv.Ticket != c.After.Ticket {
			return fmt.Errorf("MoveOf names %v/%v, the commit's agent is %v/%v", mv.Agent, mv.Ticket, c.After.ID, c.After.Ticket)
		}
		if was, _ := def.LeafIn(c.From, Activity); c.Start || was == leaf {
			if mv.Reason != "" || mv.GivenUp {
				return fmt.Errorf("MoveOf gives a reason %q for an Activity leaf that stayed %v", mv.Reason, leaf)
			}
			return nil
		}
		var names []string
		for _, tk := range c.Taken {
			if tk.Region == Activity {
				names = append(names, tk.Name)
			}
		}
		if len(names) != 1 {
			return fmt.Errorf("the Activity leaf moved to %v by %d Activity transitions, want one", leaf, len(names))
		}
		var details []string
		for _, n := range c.Notes {
			if n.Region == Activity {
				details = append(details, n.Text)
			}
		}
		want := names[0]
		switch {
		case len(details) == 0:
		// An end's notes are its whole reason ("the ticket is done").
		case want == nameEnded:
			want = strings.Join(details, ", ")
		default:
			want += ": " + strings.Join(details, ", ")
		}
		if mv.Reason != want {
			return fmt.Errorf("MoveOf reason %q, the Activity region's transition and notes say %q", mv.Reason, want)
		}
		if mv.GivenUp != (givenUp[names[0]] && persisted[leaf] == state.StateReleased) {
			return fmt.Errorf("MoveOf GivenUp is %v for %q into %v", mv.GivenUp, names[0], persisted[leaf])
		}
		return nil
	}
}

func leavesOf(s *statechart.Snapshot[State]) []State {
	if s == nil {
		return nil
	}
	return s.Leaves
}

// invariant is what must hold in every configuration the agent can reach.
// Each was a bug a review found by hand before it was written down here.
func invariant(in statechart.View[State], c *agentCtx) error {
	for _, check := range invariants {
		if err := check.holds(in, c); err != nil {
			return fmt.Errorf("%s: %w", check.name, err)
		}
	}
	return nil
}

type check struct {
	name  string
	holds func(in statechart.View[State], c *agentCtx) error
}

var invariants = []check{
	// A retry time restores the wait (Persisted), so one left behind would
	// make a wait of whatever the agent was idle for.
	{"a retry time is a network wait's", func(in statechart.View[State], c *agentCtx) error {
		if !c.NetworkRetryAt.IsZero() && !in.Is(NetworkWait) {
			return errors.New("one left from a wait that is over")
		}
		return nil
	}},
	{"an ended agent runs nothing", func(in statechart.View[State], c *agentCtx) error {
		switch {
		case !in.Is(Ended):
		// A resume that was under way as it ended is stopped as it lands.
		case convUp(c) && !c.Resuming:
			return errors.New("a conversation armed")
		case in.Is(Parked) || in.Is(Parking):
			return errors.New("still parked")
		case in.Is(Finishing):
			return errors.New("still finishing")
		case c.Lease:
			return errors.New("a lease still held")
		case c.Recovering:
			return errors.New("a recovery owed")
		}
		return nil
	}},
	{"a turn has a conversation", func(in statechart.View[State], c *agentCtx) error {
		if in.Is(Turning) && !convUp(c) {
			return errors.New("in a turn with none")
		}
		return nil
	}},
	{"every deferred call is owed exactly once", func(in statechart.View[State], c *agentCtx) error {
		pending := []CallID{}
		for _, p := range []CallID{c.Pending.Attach, c.Pending.HandBack} {
			if p != 0 {
				pending = append(pending, p)
			}
		}
		owed := slices.Sorted(slices.Values(c.Deferred))
		if !slices.Equal(owed, slices.Sorted(slices.Values(pending))) {
			return fmt.Errorf("owed %v, waiting %v: one was dropped or overwritten", owed, pending)
		}
		switch {
		case c.Pending.Attach != 0 && !in.Is(Attaching) && !c.HandingOver:
			return errors.New("an attach's call waits with no attach under way")
		case c.Pending.HandBack != 0 && !(in.Is(Attached) && (c.Resuming || c.HandBack != nil)):
			return errors.New("a hand-back's call waits with no hand-back under way")
		}
		return nil
	}},
	{"a lease taken is let go or carried into Attached", func(in statechart.View[State], c *agentCtx) error {
		if c.Lease && !c.HandingOver && !in.Is(Attached) {
			return errors.New("a lease held with no attach")
		}
		return nil
	}},
	{"an attached agent holds its lease", func(in statechart.View[State], c *agentCtx) error {
		// Resuming, finishing or stopping, the hand-back let it go, or a stop
		// keeps the agent attached for the next daemon to resume.
		if in.Is(Attached) && !c.Resuming && !c.Lease &&
			!in.Is(Finishing) && !in.Is(Stopping) && !in.Is(Ending) {
			return errors.New("attached with no lease")
		}
		return nil
	}},
	{"a dead agent is owed its recovery", func(in statechart.View[State], c *agentCtx) error {
		if in.Is(Dead) && !in.Is(Finishing) && !in.Is(Stopping) && !in.Is(Ending) && !c.Recovering && !c.Resuming {
			return errors.New("nothing will resume it")
		}
		return nil
	}},
}

// observer checks the properties of a microstep, which a configuration
// alone can't show, and records the Activity region's moves.
type observer struct {
	def        *Definition
	moves      map[move]bool
	violations []string
}

// outcomes are the effects' outcomes a held agent's Activity mustn't move
// on: a delivery's, a retry's, the repos sync's, and a settle.
var outcomes = map[Kind]bool{
	KindDelivered: true, KindDeliveryWaiting: true, KindDeliveryHeld: true, KindDeliveryUnsubmitted: true, KindDeliveryFailed: true,
	KindRedeliverDue: true, KindWorktreesSynced: true, KindSettle: true,
}

func (o *observer) Microstep(m *statechart.Microstep[State, Event]) {
	ev, from, to := m.Event, m.From, m.To
	transitions := make([]string, len(m.Taken))
	for i, tk := range m.Taken {
		transitions[i] = tk.Name
	}
	was, okFrom := o.def.LeafIn(from, Activity)
	is, okTo := o.def.LeafIn(to, Activity)
	if okFrom && okTo && was != is {
		o.moves[move{persisted[was], persisted[is]}] = true
	}
	fail := func(f string, args ...any) {
		o.violations = append(o.violations, fmt.Sprintf("%T in %v: ", ev, from.Leaves)+fmt.Sprintf(f, args...))
	}
	held := was == Attached || slices.Contains(from.Leaves, Attaching)
	if held && outcomes[ev.Kind()] && was != is {
		fail("an outcome moved a held agent to %v", is)
	}
	if hb, ok := ev.(HandBack); ok && !hb.Raised && hb.Holder != seedHolder && slices.ContainsFunc(transitions, func(n string) bool { return n != "hand-back refused" }) {
		fail("a hand-back from %q, not the holder, was taken: %v", hb.Holder, transitions)
	}
	stopping := slices.Contains(from.Leaves, Stopping) || slices.Contains(from.Leaves, EndUnderWay) || slices.Contains(from.Leaves, Over)
	if _, ok := ev.(Resume); ok && stopping && slices.Contains(transitions, "resuming") {
		fail("resumed into a stop")
	}
}

func (o *observer) Dropped(*statechart.Drop[State, Event]) {}

// A move the machine makes, between recorded states.
type move struct{ from, to state.AgentState }

func (m move) String() string { return fmt.Sprintf("%s -> %s", m.from, m.to) }
