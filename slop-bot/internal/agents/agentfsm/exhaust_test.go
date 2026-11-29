package agentfsm

import (
	"strconv"
	"testing"

	"github.com/lowaa/go-fsm/fsmtest"
	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

// staticEvents are the events whose meaning doesn't depend on a generation,
// in the variants their guards tell apart, that may come at any time. The
// machine's own raised events (Settle, FinishBegun) aren't fired: they come
// only from the transitions that raise them.
func staticEvents() []Event {
	w := now()
	return []Event{
		Tell{When: w}, Tell{When: w, Interrupt: true},
		Declare{When: w, Decl: DeclDone, Summary: "did it"}, Declare{When: w, Decl: DeclMerge}, Declare{When: w, Decl: DeclNone},
		Attach{When: w, Call: 1, Holder: "h", Plan: PlanHandOver}, Attach{When: w, Call: 1, Holder: "h", Plan: PlanHandOver, NoResume: true, Now: true},
		Attach{When: w, Call: 1, Holder: "h", Plan: PlanJoin}, Attach{When: w, Call: 1, Plan: PlanNone},
		HandBack{When: w, Call: 2, Holder: "h", Why: "detached"}, HandBack{When: w, Call: 2, Holder: "h", SessionGone: true},
		HandBack{When: w, Call: 2, Holder: "h", OpenAsks: true, Refining: true}, HandBack{When: w, Call: 3, Holder: "someone else"},
		BlockersChanged{When: w, Any: true},
		Wake{When: w}, SlotServed{When: w}, ParkChosen{When: w},
		DrainBegun{When: w}, End{When: w, Done: true}, End{When: w, Forced: true},
		StallDue{When: w},
	}
}

// genEvents are the events whose meaning depends on a generation in c. Each
// outcome comes in its current form only once what it answers was issued,
// as a correct owner posts it: a conversation's events while it runs, a
// resume's outcome while one is outstanding, a hand-over's once its
// HandOver went out (the attach armed, the conversation gone), a timer's
// while it is armed. A stale form of each is fired everywhere.
func genEvents(c *agentCtx) []Event {
	w := now()
	cv, stale := Conv{When: w, Gen: genOf(c, GenConv)}, Conv{When: w, Gen: genOf(c, GenConv) - 1}
	out := []Event{
		TurnStarted{Conv: stale}, Progress{Conv: stale}, TurnEnded{Conv: stale}, HarnessExited{Conv: stale},
		Delivered{Conv: stale, Turn: true}, DeliveryWaiting{stale},
		Resumed{When: w, Gen: stale.Gen}, ResumeFailed{When: w, Gen: stale.Gen},
		SettleFacts{When: w, Gen: genOf(c, GenSettle) - 1},
		HandOverReady{When: w, Gen: genOf(c, GenAttach) - 1}, HandOverFailed{When: w, Gen: genOf(c, GenAttach) - 1},
		RedeliverDue{When: w, Gen: genOf(c, GenRedeliver) - 1},
	}
	if convUp(c) && !c.Resuming {
		out = append(out,
			Ready{cv}, TurnStarted{Conv: cv}, TurnStarted{Conv: cv, Refining: true}, Progress{Conv: cv},
			TurnEnded{Conv: cv, Outcome: harness.TurnCompleted}, TurnEnded{Conv: cv, Outcome: harness.TurnFailed},
			HarnessExited{Conv: cv}, HarnessExited{Conv: cv, Code: 1, Err: "boom"}, EventsClosed{cv},
			LimitReport{cv}, UsageReport{cv}, Warning{cv},
			Delivered{Conv: cv, Turn: true}, Delivered{Conv: cv}, DeliveryWaiting{cv},
			DeliveryUnsubmitted{cv},
		)
	}
	// The owner's recovery acts on an agent with nothing running; an
	// attach's caller gives up on an attach under way.
	if !convUp(c) {
		out = append(out, Resume{When: w, Note: "recovered"}, GiveUp{When: w, Why: "too many"})
	}
	// A Finish goes out only for a declared done, which stands until its
	// outcome.
	if c.Decl == DeclDone {
		out = append(out, Finished{When: w}, FinishFailed{When: w, Err: "no"})
	}
	if c.Pending.Attach != 0 {
		out = append(out, AttachAbandoned{When: w, Call: c.Pending.Attach})
	}
	out = append(out, sideEvents(c)...)
	if c.Resuming {
		out = append(out, Resumed{When: w, Gen: cv.Gen},
			ResumeFailed{When: w, Gen: cv.Gen, Err: "gone"})
	}
	if c.armed(GenSettle) {
		for _, f := range []SettleFacts{
			{}, {OpenAsks: true}, {Discussion: true}, {Blockers: true}, {Pending: true}, {Nudges: 9},
			{Outcome: harness.TurnInterrupted}, {Outcome: harness.TurnFailed, Text: "bad"},
		} {
			f.When, f.Gen = w, genOf(c, GenSettle)
			out = append(out, f)
		}
	}
	if c.HandingOver {
		g := genOf(c, GenAttach)
		out = append(out, HandOverReady{When: w, Gen: g}, HandOverFailed{When: w, Gen: g, Err: "lease"})
	}
	if c.armed(GenRedeliver) {
		out = append(out, RedeliverDue{When: w, Gen: genOf(c, GenRedeliver)})
	}
	if c.armed(GenRepos) {
		out = append(out, WorktreesSynced{When: w, Gen: genOf(c, GenRepos)})
	}
	return out
}

// The side features are four that set context only one guard reads
// together (parkable, as "any of them") and no transition of another
// changes: a person found in the session, an adopted session, a held
// delivery's retry, and the worktrees for added repos. Each is set in every
// configuration, but only where none of the others is: their every
// combination, a 16-fold multiple of the exploration, would find nothing
// one at a time doesn't. The key still tells them all apart.
type sideFeature struct {
	set func(c *agentCtx) bool
	ev  func(c *agentCtx) []Event
}

var sideFeatures = []sideFeature{
	{set: func(c *agentCtx) bool { return c.PersonIn }, ev: func(*agentCtx) []Event { return []Event{ParkRefused{When: now()}} }},
	{set: func(c *agentCtx) bool { return c.Adopted }, ev: func(c *agentCtx) []Event {
		if !c.Resuming {
			return nil
		}
		return []Event{Resumed{When: now(), Gen: genOf(c, GenConv), Adopted: true}}
	}},
	{set: func(c *agentCtx) bool { return c.armed(GenRedeliver) }, ev: func(c *agentCtx) []Event {
		if !convUp(c) || c.Resuming {
			return nil
		}
		return []Event{DeliveryHeld{Conv: Conv{When: now(), Gen: genOf(c, GenConv)}}}
	}},
	{set: func(c *agentCtx) bool { return c.armed(GenRepos) }, ev: func(*agentCtx) []Event { return []Event{ReposAdded{When: now()}} }},
}

// sideEvents are the events that set each side feature, where no other is
// set.
func sideEvents(c *agentCtx) []Event {
	var out []Event
	for i, f := range sideFeatures {
		others := false
		for j, g := range sideFeatures {
			others = others || (i != j && g.set(c))
		}
		if !others {
			out = append(out, f.ev(c)...)
		}
	}
	return out
}

// ctxKey is every part of the context a guard reads, so the exploration
// tells apart configurations that differ in any of them. The holder is "h"
// or none here, so whether there is one stands for who it is. The Policy and
// the Caps are fixed for a run: Caps.MidTurnSteer only picks a Tell's
// effect (Steer or none), which changes no state, so exploring both values
// would double the run for one effect the family tests check (TestTells).
// Since decides nothing.
func ctxKey(c *agentCtx) string {
	var k uint
	for i, b := range []bool{
		c.Decl == DeclDone, c.Decl == DeclMerge, c.Decl == DeclAsk, c.Joined, c.SessionGone, c.NoResume,
		c.AttachAbandoned, c.HandingOver, c.HoldsSlot, c.PersonIn, c.Adopted, c.Waiting, c.EndDone, c.Resuming,
		c.HandBack != nil, c.Pending.Attach != 0, c.Pending.HandBack != 0, c.Holder != "",
		c.armed(GenConv), c.armed(GenSettle), c.armed(GenAttach), c.armed(GenRedeliver), c.armed(GenRepos),
	} {
		if b {
			k |= 1 << i
		}
	}
	return strconv.FormatUint(uint64(k), 16)
}

func exploration() *fsmtest.Exploration[State, Event, *agentCtx] {
	leaves := make([]State, 0, len(persisted))
	for s := range persisted {
		leaves = append(leaves, s)
	}
	return &fsmtest.Exploration[State, Event, *agentCtx]{
		NewCtx:    newCtx,
		Key:       ctxKey,
		Start:     Spawned{now()},
		Events:    staticEvents(),
		EventsFor: genEvents,
		Reach: append(leaves, LifeLive, Attaching, Finishing, Parking, Parked, Draining, Ending,
			NoTurn, Turning, Settling),
	}
}

// Every event in every configuration the agent can reach is handled:
// nothing panics, no two guards on a state pass together, no two regions
// conflict, and nothing goes unhandled. Every state is reached.
func TestEveryEventIsHandledEverywhere(t *testing.T) {
	t.Parallel()
	fsmtest.AssertExhaustive(t, mustDefinition(t), exploration())
}

// A turn's end waits a mailbox round-trip for its facts, so anything can
// meet Settling: each kind has a transition of its own there, or an
// explicit Ignore, so the Turn region's answer is decided, not inherited.
func TestSettlingDecidesEveryKind(t *testing.T) {
	t.Parallel()
	decided := map[Kind]bool{}
	for _, tr := range newSpec().Transitions {
		if tr.From == Settling {
			decided[tr.On] = true
		}
	}
	for k := Kind(1); k < kindEnd; k++ {
		if k == KindSpawned {
			continue // Start's event: never fired
		}
		assert.True(t, decided[k], "Settling has no transition for %v", k)
	}
}
