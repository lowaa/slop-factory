package agentfsm

import (
	"strconv"
	"testing"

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
		Attach{When: w, Call: 1, Holder: seedHolder, Plan: PlanHandOver}, Attach{When: w, Call: 1, Holder: seedHolder, Plan: PlanHandOver, NoResume: true, Now: true},
		Attach{When: w, Call: 1, Holder: seedHolder, Plan: PlanJoin, LeaseTaken: true}, Attach{When: w, Call: 1, Plan: PlanNone},
		HandBack{When: w, Call: 2, Holder: seedHolder, Why: "detached"}, HandBack{When: w, Call: 2, Holder: seedHolder, SessionGone: true},
		HandBack{When: w, Call: 2, Holder: seedHolder, Refining: true}, HandBack{When: w, Call: 3, Holder: "someone else"},
		BlockersChanged{When: w, Any: true}, BlockersTold{When: w, Any: true},
		LimitCleared{When: w}, NetworkRetry{When: w}, Wake{When: w}, SlotServed{When: w}, YieldRequested{When: w}, ParkChosen{When: w},
		PauseChosen{When: w}, PauseCut{When: w},
		StopBegun{When: w}, End{When: w, Reason: EndMarkedDone}, End{When: w, Forced: true, Reason: EndCancelled},
		StallDue{When: w}, EndWorkDone{When: w},
		Restored{When: w}, Restored{When: w, Lease: true, Holder: seedHolder},
	}
}

// genEvents are the events whose meaning depends on the context. Outcomes the
// context tracks come in their current form only once what they answer was
// issued: a resume's while one is outstanding, a hand-over's once its
// HandOver went out, a finish's while a Finish is owed, a settle fetch's or
// a timer's while it is armed. The conversation's own events and its
// delivery outcomes come whenever it runs (a delivery isn't tracked, so
// this is wider than any owner), and the recovery's Resume and GiveUp
// whenever nothing runs. A stale form of each is fired everywhere.
func genEvents(c *agentCtx) []Event {
	w := now()
	cv, stale := Conv{When: w, Gen: genOf(c, GenConv)}, Conv{When: w, Gen: genOf(c, GenConv) - 1}
	out := []Event{
		TurnStarted{Conv: stale}, Progress{Conv: stale}, Reconnecting{stale}, TurnEnded{Conv: stale}, HarnessExited{Conv: stale},
		PermissionAsked{stale}, PermissionClosed{Conv: stale},
		Delivered{Conv: stale, Turn: true}, DeliveryWaiting{stale},
		Resumed{When: w, Gen: stale.Gen}, ResumeFailed{When: w, Gen: stale.Gen},
		SettleFacts{When: w, Gen: genOf(c, GenSettle) - 1},
		HandOverReady{When: w, Gen: genOf(c, GenAttach) - 1}, HandOverFailed{When: w, Gen: genOf(c, GenAttach) - 1},
		RedeliverDue{When: w, Gen: genOf(c, GenRedeliver) - 1},
	}
	if convUp(c) && !c.Resuming {
		out = append(out,
			Ready{cv}, TurnStarted{Conv: cv}, TurnStarted{Conv: cv, Refining: true}, Progress{Conv: cv},
			TurnEnded{Conv: cv, Outcome: harness.TurnCompleted}, TurnEnded{Conv: cv, Outcome: harness.TurnFailed}, TurnEnded{Conv: cv, Outcome: harness.TurnFailed, Cause: harness.FailureLimit},
			TurnEnded{Conv: cv, Outcome: harness.TurnFailed, Cause: harness.FailureNetwork}, Reconnecting{cv}, Progress{Conv: cv, Answered: true},
			HarnessExited{Conv: cv}, HarnessExited{Conv: cv, Code: 1, Err: "boom"}, EventsClosed{cv},
			LimitReport{cv}, UsageReport{cv}, Warning{cv},
			PermissionAsked{cv}, PermissionClosed{Conv: cv}, PermissionClosed{Conv: cv, Refining: true},
			PermissionClosed{Conv: cv, Pending: 1},
			Delivered{Conv: cv, Turn: true}, Delivered{Conv: cv, Turn: true, KickOff: true}, Delivered{Conv: cv}, DeliveryWaiting{cv},
			DeliveryUnsubmitted{Conv: cv, Err: "never submitted"}, DeliveryFailed{Conv: cv}, DeliveryFailed{Conv: cv, Empty: true},
		)
	}
	// The owner's recovery acts on an agent with nothing running; an
	// attach's caller gives up on an attach under way.
	if !convUp(c) {
		out = append(out, Resume{When: w, Note: "recovered"}, GiveUp{When: w, Why: "too many"})
	}
	// A finish's outcome comes only for a Finish owed.
	if c.FinishOwed {
		out = append(out, Finished{When: w}, FinishFailed{When: w, Err: "no"})
	}
	if c.Pending.Attach != 0 {
		out = append(out, AttachAbandoned{When: w, Call: c.Pending.Attach})
	}
	out = append(out, sideEvents(c)...)
	if c.Resuming {
		out = append(out, Resumed{When: w, Gen: cv.Gen},
			ResumeFailed{When: w, Gen: cv.Gen, Err: "gone"})
		if c.AdoptOnly {
			out = append(out, ResumeFailed{When: w, Gen: cv.Gen, NoSession: true})
		}
	}
	// The joined session a hand-back's resume replaced exits after it.
	if c.JoinedGen != 0 {
		out = append(out, HarnessExited{Conv: Conv{When: w, Gen: c.JoinedGen}, Code: 3})
	}
	if c.armed(GenSettle) {
		for _, f := range []SettleFacts{
			{}, {OpenAsks: true}, {Discussion: true}, {Blockers: true}, {Pending: true},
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

// The side features are five that set context few guards read and no
// transition of another changes: a person found in the session, an adopted
// session, a held delivery's retry (parkable reads the three together, as
// "any of them"), the worktrees for added repos, and a draining host's
// resume, which only its own failure reads. Each is set in every
// configuration, but only where none of the others is: their every
// combination, a 32-fold multiple of the exploration, would find nothing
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
		gen := genOf(c, GenConv)
		return []Event{Resumed{When: now(), Gen: gen, Adopted: true}, Resumed{When: now(), Gen: gen, Adopted: true, InTurn: true}}
	}},
	{set: func(c *agentCtx) bool { return c.armed(GenRedeliver) }, ev: func(c *agentCtx) []Event {
		if !convUp(c) || c.Resuming {
			return nil
		}
		return []Event{DeliveryHeld{Conv: Conv{When: now(), Gen: genOf(c, GenConv)}}}
	}},
	{set: func(c *agentCtx) bool { return c.AdoptOnly }, ev: func(c *agentCtx) []Event {
		if convUp(c) {
			return nil
		}
		return []Event{Resume{When: now(), Note: "recovered", AdoptOnly: true}}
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
// the rest of the Caps are fixed for a run; the seeds explore MidTurnSteer
// both ways. Since and the outage's times and count decide nothing: they
// only show, and time the owner's retry.
func ctxKey(c *agentCtx) string {
	var k uint
	for i, b := range []bool{
		c.Decl == DeclDone, c.Decl == DeclMerge, c.Decl == DeclAsk, c.Joined, c.SessionGone, c.NoResume,
		c.AttachAbandoned, c.HandingOver, c.HoldsSlot, c.PersonIn, c.Adopted, c.Waiting, c.EndReason != "", c.Resuming, c.FinishOwed, c.ParkStopping,
		c.HandBack != nil, c.Pending.Attach != 0, c.Pending.HandBack != 0, c.Holder != "",
		c.Lease, c.Recovering, len(c.Deferred) > 0, c.Caps.MidTurnSteer, c.JoinedGen != 0,
		c.AdoptOnly,
		c.armed(GenConv), c.armed(GenSettle), c.armed(GenAttach), c.armed(GenRedeliver), c.armed(GenRepos),
	} {
		if b {
			k |= 1 << i
		}
	}
	return strconv.FormatUint(uint64(k), 16)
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
