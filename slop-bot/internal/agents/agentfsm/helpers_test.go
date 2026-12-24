package agentfsm

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/lowaa/go-statechart"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
)

type machine = statechart.Machine[State, Kind, Event, *agentCtx, Effect]

var t0 = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

func now() When { return When{At: t0} }

// testPolicy is the configuration's defaults.
var testPolicy = Policy{Nudges: 3, Recoveries: 3, HeldRetry: 2 * time.Second, ParkGrace: 10 * time.Second, NetworkFirst: time.Minute, NetworkMax: 5 * time.Minute, EmptyTurnAfter: 2 * time.Minute}

func newCtx() *agentCtx {
	return &agentCtx{ID: "a-1", Ticket: "T-1", Policy: testPolicy,
		Caps: harness.Capabilities{OutlivesDaemon: true, Joinable: true}}
}

func mustDefinition(t testing.TB) *Definition {
	t.Helper()
	def, err := NewDefinition()
	require.NoError(t, err)
	return def
}

// genOf is name's current generation, or -1, which is never current.
func genOf(c *agentCtx, name GenName) int {
	if g, ok := c.Gens.Gen(name); ok {
		return g
	}
	return -1
}

// step is one committed microstep: its transitions, the Activity leaf
// before and after it, and what state.db would record of it.
type step struct {
	names    []string
	from, to State
	move     *Move
}

// harnessRun drives one machine in a test, recording each microstep.
type harnessRun struct {
	t     testing.TB
	def   *Definition
	m     *machine
	steps []step
	// onEffects, when set, is given each fire's effects.
	onEffects func([]Effect)
}

func (r *harnessRun) hook(_ context.Context, c *statechart.Commit[State, Event, *agentCtx]) error {
	from, _ := r.def.LeafIn(c.From, Activity)
	to, _ := r.def.LeafIn(c.To, Activity)
	mv, _ := MoveOf(r.def, c)
	names := make([]string, len(c.Taken))
	for i, tk := range c.Taken {
		names[i] = tk.Name
	}
	r.steps = append(r.steps, step{names: names, from: from, to: to, move: mv})
	return nil
}

// started is a new agent's machine, started.
func started(t testing.TB) (*harnessRun, []Effect) {
	t.Helper()
	r := &harnessRun{t: t, def: mustDefinition(t)}
	r.m = r.def.New(newCtx(), nil)
	r.m.OnCommit(r.hook)
	res, err := r.m.Start(context.Background(), Spawned{now()})
	require.NoError(t, err)
	r.steps = nil
	return r, res.Effects
}

// restored is a machine restored into leaves (the others regions' initial
// states filled in), with c as its context.
func restored(t testing.TB, c *agentCtx, leaves ...State) *harnessRun {
	t.Helper()
	r := &harnessRun{t: t, def: mustDefinition(t)}
	snap, err := r.def.Complete(&statechart.Snapshot[State]{Leaves: leaves})
	require.NoError(t, err)
	r.m, err = r.def.Restore(c, snap, nil)
	require.NoError(t, err)
	r.m.OnCommit(r.hook)
	return r
}

// fire fires ev and returns its effects, failing the test on an error. A
// delivery must be for the conversation running after it; its generation is
// then zeroed, so the tests compare deliveries as plain values.
func (r *harnessRun) fire(ev Event) []Effect {
	r.t.Helper()
	res, err := r.m.Fire(context.Background(), ev)
	require.NoError(r.t, err, "firing %T in %v", ev, r.m.Configuration())
	out := make([]Effect, len(res.Effects))
	for i, f := range res.Effects {
		switch e := f.(type) {
		case Deliver:
			require.Equal(r.t, r.gen(GenConv), e.Gen, "a delivery for the running conversation")
			f = Deliver{}
		case Nudge:
			require.Equal(r.t, r.gen(GenConv), e.Gen, "a nudge for the running conversation")
			f = Nudge{Count: e.Count}
		case Steer:
			require.Equal(r.t, r.gen(GenConv), e.Gen, "a steer into the running conversation")
			f = Steer{Yield: e.Yield}
		}
		out[i] = f
	}
	if r.onEffects != nil {
		r.onEffects(out)
	}
	return out
}

// firstConv is the stamp of the conversation withConv arms on a new
// context: the first generation issued.
func firstConv() Conv { return Conv{When: now(), Gen: 1} }

// conv is the stamp of the running conversation's events.
func (r *harnessRun) conv() Conv { return Conv{When: now(), Gen: genOf(r.m.Context(), GenConv)} }

func (r *harnessRun) gen(name GenName) int { return genOf(r.m.Context(), name) }

// leaf is the machine's Activity leaf.
func (r *harnessRun) leaf() State {
	l, ok := r.def.LeafIn(r.m.Snapshot(), Activity)
	require.True(r.t, ok)
	return l
}

// names are the transitions of every microstep since the last call.
func (r *harnessRun) names() []string {
	var out []string
	for _, s := range r.steps {
		out = append(out, s.names...)
	}
	r.steps = nil
	return out
}

// working is a started agent in a turn.
func working(t testing.TB) *harnessRun {
	t.Helper()
	r, _ := started(t)
	r.fire(TurnStarted{Conv: r.conv()})
	require.Equal(t, Working, r.leaf())
	r.names()
	return r
}

// shownTurn is working, in a turn that has shown it is one.
func shownTurn(t testing.TB) *harnessRun {
	t.Helper()
	r := working(t)
	r.fire(Progress{Conv: r.conv()})
	r.names()
	return r
}

// endTurn ends the running turn, and answers its facts' fetch with f.
func (r *harnessRun) endTurn(outcome harness.TurnOutcome, f SettleFacts) []Effect {
	r.t.Helper()
	effects := r.fire(TurnEnded{Conv: r.conv(), Outcome: outcome})
	f.When, f.Gen = now(), r.gen(GenSettle)
	return append(effects, r.fire(f)...)
}

// effectsOf are the effects of type E among effects.
func effectsOf[E Effect](effects []Effect) []E {
	var out []E
	for _, f := range effects {
		if e, ok := f.(E); ok {
			out = append(out, e)
		}
	}
	return out
}

func has[E Effect](effects []Effect) bool { return len(effectsOf[E](effects)) > 0 }

func describe(effects []Effect) string { return fmt.Sprintf("%#v", effects) }
