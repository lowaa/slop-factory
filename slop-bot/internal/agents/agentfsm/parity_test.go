package agentfsm

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// Parity with today's manager, path by path: the Activity leaf each outer
// path leaves the agent in, the events it records (type and payload), and
// its lease and merge-grant effects. The expected values, and the citation
// on each row, are the manager's before the machine ran it (its runner and
// attach code at ee921efa): the behaviour the machine was built to keep.
func TestParityWithTheManager(t *testing.T) {
	t.Parallel()
	attached := func(r *harnessRun) {
		r.fire(Attach{When: now(), Call: 7, Holder: "cli", Plan: PlanHandOver})
		r.fire(HarnessExited{Conv: r.conv()})
		r.fire(HandOverReady{When: now(), Gen: r.gen(GenAttach), Token: "tok"})
	}
	for name, c := range map[string]struct {
		cite    string
		setup   func(t testing.TB) *harnessRun
		path    func(r *harnessRun)
		leaf    State
		records []Record
		leases  []ReleaseLease
		revoke  bool
	}{
		"end by done": {
			cite:  "scheduler.go endForTicket and endReason; verbs.go end (revokeMerge, StateDone, EventFinished)",
			setup: working,
			path: func(r *harnessRun) {
				r.fire(End{When: now(), Forced: true, Reason: EndMarkedDone})
				r.fire(HarnessExited{Conv: r.conv()})
			},
			leaf: Done, records: []Record{{Type: api.EventFinished, Why: EndMarkedDone}}, revoke: true,
		},
		"end by cancelled": {
			cite:  "scheduler.go endForTicket and endReason (\"the ticket was cancelled\"); verbs.go end",
			setup: working,
			path: func(r *harnessRun) {
				r.fire(End{When: now(), Forced: true, Reason: EndCancelled})
				r.fire(HarnessExited{Conv: r.conv()})
			},
			leaf: Done, records: []Record{{Type: api.EventFinished, Why: EndCancelled}}, revoke: true,
		},
		"end by the agent's own done": {
			cite:  "verbs.go finish and end (\"the ticket is done\")",
			setup: working,
			path: func(r *harnessRun) {
				r.fire(Declare{When: now(), Decl: DeclDone, Summary: "s"})
				r.endTurn(harness.TurnCompleted, SettleFacts{})
				r.fire(Finished{When: now()})
				r.fire(HarnessExited{Conv: r.conv()})
			},
			leaf: Done, records: []Record{{Type: api.EventFinished, Why: EndFinished}}, revoke: true,
		},
		"crash": {
			cite:  "runner.go exitedWith (StateCrashed, tellUser, recovery; no event but the state's)",
			setup: working,
			path:  func(r *harnessRun) { r.fire(HarnessExited{Conv: r.conv(), Code: 1}) },
			leaf:  Crashed,
		},
		"hand-back resumed": {
			cite:  "attach.go HandBack (releaseHeld), handBack and resumeHandedBack (HandedBackPayload{Why, resumed}, StateStarting)",
			setup: working,
			path: func(r *harnessRun) {
				attached(r)
				r.fire(HandBack{When: now(), Call: 4, Holder: "cli", Why: "detached"})
				r.fire(Resumed{When: now(), Gen: r.gen(GenConv)})
			},
			leaf: Starting,
			records: []Record{
				{Type: api.EventAttaching, Holder: "cli"}, {Type: api.EventAttached, Holder: "cli"},
				{Type: api.EventHandedBack, Why: "detached", Outcome: OutcomeResumed},
			},
			leases: []ReleaseLease{{Holder: "cli"}},
		},
		"hand-back rejoined": {
			cite:  "join.go rejoin (HandedBackPayload{Why, resumed}, StateIdle between turns); attach.go HandBack (releaseHeld)",
			setup: func(t testing.TB) *harnessRun { return restored(t, withConv(newCtx()), Idle) },
			path: func(r *harnessRun) {
				r.fire(Attach{When: now(), Call: 5, Holder: "cli", Plan: PlanJoin, LeaseTaken: true})
				r.fire(HandBack{When: now(), Call: 4, Holder: "cli", Why: "detached"})
			},
			leaf: Idle,
			records: []Record{
				{Type: api.EventAttaching, Holder: "cli"}, {Type: api.EventAttached, Holder: "cli"},
				{Type: api.EventHandedBack, Why: "detached", Outcome: OutcomeResumed},
			},
			leases: []ReleaseLease{{Holder: "cli"}},
		},
		"hand-back finished": {
			cite:  "attach.go handBack (finish, HandedBackPayload{Why, finished}); verbs.go end (revokeMerge, EventFinished)",
			setup: working,
			path: func(r *harnessRun) {
				attached(r)
				r.fire(Declare{When: now(), Decl: DeclDone, Summary: "s"})
				r.fire(HandBack{When: now(), Call: 4, Holder: "cli", Why: "detached"})
				r.fire(Finished{When: now()})
			},
			leaf: Done,
			records: []Record{
				{Type: api.EventAttaching, Holder: "cli"}, {Type: api.EventAttached, Holder: "cli"},
				{Type: api.EventHandedBack, Why: "detached", Outcome: OutcomeFinished},
				{Type: api.EventFinished, Why: EndFinished},
			},
			leases: []ReleaseLease{{Holder: "cli"}}, revoke: true,
		},
		"park": {
			cite:  "parking.go park (setParked first, ParkedPayload{State}; the state is kept)",
			setup: func(t testing.TB) *harnessRun { return restored(t, withConv(newCtx()), WaitingUser) },
			path: func(r *harnessRun) {
				r.fire(ParkChosen{When: now()})
				r.fire(HarnessExited{Conv: r.conv()})
			},
			leaf:    WaitingUser,
			records: []Record{{Type: api.EventParked, State: state.StateWaitingUser}},
		},
		"attach": {
			cite:    "attach.go stopForAttach (EventAttaching{Holder, Now}) and takeOver (EventAttached{Holder, Now}, StateAttached)",
			setup:   working,
			path:    attached,
			leaf:    Attached,
			records: []Record{{Type: api.EventAttaching, Holder: "cli"}, {Type: api.EventAttached, Holder: "cli"}},
		},
		"attach and release": {
			cite:  "attach.go takeOver with NoResume (StateReleased, handOver.release, AttachReleasedPayload{Holder, Released})",
			setup: working,
			path: func(r *harnessRun) {
				r.fire(Attach{When: now(), Call: 7, Holder: "cli", Plan: PlanHandOver, NoResume: true})
				r.fire(HarnessExited{Conv: r.conv()})
				r.fire(HandOverReady{When: now(), Gen: r.gen(GenAttach)})
			},
			leaf:    Released,
			records: []Record{{Type: api.EventAttaching, Holder: "cli"}, {Type: api.EventAttached, Holder: "cli", Released: true}},
			leases:  []ReleaseLease{{Holder: "cli"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := c.setup(t)
			collect := &collector{r: r}
			collect.run(c.path)
			effects := collect.effects
			assert.Equal(t, c.leaf, r.leaf(), c.cite)
			assert.Equal(t, c.records, effectsOf[Record](effects), c.cite)
			assert.Equal(t, c.leases, effectsOf[ReleaseLease](effects), c.cite)
			assert.Equal(t, c.revoke, has[RevokeMerge](effects), c.cite)
		})
	}
}

// collector runs a path and keeps every effect it produced.
type collector struct {
	r       *harnessRun
	effects []Effect
}

func (c *collector) run(path func(r *harnessRun)) {
	c.r.onEffects = func(e []Effect) { c.effects = append(c.effects, e...) }
	defer func() { c.r.onEffects = nil }()
	path(c.r)
}
