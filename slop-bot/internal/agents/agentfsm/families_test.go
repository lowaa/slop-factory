package agentfsm

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

// One table test per transition family: each case drives a machine from a
// start, or a restore, to the state the case is about, fires its event, and
// checks where every region lands, the recorded reasons and the effects.

func TestStartPumpsTheConversation(t *testing.T) {
	t.Parallel()
	r, effects := started(t)
	assert.ElementsMatch(t, []State{Starting, LifeLive, NoTurn}, r.m.Configuration())
	pumps := effectsOf[PumpConv](effects)
	require.Len(t, pumps, 1)
	assert.Equal(t, r.gen(GenConv), pumps[0].Gen)
	assert.Equal(t, t0, r.m.Context().Since)
}

func TestTurns(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		setup  func(t testing.TB) *harnessRun
		ev     func(r *harnessRun) Event
		leaf   State
		turn   State
		reason []string
	}{
		"a turn on an open ticket is working": {
			setup: func(t testing.TB) *harnessRun { r, _ := started(t); return r },
			ev:    func(r *harnessRun) Event { return TurnStarted{Conv: r.conv()} },
			leaf:  Working, turn: Turning, reason: []string{"turn started", "turn started"},
		},
		// The work itself waits for the person's decision.
		"a turn on a ticket in discussion is refining": {
			setup: func(t testing.TB) *harnessRun {
				return restored(t, withConv(newCtx()), Discussion)
			},
			ev:   func(r *harnessRun) Event { return TurnStarted{Conv: r.conv(), Refining: true} },
			leaf: Refining, turn: Turning, reason: []string{"turn started", "turn started"},
		},
		"a stale conversation's turn is dropped": {
			setup: func(t testing.TB) *harnessRun { r, _ := started(t); return r },
			ev:    func(r *harnessRun) Event { return TurnStarted{Conv: Conv{When: now(), Gen: r.gen(GenConv) + 1}} },
			leaf:  Starting, turn: NoTurn,
		},
		"a person's turn leaves the agent attached": {
			setup: func(t testing.TB) *harnessRun { return joined(t) },
			ev:    func(r *harnessRun) Event { return TurnStarted{Conv: r.conv()} },
			leaf:  Attached, turn: Turning, reason: []string{"turn started"},
		},
		// Shown stalled, it would stay so for the rest of a turn going fine.
		"a stalled agent showing life is busy again": {
			setup: func(t testing.TB) *harnessRun {
				r := working(t)
				r.fire(StallDue{When: now(), After: 15 * time.Minute})
				require.Equal(t, Stalled, r.leaf())
				r.names()
				return r
			},
			ev:   func(r *harnessRun) Event { return Progress{Conv: r.conv(), Refining: true} },
			leaf: Refining, turn: Turning, reason: []string{"active again"},
		},
		"a waiting agent's progress changes nothing": {
			setup: func(t testing.TB) *harnessRun { return restored(t, withConv(newCtx()), WaitingUser) },
			ev:    func(r *harnessRun) Event { return Progress{Conv: r.conv()} },
			leaf:  WaitingUser, turn: NoTurn,
		},
		"a quiet turn stalls": {
			setup: working,
			ev:    func(*harnessRun) Event { return StallDue{When: now(), After: time.Minute} },
			leaf:  Stalled, turn: Turning, reason: []string{"no activity"},
		},
		"a quiet attached agent isn't stalled": {
			setup: joined,
			ev:    func(*harnessRun) Event { return StallDue{When: now()} },
			leaf:  Attached, turn: NoTurn,
		},
		"a quiet agent between turns isn't stalled": {
			setup: func(t testing.TB) *harnessRun { return restored(t, withConv(newCtx()), Idle) },
			ev:    func(*harnessRun) Event { return StallDue{When: now()} },
			leaf:  Idle, turn: NoTurn,
		},
		"a person's turn ending settles nothing": {
			setup: func(t testing.TB) *harnessRun {
				r := joined(t)
				r.fire(TurnStarted{Conv: r.conv()})
				r.names()
				return r
			},
			ev:   func(r *harnessRun) Event { return TurnEnded{Conv: r.conv(), Outcome: harness.TurnCompleted} },
			leaf: Attached, turn: NoTurn, reason: []string{"person's turn ended"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := c.setup(t)
			r.names()
			r.fire(c.ev(r))
			assert.Equal(t, c.leaf, r.leaf())
			assert.True(t, r.m.Is(c.turn), "in %v", r.m.Configuration())
			assert.Equal(t, c.reason, r.names())
		})
	}
}

func TestATurnStartClearsAPersonIn(t *testing.T) {
	t.Parallel()
	c := withConv(newCtx())
	c.PersonIn = true
	r := restored(t, c, Idle)
	r.fire(TurnStarted{Conv: r.conv()})
	assert.False(t, r.m.Context().PersonIn)
}

// withConv is c with a conversation running.
func withConv(c *agentCtx) *agentCtx {
	c.Gens.Arm(GenConv)
	return c
}

// joined is an agent a person joined in its TUI session.
func joined(t testing.TB) *harnessRun {
	t.Helper()
	r, _ := started(t)
	effects := r.fire(Attach{When: now(), Call: 5, Holder: "h", Plan: PlanJoin, LeaseTaken: true})
	require.Equal(t, Attached, r.leaf())
	require.Contains(t, effects, Effect(Reply{Call: 5, Value: AttachDone{Join: true}}))
	r.names()
	return r
}

// The settle tries its branches in priority order. Each case has the facts
// of every later branch too, so a branch tried too late is caught.
func TestSettleTriesItsBranchesInOrder(t *testing.T) {
	t.Parallel()
	all := Settle{SettleFacts{When: now(), Pending: true, OpenAsks: true, Discussion: true, Blockers: true,
		Outcome: harness.TurnInterrupted}}
	for _, c := range []struct {
		branch settleBranch
		peel   func(c *agentCtx, ev *Settle) // what the earlier branches need taken away
		lc     State
	}{
		{settleAttached, func(*agentCtx, *Settle) {}, LifeLive},
		{settleFinish, func(*agentCtx, *Settle) {}, LifeLive},
		{settleQuiet, func(c *agentCtx, _ *Settle) { c.Decl = DeclMerge }, Stopping},
		{settleLimit, func(c *agentCtx, ev *Settle) {
			c.Decl, ev.Outcome, ev.Cause = DeclNone, harness.TurnFailed, harness.FailureLimit
		}, LifeLive},
		{settleNetwork, func(c *agentCtx, ev *Settle) {
			c.Decl, ev.Outcome, ev.Cause = DeclNone, harness.TurnFailed, harness.FailureNetwork
		}, LifeLive},
		{settleDeliver, func(c *agentCtx, _ *Settle) { c.Decl = DeclMerge }, LifeLive},
		{settleAsked, func(c *agentCtx, ev *Settle) { c.Decl, ev.Pending = DeclMerge, false }, LifeLive},
		{settleDiscussion, func(c *agentCtx, ev *Settle) { c.Decl, ev.Pending, ev.OpenAsks = DeclMerge, false, false }, LifeLive},
		{settleMerge, func(c *agentCtx, ev *Settle) {
			c.Decl, ev.Pending, ev.OpenAsks, ev.Discussion = DeclMerge, false, false, false
		}, LifeLive},
		{settleInterrupted, func(c *agentCtx, ev *Settle) {
			c.Decl, ev.Pending, ev.OpenAsks, ev.Discussion = DeclNone, false, false, false
		}, LifeLive},
		{settleFailed, func(c *agentCtx, ev *Settle) {
			c.Decl = DeclNone
			ev.Pending, ev.OpenAsks, ev.Discussion, ev.Outcome = false, false, false, harness.TurnFailed
		}, LifeLive},
		{settleBlocked, func(c *agentCtx, ev *Settle) {
			c.Decl = DeclNone
			ev.Pending, ev.OpenAsks, ev.Discussion, ev.Outcome = false, false, false, harness.TurnCompleted
		}, LifeLive},
		{settleNudgedOut, func(c *agentCtx, ev *Settle) {
			c.Decl = DeclNone
			ev.Pending, ev.OpenAsks, ev.Discussion, ev.Outcome, ev.Blockers = false, false, false, harness.TurnCompleted, false
		}, LifeLive},
		{settleNudge, func(c *agentCtx, ev *Settle) {
			c.Decl, c.Nudges = DeclNone, 0
			ev.Pending, ev.OpenAsks, ev.Discussion, ev.Outcome, ev.Blockers = false, false, false, harness.TurnCompleted, false
		}, LifeLive},
	} {
		ctx, ev := withConv(newCtx()), all
		ctx.Decl, ctx.Nudges = DeclDone, 9
		c.peel(ctx, &ev)
		activity := Working
		if c.branch == settleAttached {
			activity = Attached
		}
		r := restored(t, ctx, activity, c.lc)
		assert.Equal(t, c.branch, classifySettle(ctx, ev, r.m), "branch %d", c.branch)
	}
}

func TestSettle(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		decl    Declared
		outcome harness.TurnOutcome
		facts   SettleFacts
		nudges  int
		leaf    State
		reason  string
		effect  Effect
	}{
		"an open ask waits for the user":    {facts: SettleFacts{OpenAsks: true}, leaf: WaitingUser, reason: "asked the user"},
		"a discussion waits":                {facts: SettleFacts{Discussion: true}, leaf: Discussion, reason: "raised a discussion"},
		"a declared merge waits":            {decl: DeclMerge, leaf: WaitingMerge, reason: "ready to merge"},
		"an interrupt waits for the person": {outcome: harness.TurnInterrupted, leaf: Idle, reason: "interrupted"},
		"a failed turn stalls, and says so": {outcome: harness.TurnFailed, leaf: Stalled, reason: "turn failed",
			effect: TellUser{Note: UserTurnFailed, Detail: "bad"}},
		"blockers wait":                       {facts: SettleFacts{Blockers: true}, leaf: Idle, reason: "waiting on its ticket's blockers"},
		"no reason is nudged":                 {leaf: Idle, reason: "nudged", effect: Nudge{Count: 1}},
		"the last nudge allowed still nudges": {nudges: testPolicy.Nudges - 1, leaf: Idle, reason: "nudged", effect: Nudge{Count: testPolicy.Nudges}},
		"too many nudges stall":               {nudges: testPolicy.Nudges, leaf: Stalled, reason: "stopped too many times without saying why", effect: TellUser{Note: UserNudgedOut}},
		"pending messages go next":            {facts: SettleFacts{Pending: true, OpenAsks: true}, leaf: Working, reason: "messages pending", effect: Deliver{}},
		"a done declared finishes":            {decl: DeclDone, facts: SettleFacts{OpenAsks: true}, leaf: Working, reason: "declared done", effect: Finish{Summary: "sum"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := working(t)
			r.m.Context().Nudges = c.nudges
			r.fire(Declare{When: now(), Decl: c.decl, Summary: "sum"})
			r.names()
			outcome := c.outcome
			if outcome == "" {
				outcome = harness.TurnCompleted
			}
			c.facts.Outcome, c.facts.Text = outcome, "bad"
			effects := r.endTurn(outcome, c.facts)
			assert.Equal(t, c.leaf, r.leaf())
			assert.True(t, r.m.Is(NoTurn))
			assert.Equal(t, []string{"turn ended", "settled", c.reason}, r.names()[:3])
			if c.effect != nil {
				assert.Contains(t, effects, c.effect, describe(effects))
			}
			if c.decl != DeclDone && !c.facts.Pending {
				assert.Equal(t, DeclNone, r.m.Context().Decl, "consumed")
			}
		})
	}
}

// A turn's end while the done is carried out finishes nothing twice: the
// first Finish's outcome decides.
func TestATurnEndWhileFinishingFinishesOnce(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.fire(Declare{When: now(), Decl: DeclDone, Summary: "sum"})
	r.endTurn(harness.TurnCompleted, SettleFacts{})
	require.True(t, r.m.Is(Finishing))
	r.fire(TurnStarted{Conv: r.conv()})
	effects := r.endTurn(harness.TurnCompleted, SettleFacts{})
	assert.False(t, has[Finish](effects), describe(effects))
}

func TestADoneDeclaredFinishesTheAgent(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.fire(Declare{When: now(), Decl: DeclDone, Summary: "sum"})
	r.endTurn(harness.TurnCompleted, SettleFacts{})
	assert.True(t, r.m.Is(Finishing))
	effects := r.fire(Finished{When: now()})
	assert.True(t, r.m.Is(Ending))
	assert.Contains(t, effects, Effect(StopConv{Ending: true}))
	effects = r.fire(HarnessExited{Conv: r.conv()})
	assert.Equal(t, Done, r.leaf())
	assert.Contains(t, effects, Effect(Cleanup{}))
	assert.Contains(t, effects, Effect(Record{Type: api.EventFinished, Why: EndFinished}))
}

func TestADoneThatFailsCarriesOn(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.fire(Declare{When: now(), Decl: DeclDone, Summary: "sum"})
	r.endTurn(harness.TurnCompleted, SettleFacts{})
	r.names()
	effects := r.fire(FinishFailed{When: now(), Err: "no"})
	assert.True(t, r.m.Is(LifeLive))
	assert.Equal(t, DeclNone, r.m.Context().Decl)
	assert.Contains(t, effects, Effect(Notify{Notice: NoticeDoneFailed, Detail: "no"}))
	assert.Contains(t, effects, Effect(Deliver{}), "the notice goes as the next turn")
}

// A message that lands while the facts are fetched may have missed their
// read: the settle delivers it rather than nudging.
func TestAMessageWhileSettlingIsDelivered(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.fire(TurnEnded{Conv: r.conv(), Outcome: harness.TurnCompleted})
	require.True(t, r.m.Is(Settling))
	r.fire(Tell{When: now()})
	effects := r.fire(SettleFacts{When: now(), Gen: r.gen(GenSettle)})
	assert.Contains(t, effects, Effect(Deliver{}))
	assert.False(t, has[Nudge](effects))
	assert.False(t, r.m.Context().Waiting)
}

func TestAStaleSettleIsDropped(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.fire(TurnEnded{Conv: r.conv(), Outcome: harness.TurnCompleted})
	stale := r.gen(GenSettle)
	r.fire(TurnStarted{Conv: r.conv()}) // a new turn overtakes the settle
	assert.True(t, r.m.Is(Turning))
	effects := r.fire(SettleFacts{When: now(), Gen: stale})
	assert.Empty(t, effects)
	assert.Equal(t, Working, r.leaf())
}

// An exit while the facts are fetched wins: the settle that follows finds
// nothing to do.
func TestAnExitWhileSettlingWins(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.fire(TurnEnded{Conv: r.conv(), Outcome: harness.TurnCompleted})
	settle := r.gen(GenSettle)
	r.fire(HarnessExited{Conv: r.conv(), Code: 2})
	assert.Equal(t, Crashed, r.leaf())
	assert.True(t, r.m.Is(NoTurn))
	assert.Empty(t, r.fire(SettleFacts{When: now(), Gen: settle}))
	assert.Equal(t, Crashed, r.leaf())
}

func TestExits(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		setup  func(t testing.TB) *harnessRun
		code   int
		leaf   State
		reason []string
		effect Effect
	}{
		"a clean exit": {setup: func(t testing.TB) *harnessRun { return working(t) }, leaf: Exited,
			reason: []string{"exit 0", "conversation gone"}, effect: Recover{}},
		"a crash": {setup: func(t testing.TB) *harnessRun { return working(t) }, code: 1, leaf: Crashed,
			reason: []string{"exit non-zero", "conversation gone"}, effect: TellUser{Note: UserExited, Detail: "1"}},
		"a draining agent's exit is expected": {setup: func(t testing.TB) *harnessRun {
			r := working(t)
			r.fire(StopBegun{When: now()})
			return r
		}, leaf: Working, reason: []string{"conversation gone"}, effect: Requeue{}},
		"a joined session the person quit stays attached": {setup: func(t testing.TB) *harnessRun { return joined(t) },
			code: 3, leaf: Attached, reason: []string{"joined exit", "conversation gone"}, effect: Record{Type: api.EventJoinedExit, Exit: 3}},
		"an ending agent's exit ends it": {setup: func(t testing.TB) *harnessRun {
			r := working(t)
			r.fire(End{When: now(), Forced: true})
			return r
		}, leaf: Done, reason: []string{"ended", "conversation gone"}, effect: Cleanup{}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := c.setup(t)
			r.names()
			effects := r.fire(HarnessExited{Conv: r.conv(), Code: c.code})
			assert.Equal(t, c.leaf, r.leaf())
			assert.Equal(t, c.reason, r.names())
			assert.Contains(t, effects, c.effect, describe(effects))
			assert.False(t, convUp(r.m.Context()))
		})
	}
}

func TestAStaleExitIsDropped(t *testing.T) {
	t.Parallel()
	r := working(t)
	effects := r.fire(HarnessExited{Conv: Conv{When: now(), Gen: r.gen(GenConv) - 1}, Code: 1})
	assert.Empty(t, effects)
	assert.Equal(t, Working, r.leaf())
}

// A person quitting the harness in a session they joined ends their tmux
// client, and so the hand-back, as the session goes: the hand-back can
// reach the machine ahead of the harness's exit, and resume. The exit, of
// the conversation the resume replaces, is still the joined session's, and
// recorded as such. Any later one of that conversation is stale.
func TestAJoinedExitOvertakenByItsHandBackIsStillRecorded(t *testing.T) {
	t.Parallel()
	r := joined(t)
	quit := r.conv()
	r.fire(HandBack{When: now(), Call: 4, Holder: "h", SessionGone: true})
	require.True(t, r.m.Context().Resuming)
	r.names()

	effects := r.fire(HarnessExited{Conv: quit, Code: 3})
	assert.Equal(t, []string{"joined exit"}, r.names())
	assert.Equal(t, []Effect{Record{Type: api.EventJoinedExit, Exit: 3}}, effects)
	assert.Equal(t, Attached, r.leaf())
	assert.True(t, r.m.Context().Resuming, "the resume goes on")

	assert.Empty(t, r.fire(HarnessExited{Conv: quit, Code: 3}), "recorded once")
}

// Only the joined session's own exit is: one from an earlier conversation
// is stale, as is any exit while a hand-over's resume is under way.
func TestAStaleExitDuringAHandBacksResumeIsDropped(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		setup func(t testing.TB) *harnessRun
		gen   func(r *harnessRun) int
	}{
		"older than the joined session's": {setup: joined, gen: func(r *harnessRun) int { return r.gen(GenConv) - 1 }},
		"a hand-over's":                   {setup: handedOverRun, gen: func(r *harnessRun) int { return r.gen(GenConv) }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := c.setup(t)
			gen := c.gen(r)
			r.fire(HandBack{When: now(), Call: 4, Holder: r.m.Context().Holder, SessionGone: true})
			require.True(t, r.m.Context().Resuming)
			assert.Empty(t, r.fire(HarnessExited{Conv: Conv{When: now(), Gen: gen}, Code: 3}))
		})
	}
}

func TestAHandOverAttach(t *testing.T) {
	t.Parallel()
	r := working(t)
	effects := r.fire(Attach{When: now(), Call: 7, Holder: "cli", Now: true, Plan: PlanHandOver})
	assert.True(t, r.m.Is(Attaching))
	assert.Equal(t, Working, r.leaf(), "attached only once handed over")
	assert.Subset(t, effects, []Effect{Dequeue{}, Interrupt{}, StopConv{}, Defer{Call: 7}})

	// The turn's end starts nothing: it is quiet.
	effects = r.endTurn(harness.TurnCompleted, SettleFacts{Pending: true})
	assert.NotContains(t, effects, Effect(Deliver{}))

	effects = r.fire(HarnessExited{Conv: r.conv()})
	assert.Equal(t, Working, r.leaf(), "the exit was expected")
	assert.Contains(t, effects, Effect(HandOver{Gen: r.gen(GenAttach), Holder: "cli", Rotate: true}))
	r.names()

	effects = r.fire(HandOverReady{When: now(), Gen: r.gen(GenAttach)})
	assert.Equal(t, Attached, r.leaf())
	assert.True(t, r.m.Is(LifeLive))
	assert.Contains(t, effects, Effect(Reply{Call: 7, Value: AttachDone{}}))
	assert.Equal(t, []string{"attached", "handed over"}, r.names())
}

func TestAnAttachReleasingTheAgent(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.fire(Attach{When: now(), Call: 7, Holder: "cli", NoResume: true, Plan: PlanHandOver})
	r.fire(HarnessExited{Conv: r.conv()})
	effects := r.fire(HandOverReady{When: now(), Gen: r.gen(GenAttach)})
	assert.Equal(t, Released, r.leaf())
	assert.True(t, r.m.Is(Ending))
	assert.Contains(t, effects, Effect(ReleaseLease{Holder: "cli"}))
	assert.Contains(t, effects, Effect(Reply{Call: 7, Value: AttachDone{Released: true}}))
}

func TestAttachRefusals(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		setup func(t testing.TB) *harnessRun
		plan  Plan
		err   error
	}{
		"already attached": {setup: func(t testing.TB) *harnessRun { return joined(t) }, plan: PlanHandOver, err: ErrAlreadyAttached},
		"being attached": {setup: func(t testing.TB) *harnessRun {
			r := working(t)
			r.fire(Attach{When: now(), Call: 1, Plan: PlanHandOver})
			return r
		}, plan: PlanHandOver, err: ErrAttachPending},
		"no TUI":          {setup: func(t testing.TB) *harnessRun { return working(t) }, plan: PlanNone, err: ErrNoHandOver},
		"not running":     {setup: func(t testing.TB) *harnessRun { return restored(t, newCtx(), Crashed) }, plan: PlanHandOver, err: ErrNotLive},
		"no conversation": {setup: func(t testing.TB) *harnessRun { return restored(t, newCtx(), Idle) }, plan: PlanHandOver, err: ErrNotLive},
		"stopping": {setup: func(t testing.TB) *harnessRun {
			r := working(t)
			r.fire(StopBegun{When: now()})
			return r
		}, plan: PlanHandOver, err: ErrStopping},
		"parked": {setup: parkedRun, plan: PlanHandOver, err: ErrParked},
		"finishing": {setup: func(t testing.TB) *harnessRun { return restored(t, withConv(newCtx()), Idle, Finishing) },
			plan: PlanHandOver, err: ErrFinishing},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := c.setup(t)
			before := r.m.Configuration()
			effects := r.fire(Attach{When: now(), Call: 9, Plan: c.plan})
			assert.Contains(t, effects, Effect(Reply{Call: 9, Err: c.err}), describe(effects))
			assert.Equal(t, before, r.m.Configuration())
		})
	}
}

func TestAnAttachGivenUpIsHandedBack(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.fire(Attach{When: now(), Call: 7, Plan: PlanHandOver})
	r.fire(AttachAbandoned{When: now(), Call: 7})
	r.names()
	effects := r.fire(HarnessExited{Conv: r.conv()})
	assert.Equal(t, Attached, r.leaf())
	assert.True(t, r.m.Is(LifeLive))
	assert.True(t, has[ResumeConv](effects), "resumed, as a hand-back: %s", describe(effects))
	assert.NotContains(t, effects, Effect(HandOver{}))
	assert.Equal(t, []string{"attach abandoned", "attach given up", "conversation gone", "resuming"}, r.names())
}

func TestAFailedHandOverIsHandedBack(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.fire(Attach{When: now(), Call: 7, Plan: PlanHandOver})
	r.fire(HarnessExited{Conv: r.conv()})
	effects := r.fire(HandOverFailed{When: now(), Gen: r.gen(GenAttach), Err: "lease"})
	assert.Equal(t, Attached, r.leaf())
	assert.Contains(t, effects, Effect(Reply{Call: 7, Err: ErrHandOverFailed}))
	assert.True(t, has[ResumeConv](effects))
	gen := effectsOf[ResumeConv](effects)[0].Gen
	effects = r.fire(Resumed{When: now(), Gen: gen})
	assert.Equal(t, Starting, r.leaf())
	assert.True(t, r.m.Context().HoldsSlot)
	assert.Contains(t, effects, Effect(Deliver{}))
}

func TestHandBacks(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		setup  func(t testing.TB) *harnessRun
		ev     HandBack
		leaf   State
		reason []string
		effect Effect
	}{
		"a joined session between turns rejoins idle": {
			setup: joined, leaf: Idle, reason: []string{"handed back"}, effect: Deliver{},
		},
		"a joined session in a turn rejoins it": {
			setup: func(t testing.TB) *harnessRun {
				r := joined(t)
				r.fire(TurnStarted{Conv: r.conv()})
				return r
			},
			ev: HandBack{Refining: true}, leaf: Refining, reason: []string{"handed back"}, effect: Steer{},
		},
		"a joined session that's gone is resumed": {
			setup: joined, ev: HandBack{SessionGone: true}, leaf: Attached, reason: []string{"resuming"}, effect: Defer{Call: 4},
		},
		"a handed-over conversation is resumed": {
			setup: handedOverRun, leaf: Attached, reason: []string{"resuming"}, effect: Defer{Call: 4},
		},
		"done from the TUI finishes": {
			setup: func(t testing.TB) *harnessRun {
				r := handedOverRun(t)
				r.fire(Declare{When: now(), Decl: DeclDone, Summary: "s"})
				return r
			},
			leaf: Attached, reason: []string{"declared", "declared done", "finishing"}, effect: Finish{Summary: "s"},
		},
		"not attached": {
			setup: working, leaf: Working, reason: []string{"hand-back refused"}, effect: Reply{Call: 4, Err: ErrNotAttached},
		},
		"while stopping, it waits for the next daemon": {
			setup: func(t testing.TB) *harnessRun {
				r := handedOverRun(t)
				r.fire(StopBegun{When: now()})
				return r
			},
			leaf: Attached, reason: []string{"stopping", "hand-back refused"}, effect: Reply{Call: 4, Err: ErrStopping},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := c.setup(t)
			c.ev.When, c.ev.Call, c.ev.Holder = now(), 4, r.m.Context().Holder
			effects := r.fire(c.ev)
			assert.Equal(t, c.leaf, r.leaf())
			names := r.names()
			assert.Equal(t, c.reason, names[len(names)-len(c.reason):])
			assert.Contains(t, effects, c.effect, describe(effects))
		})
	}
}

// handedOverRun is an agent handed over to a person's TUI.
func handedOverRun(t testing.TB) *harnessRun {
	t.Helper()
	r := working(t)
	r.fire(Attach{When: now(), Call: 7, Plan: PlanHandOver})
	r.fire(HarnessExited{Conv: r.conv()})
	r.fire(HandOverReady{When: now(), Gen: r.gen(GenAttach)})
	require.Equal(t, Attached, r.leaf())
	r.names()
	return r
}

func TestAResumedHandBack(t *testing.T) {
	t.Parallel()
	r := handedOverRun(t)
	r.fire(HandBack{When: now(), Call: 4})
	effects := r.fire(Resumed{When: now(), Gen: r.gen(GenConv)})
	assert.Equal(t, Starting, r.leaf())
	assert.Contains(t, effects, Effect(Reply{Call: 4, Value: OutcomeResumed}))
	assert.Contains(t, effects, Effect(Notify{Notice: NoticeHandBack}))
	assert.Equal(t, []string{"resuming", "handed back"}, r.names())
}

func TestAHandBackThatCantResumeCrashes(t *testing.T) {
	t.Parallel()
	r := handedOverRun(t)
	r.fire(HandBack{When: now(), Call: 4})
	effects := r.fire(ResumeFailed{When: now(), Gen: r.gen(GenConv), Err: "gone"})
	assert.Equal(t, Crashed, r.leaf())
	replies := effectsOf[Reply](effects)
	require.Len(t, replies, 1)
	assert.Equal(t, CallID(4), replies[0].Call)
	require.ErrorIs(t, replies[0].Err, ErrResumeFailed)
	assert.ErrorContains(t, replies[0].Err, "gone", "the hand-back's caller hears why")
	assert.Contains(t, effects, Effect(Recover{}))
}

// A hand-back whose resume fails as the daemon stops is told so, and left
// attached for the next daemon.
func TestAHandBackResumeFailingWhileStoppingWaits(t *testing.T) {
	t.Parallel()
	r := handedOverRun(t)
	r.fire(HandBack{When: now(), Call: 4})
	r.fire(StopBegun{When: now()})
	effects := r.fire(ResumeFailed{When: now(), Gen: r.gen(GenConv), Err: "stopping"})
	assert.Equal(t, Attached, r.leaf())
	assert.Equal(t, []Effect{Reply{Call: 4, Err: ErrStopping}}, effects)
	assert.Zero(t, r.m.Context().Pending.HandBack)
}

// A park a drain overtook, refused, leaves the agent unmarked.
func TestAParkRefusedWhileDrainingIsUnmarked(t *testing.T) {
	t.Parallel()
	r := restored(t, withConv(newCtx()), Idle)
	r.fire(ParkChosen{When: now()})
	r.fire(StopBegun{When: now()})
	require.False(t, r.m.Context().ParkedAt.IsZero(), "marked parked")
	assert.Empty(t, r.fire(ParkRefused{When: now()}))
	assert.Zero(t, r.m.Context().ParkedAt)
}

func TestAHandBackWhoseDoneFailsCarriesOn(t *testing.T) {
	t.Parallel()
	r := handedOverRun(t)
	r.fire(Declare{When: now(), Decl: DeclDone})
	r.fire(HandBack{When: now(), Call: 4})
	r.names()
	effects := r.fire(FinishFailed{When: now(), Err: "no"})
	assert.True(t, r.m.Is(LifeLive))
	assert.Contains(t, effects, Effect(Notify{Notice: NoticeDoneFailed, Detail: "no"}))
	assert.Contains(t, effects, Effect(Defer{Call: 4}), "it resumes, and answers once resumed")
	assert.True(t, has[ResumeConv](effects))
	assert.Nil(t, r.m.Context().HandBack)
}

func TestAHandBackWhoseDoneGoesThroughEnds(t *testing.T) {
	t.Parallel()
	r := handedOverRun(t)
	r.fire(Declare{When: now(), Decl: DeclDone})
	r.fire(HandBack{When: now(), Call: 4})
	effects := r.fire(Finished{When: now()})
	assert.Equal(t, Done, r.leaf(), "nothing runs: it ends at once")
	assert.Contains(t, effects, Effect(Reply{Call: 4, Value: OutcomeFinished}))
}

func TestRecovery(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.fire(HarnessExited{Conv: r.conv(), Code: 1})
	r.names()
	effects := r.fire(Resume{When: now(), Note: "recovered"})
	assert.Equal(t, Crashed, r.leaf(), "dead until it runs")
	resume := effectsOf[ResumeConv](effects)
	require.Len(t, resume, 1)
	assert.Equal(t, "recovered", resume[0].Note)
	assert.Empty(t, r.fire(Resumed{When: now(), Gen: resume[0].Gen - 1}), "stale")
	effects = r.fire(Resumed{When: now(), Gen: resume[0].Gen})
	assert.Equal(t, Idle, r.leaf())
	assert.Contains(t, effects, Effect(Deliver{}))
	assert.Equal(t, []string{"resuming", "resumed"}, r.names())
}

func TestARecoveryThatFailsIsGivenUp(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		resume bool
		ev     func(r *harnessRun) Event
	}{
		"resume failed": {resume: true, ev: func(r *harnessRun) Event { return ResumeFailed{When: now(), Gen: r.gen(GenConv)} }},
		"given up":      {ev: func(*harnessRun) Event { return GiveUp{When: now()} }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := restored(t, newCtx(), Crashed)
			if c.resume {
				r.fire(Resume{When: now()})
			}
			effects := r.fire(c.ev(r))
			assert.Equal(t, Released, r.leaf())
			assert.Contains(t, effects, Effect(Cleanup{}))
		})
	}
}

// A give-up that lands while a resume is in flight is dropped: the resume's
// outcome decides.
func TestAGiveUpDuringAResumeIsDropped(t *testing.T) {
	t.Parallel()
	r := restored(t, newCtx(), Crashed)
	r.fire(Resume{When: now()})
	assert.Empty(t, r.fire(GiveUp{When: now()}))
	assert.Equal(t, Crashed, r.leaf())
}

// A message for a live agent whose conversation is being resumed (a
// restart's) asks for no delivery the machine would drop: the Resumed
// delivers it.
func TestATellDuringAResumeWaitsForIt(t *testing.T) {
	t.Parallel()
	r := restored(t, newCtx(), Idle)
	r.fire(Resume{When: now()})
	assert.Empty(t, r.fire(Tell{When: now()}))
	assert.Empty(t, r.fire(SlotServed{When: now()}))
	assert.Contains(t, r.fire(Resumed{When: now(), Gen: r.gen(GenConv)}), Effect(Deliver{}))
}

// Nothing starts once a drain has begun; a resume already under way is let
// go of when it lands, and one that fails leaves nothing armed, so an end
// still ends the agent.
func TestNothingResumesIntoADrain(t *testing.T) {
	t.Parallel()
	r := restored(t, newCtx(), Crashed)
	r.fire(StopBegun{When: now()})
	assert.Empty(t, r.fire(Resume{When: now()}))

	r = restored(t, newCtx(), WaitingUser)
	r.fire(Resume{When: now()})
	r.fire(StopBegun{When: now()})
	assert.Equal(t, []Effect{Shutdown{}}, r.fire(Resumed{When: now(), Gen: r.gen(GenConv)}))

	r = restored(t, newCtx(), WaitingUser)
	r.fire(Resume{When: now()})
	r.fire(StopBegun{When: now()})
	r.fire(ResumeFailed{When: now(), Gen: r.gen(GenConv)})
	assert.False(t, convUp(r.m.Context()))
	r.fire(End{When: now()})
	assert.Equal(t, Done, r.leaf())
}

// A delivery's outcome that lands after its conversation exited is stale:
// it starts no turn.
func TestADeliveryAfterTheExitIsStale(t *testing.T) {
	t.Parallel()
	r := restored(t, withConv(newCtx()), Idle)
	r.fire(Tell{When: now()})
	stale := r.conv()
	r.fire(HarnessExited{Conv: r.conv()})
	r.fire(Delivered{Conv: stale, Turn: true})
	assert.True(t, r.m.Is(NoTurn))
	r.fire(DeliveryWaiting{stale})
	assert.Equal(t, Exited, r.leaf())
}

// A drain that overtakes an attach whose lease is being taken lets it
// finish: the agent is attached for the next daemon, and the lease isn't
// left behind.
func TestAHandOverUnderWayFinishesThroughADrain(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.fire(Attach{When: now(), Call: 7, Plan: PlanHandOver})
	r.fire(HarnessExited{Conv: r.conv()})
	assert.Empty(t, effectsOf[Reply](r.fire(StopBegun{When: now()})))
	effects := r.fire(HandOverReady{When: now(), Gen: r.gen(GenAttach)})
	assert.Equal(t, Attached, r.leaf())
	assert.Contains(t, effects, Effect(Reply{Call: 7, Value: AttachDone{}}))
}

// A restart's resume, while the daemon stops again, leaves it for the next.
func TestAResumeFailingWhileDrainingWaits(t *testing.T) {
	t.Parallel()
	r := restored(t, newCtx(), WaitingUser)
	r.fire(Resume{When: now()})
	r.fire(StopBegun{When: now()})
	assert.Empty(t, r.fire(ResumeFailed{When: now(), Gen: r.gen(GenConv)}))
	assert.Equal(t, WaitingUser, r.leaf())
}

func TestDeliveries(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		ev     Event
		leaf   State
		reason []string
		timer  bool
	}{
		"no slot":            {ev: DeliveryWaiting{firstConv()}, leaf: Idle, reason: []string{"a message waits for a slot"}},
		"a person in it":     {ev: DeliveryHeld{Conv: firstConv()}, leaf: Idle, reason: []string{"a person is in its session"}, timer: true},
		"a pointer they see": {ev: DeliveryHeld{Conv: firstConv(), Unsubmitted: true}, leaf: Idle, reason: []string{"a person is in its session"}},
		"a pointer not taken": {ev: DeliveryUnsubmitted{Conv: firstConv(), Err: "no echo"}, leaf: Stalled,
			reason: []string{"its harness didn't take a message"}},
		"sent as a turn": {ev: Delivered{Conv: firstConv(), Turn: true}, leaf: WaitingUser, reason: []string{"delivered", "slot taken"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := restored(t, withConv(newCtx()), WaitingUser)
			effects := r.fire(c.ev)
			assert.Equal(t, c.leaf, r.leaf())
			assert.Equal(t, c.reason, r.names())
			assert.Equal(t, c.timer, has[StartTimer](effects), describe(effects))
		})
	}
}

func TestAHeldDeliveryIsRetried(t *testing.T) {
	t.Parallel()
	r := restored(t, withConv(newCtx()), Idle)
	held := DeliveryHeld{Conv: r.conv()}
	timer := effectsOf[StartTimer](r.fire(held))[0]
	assert.Equal(t, StartTimer{Name: TimerRedeliver, At: held.At.Add(testPolicy.HeldRetry), Gen: r.gen(GenRedeliver)}, timer)
	assert.Empty(t, effectsOf[StartTimer](r.fire(DeliveryHeld{Conv: r.conv()})), "once at a time")
	assert.Empty(t, r.fire(RedeliverDue{When: now(), Gen: timer.Gen - 1}), "stale")
	assert.Contains(t, r.fire(RedeliverDue{When: now(), Gen: timer.Gen}), Effect(Deliver{}))
	assert.False(t, r.m.Context().armed(GenRedeliver))
}

func TestTells(t *testing.T) {
	t.Parallel()
	steering := func(c *agentCtx) *agentCtx { c.Caps.MidTurnSteer = true; return c }
	for name, c := range map[string]struct {
		setup  func(t testing.TB) *harnessRun
		ev     Tell
		effect Effect
		none   bool
	}{
		"between turns, delivered": {setup: func(t testing.TB) *harnessRun { return restored(t, withConv(newCtx()), Idle) }, effect: Deliver{}},
		"mid-turn, interrupted":    {setup: working, ev: Tell{Interrupt: true}, effect: Interrupt{}},
		"mid-turn, steered": {setup: func(t testing.TB) *harnessRun {
			return restored(t, steering(withConv(newCtx())), Working, Turning)
		}, effect: Steer{}},
		"mid-turn, left for its end": {setup: working, none: true},
		"attached, held":             {setup: joined, ev: Tell{Interrupt: true}, none: true},
		"parked, woken":              {setup: parkedRun, effect: QueueForSlot{}},
		"dead, left for the resume":  {setup: func(t testing.TB) *harnessRun { return restored(t, newCtx(), Exited) }, none: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := c.setup(t)
			c.ev.When = now()
			effects := r.fire(c.ev)
			if c.none {
				assert.Empty(t, effects)
				return
			}
			assert.Equal(t, []Effect{c.effect}, effects)
		})
	}
}

// parkedRun is an agent parked to free a process.
func parkedRun(t testing.TB) *harnessRun {
	t.Helper()
	r := restored(t, withConv(newCtx()), WaitingUser)
	at := now()
	effects := r.fire(ParkChosen{When: at})
	require.True(t, r.m.Is(Parking))
	assert.Equal(t, []Effect{StopConv{Grace: testPolicy.ParkGrace}}, effects)
	assert.Equal(t, at.At, r.m.Context().ParkedAt)
	r.fire(HarnessExited{Conv: r.conv()})
	require.True(t, r.m.Is(Parked))
	require.Equal(t, WaitingUser, r.leaf(), "a parked agent keeps what it waits on")
	r.names()
	return r
}

func TestParking(t *testing.T) {
	t.Parallel()
	r := parkedRun(t)
	effects := r.fire(SlotServed{When: now()})
	assert.NotZero(t, r.m.Context().ParkedAt, "parked until its resume lands")
	assert.True(t, has[ResumeConv](effects))
	assert.Empty(t, r.fire(SlotServed{When: now()}), "resumed once")
	effects = r.fire(Resumed{When: now(), Gen: r.gen(GenConv)})
	assert.True(t, r.m.Is(LifeLive))
	assert.Zero(t, r.m.Context().ParkedAt)
	assert.Equal(t, WaitingUser, r.leaf())
	assert.Contains(t, effects, Effect(Deliver{}))
	assert.Equal(t, []string{"unparking", "resumed", "unparked"}, r.names())
}

func TestAParkRefusedKeepsTheAgentLive(t *testing.T) {
	t.Parallel()
	r := restored(t, withConv(newCtx()), Idle)
	r.fire(ParkChosen{When: now()})
	effects := r.fire(ParkRefused{When: now()})
	assert.True(t, r.m.Is(LifeLive))
	assert.True(t, r.m.Context().PersonIn)
	assert.Contains(t, effects, Effect(Record{Type: api.EventParkRefused}))
	assert.Empty(t, r.fire(ParkChosen{When: now()}), "not again until its next turn")
}

func TestWhatIsntParkable(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		ctx    func(c *agentCtx)
		leaves []State
	}{
		"stalled":                  {leaves: []State{Stalled}},
		"in a turn":                {leaves: []State{Idle, Turning}},
		"settling":                 {leaves: []State{Idle, Settling}},
		"starting":                 {leaves: []State{Starting}},
		"attached":                 {leaves: []State{Attached}},
		"attaching":                {leaves: []State{Idle, Attaching}},
		"a joined session":         {ctx: func(c *agentCtx) { c.Joined = true }, leaves: []State{Idle}},
		"an adopted session":       {ctx: func(c *agentCtx) { c.Adopted = true }, leaves: []State{Idle}},
		"carrying a slot":          {ctx: func(c *agentCtx) { c.HoldsSlot = true }, leaves: []State{Idle}},
		"retrying a held delivery": {ctx: func(c *agentCtx) { c.Gens.Arm(GenRedeliver) }, leaves: []State{Idle}},
		"with a person in it":      {ctx: func(c *agentCtx) { c.PersonIn = true }, leaves: []State{Idle}},
		"with no conversation":     {ctx: func(c *agentCtx) { c.Gens.Disarm(GenConv) }, leaves: []State{Idle}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := withConv(newCtx())
			if c.ctx != nil {
				c.ctx(ctx)
			}
			r := restored(t, ctx, c.leaves...)
			assert.False(t, parkable(ctx, r.m))
			before := r.m.Configuration()
			r.fire(ParkChosen{When: now()})
			assert.Equal(t, before, r.m.Configuration())
		})
	}
	for _, s := range []State{Idle, WaitingUser, Discussion, WaitingMerge} {
		ctx := withConv(newCtx())
		assert.True(t, parkable(ctx, restored(t, ctx, s).m), "%v", s)
	}
}

func TestActive(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		leaves []State
		slot   bool
		want   bool
	}{
		{leaves: []State{Idle}},
		{leaves: []State{Idle}, slot: true, want: true},
		{leaves: []State{Idle, Turning}, want: true},
		{leaves: []State{Idle, Attaching}, want: true},
		{leaves: []State{Starting}, want: true},
		{leaves: []State{Attached}, want: true},
		{leaves: []State{Crashed}},
	} {
		ctx := newCtx()
		ctx.HoldsSlot = c.slot
		assert.Equal(t, c.want, active(ctx, restored(t, ctx, c.leaves...).m), "%v slot=%v", c.leaves, c.slot)
	}
}

func TestEnds(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		setup  func(t testing.TB) *harnessRun
		leaf   State
		effect Effect
	}{
		"a running agent is stopped first": {setup: working, leaf: Working, effect: StopConv{Force: true, Ending: true}},
		"a dead one ends at once":          {setup: func(t testing.TB) *harnessRun { return restored(t, newCtx(), Exited) }, leaf: Done, effect: Cleanup{}},
		"a parked one ends at once":        {setup: parkedRun, leaf: Done, effect: Record{Type: api.EventFinished, Why: EndCancelled}},
		"a handed-over one ends at once":   {setup: handedOverRun, leaf: Done, effect: Record{Type: api.EventFinished, Why: EndCancelled}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := c.setup(t)
			effects := r.fire(End{When: now(), Forced: true, Reason: EndCancelled})
			assert.True(t, r.m.Is(Ending))
			assert.Equal(t, c.leaf, r.leaf())
			assert.Contains(t, effects, Effect(RevokeMerge{}))
			assert.Contains(t, effects, c.effect, describe(effects))
		})
	}
}

// A move's end keeps the worktrees, its successor's to work on in, and
// lets the turn under way end within its grace.
func TestAKeepingEndLeavesTheWorktrees(t *testing.T) {
	t.Parallel()
	const why = "moved to codex"
	r := working(t)
	effects := r.fire(End{When: now(), Reason: why, Keep: true, Grace: time.Minute})
	assert.Contains(t, effects, Effect(StopConv{Grace: time.Minute, Ending: true}))
	effects = r.fire(HarnessExited{Conv: r.conv()})
	assert.Equal(t, Done, r.leaf())
	assert.Contains(t, effects, Effect(Record{Type: api.EventFinished, Why: why}))
	assert.Contains(t, effects, Effect(Cleanup{KeepWorktrees: true}), describe(effects))

	for name, setup := range map[string]func(t testing.TB) *harnessRun{
		"dead":   func(t testing.TB) *harnessRun { return restored(t, newCtx(), Exited) },
		"parked": parkedRun,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := setup(t)
			effects := r.fire(End{When: now(), Reason: why, Keep: true})
			assert.Equal(t, Done, r.leaf())
			assert.Contains(t, effects, Effect(Record{Type: api.EventFinished, Why: why}))
			assert.Contains(t, effects, Effect(Cleanup{KeepWorktrees: true}), describe(effects))
		})
	}
}

// An end overtakes anything, and refuses an attach waiting on its
// hand-over; a drain overtakes anything but an end.
func TestTheLifecycleOverrides(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.fire(Attach{When: now(), Call: 7, Plan: PlanHandOver})
	effects := r.fire(StopBegun{When: now()})
	assert.True(t, r.m.Is(Stopping))
	assert.Contains(t, effects, Effect(Reply{Call: 7, Err: ErrStopping}))
	assert.Contains(t, effects, Effect(Shutdown{}))
	r.fire(End{When: now()})
	assert.True(t, r.m.Is(Ending))
	r.fire(StopBegun{When: now()})
	assert.True(t, r.m.Is(Ending), "a drain doesn't overtake an end")

	r = working(t)
	r.fire(Attach{When: now(), Call: 7, Plan: PlanHandOver})
	attach := r.gen(GenAttach)
	effects = r.fire(End{When: now()})
	assert.Contains(t, effects, Effect(Reply{Call: 7, Err: ErrNotLive}))
	assert.False(t, r.m.Context().armed(GenAttach))
	assert.Empty(t, r.fire(HandOverReady{When: now(), Gen: attach}), "the hand-over the end gave up is stale")
}

func TestTicketChanges(t *testing.T) {
	t.Parallel()
	r := restored(t, withConv(newCtx()), Idle)
	effects := r.fire(BlockersChanged{When: now(), Any: true, Notice: "now blocked"})
	assert.Equal(t, []Effect{Notify{Notice: NoticeBlocked, Detail: "now blocked"}, Deliver{}}, effects)

	effects = r.fire(ReposAdded{When: now()})
	assert.Equal(t, []Effect{SyncWorktrees{Gen: r.gen(GenRepos)}}, effects)
	effects = r.fire(WorktreesSynced{When: now(), Gen: r.gen(GenRepos), Notice: "made"})
	assert.Equal(t, []Effect{Notify{Notice: NoticeRepos, Detail: "made"}, Deliver{}}, effects)
	assert.Empty(t, r.fire(WorktreesSynced{When: now(), Gen: 1}), "stale")

	assert.Equal(t, []Effect{QueueForSlot{}}, parkedRun(t).fire(ReposAdded{When: now()}))
	assert.Equal(t, []Effect{QueueForSlot{}}, parkedRun(t).fire(Wake{When: now()}))
}

// Since moves when the Activity leaf does, not on a return to the same one.
func TestSinceMovesWithTheLeaf(t *testing.T) {
	t.Parallel()
	later := t0.Add(time.Hour)
	r := restored(t, withConv(newCtx()), Idle)
	r.m.Context().Since = t0
	r.fire(DeliveryWaiting{Conv{When: When{At: later}, Gen: r.gen(GenConv)}}) // idle to idle
	assert.Equal(t, t0, r.m.Context().Since)
	effects := r.fire(TurnStarted{Conv: Conv{When: When{At: later}, Gen: r.gen(GenConv)}})
	assert.Equal(t, later, r.m.Context().Since)
	assert.Contains(t, effects, Effect(KickScheduler{}), "every move kicks the scheduler")
}

func TestPlanWaitDefersDeliveryWithoutNudging(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.m.Context().Nudges = testPolicy.Nudges
	r.m.Context().Waiting = true
	effects := r.fire(TurnEnded{Conv: r.conv(), Outcome: harness.TurnFailed, Cause: harness.FailureLimit})
	assert.False(t, has[LoadSettleFacts](effects), "a process exit could overtake the wait")
	require.Equal(t, LimitWait, r.leaf())
	assert.True(t, has[QueueForSlot](effects))
	assert.False(t, has[Deliver](effects) || has[TellUser](effects) || has[Nudge](effects))
	assert.Equal(t, testPolicy.Nudges, r.m.Context().Nudges)
	assert.False(t, StatusOf(r.m, r.m.Context()).Active)
	for _, ev := range []Event{Tell{When: now()}, SlotServed{When: now()}, StallDue{When: now()}} {
		assert.Empty(t, r.fire(ev))
		assert.Equal(t, LimitWait, r.leaf())
	}
	effects = r.fire(LimitCleared{When: now()})
	assert.Equal(t, Idle, r.leaf())
	assert.Contains(t, effects, Effect(Notify{Notice: NoticeLimitReset}))
	assert.True(t, has[Deliver](effects))
	assert.Empty(t, r.fire(LimitCleared{When: now()}))
}

func TestAPlanWaitCannotRestoreAnAttachDuringRecovery(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.fire(Attach{When: now(), Call: 1, Holder: seedHolder, Plan: PlanJoin, LeaseTaken: true})
	require.Equal(t, Attached, r.leaf())
	r.fire(HandBack{When: now(), Call: 2, Holder: seedHolder})
	r.fire(TurnEnded{Conv: r.conv(), Outcome: harness.TurnFailed, Cause: harness.FailureLimit})
	r.fire(HarnessExited{Conv: r.conv(), Code: 1})
	require.Equal(t, LimitWait, r.leaf())
	r.fire(Resume{When: now(), Recovery: true})
	require.True(t, r.m.Context().Resuming)
	r.fire(Restored{When: now(), Lease: true, Holder: seedHolder})
	assert.False(t, r.m.Context().Lease)
	assert.Equal(t, LimitWait, r.leaf())
}

func TestAnExitDuringAPlanWaitIsRecoveredWhateverItsCode(t *testing.T) {
	t.Parallel()
	for name, code := range map[string]int{"clean": 0, "crash": 1} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := working(t)
			r.fire(TurnEnded{Conv: r.conv(), Outcome: harness.TurnFailed, Cause: harness.FailureLimit})
			require.Equal(t, LimitWait, r.leaf())
			r.names()
			r.fire(HarnessExited{Conv: r.conv(), Code: code})
			assert.Equal(t, "recover during a wait", r.names()[0])
			assert.Equal(t, LimitWait, r.leaf())
		})
	}
}
