package agentfsm

import (
	"strconv"
	"testing"

	"github.com/lowaa/go-fsm/fsmtest"
	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

// staticEvents are the events whose meaning doesn't depend on a generation,
// in the variants their guards tell apart.
func staticEvents() []Event {
	w := now()
	return []Event{
		Tell{When: w}, Tell{When: w, Interrupt: true},
		Declare{When: w, Decl: DeclDone, Summary: "did it"}, Declare{When: w, Decl: DeclMerge}, Declare{When: w, Decl: DeclNone},
		Attach{When: w, Call: 1, Holder: "h", Plan: PlanHandOver}, Attach{When: w, Call: 1, Holder: "h", Plan: PlanHandOver, NoResume: true, Now: true},
		Attach{When: w, Call: 1, Holder: "h", Plan: PlanJoin}, Attach{When: w, Call: 1, Plan: PlanNone},
		AttachAbandoned{When: w, Call: 1},
		HandBack{When: w, Call: 2, Why: "detached"}, HandBack{When: w, Call: 2, SessionGone: true},
		HandBack{When: w, Call: 2, OpenAsks: true, Refining: true},
		BlockersChanged{When: w, Any: true},
		ReposAdded{When: w}, Wake{When: w}, SlotServed{When: w}, ParkChosen{When: w}, ParkRefused{When: w},
		DrainBegun{When: w}, End{When: w, Done: true}, End{When: w, Forced: true},
		Resume{When: w, Note: "recovered"}, GiveUp{When: w, Why: "too many"}, Finished{When: w}, FinishFailed{When: w, Err: "no"},
		StallDue{When: w}, FinishBegun{When: w},
		Settle{SettleFacts{When: w}}, Settle{SettleFacts{When: w, Pending: true}},
	}
}

// genEvents are the events whose meaning depends on a generation in c: each
// in its current form, and a stale one.
func genEvents(c *agentCtx) []Event {
	w := now()
	cv, stale := Conv{When: w, Gen: genOf(c, GenConv)}, Conv{When: w, Gen: genOf(c, GenConv) - 1}
	out := []Event{
		Ready{cv}, TurnStarted{Conv: cv}, TurnStarted{Conv: cv, Refining: true}, Progress{Conv: cv},
		TurnEnded{Conv: cv, Outcome: harness.TurnCompleted}, TurnEnded{Conv: cv, Outcome: harness.TurnFailed},
		HarnessExited{Conv: cv}, HarnessExited{Conv: cv, Code: 1, Err: "boom"}, EventsClosed{cv},
		LimitReport{cv}, UsageReport{cv}, Warning{cv},
		Resumed{When: w, Gen: cv.Gen}, ResumeFailed{When: w, Gen: cv.Gen, Err: "gone"},
		TurnStarted{Conv: stale}, Progress{Conv: stale}, TurnEnded{Conv: stale}, HarnessExited{Conv: stale},
		Resumed{When: w, Gen: stale.Gen}, ResumeFailed{When: w, Gen: stale.Gen},
		Delivered{Conv: cv, Turn: true}, Delivered{Conv: cv}, DeliveryWaiting{cv}, DeliveryHeld{Conv: cv},
		DeliveryUnsubmitted{cv}, Delivered{Conv: stale, Turn: true}, DeliveryWaiting{stale},
		Resumed{When: w, Gen: cv.Gen, Adopted: true},
	}
	settle := genOf(c, GenSettle)
	for _, f := range []SettleFacts{
		{}, {OpenAsks: true}, {Discussion: true}, {Blockers: true}, {Pending: true}, {Nudges: 9},
		{Outcome: harness.TurnInterrupted}, {Outcome: harness.TurnFailed, Text: "bad"},
	} {
		f.When, f.Gen = w, settle
		out = append(out, f)
	}
	out = append(out, SettleFacts{When: w, Gen: settle - 1})
	for _, g := range []int{genOf(c, GenAttach), genOf(c, GenAttach) - 1} {
		out = append(out, HandOverReady{When: w, Gen: g}, HandOverFailed{When: w, Gen: g, Err: "lease"})
	}
	for _, g := range []int{genOf(c, GenRedeliver), genOf(c, GenRedeliver) - 1} {
		out = append(out, RedeliverDue{When: w, Gen: g})
	}
	return append(out, WorktreesSynced{When: w, Gen: genOf(c, GenRepos)})
}

// ctxKey is the part of the context the attach, hand-back, exit and settle
// guards branch on, so the exploration tells apart configurations that
// differ only there. Every boolean doubles the configurations: one keyed on
// every field the guards read takes minutes, and finds nothing this one
// doesn't (the family tests cover the rest).
func ctxKey(c *agentCtx) string {
	var k uint
	for i, b := range []bool{c.Decl == DeclDone, c.Decl == DeclMerge, c.Joined, c.SessionGone,
		c.armed(GenConv), c.armed(GenAttach), c.Resuming} {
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
