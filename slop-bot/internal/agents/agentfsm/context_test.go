package agentfsm

import (
	"testing"

	"github.com/lowaa/go-statechart/charttest"
	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

// A context with every field set, so a Clone that drops or shares one is
// caught.
func fullCtx() *agentCtx {
	c := &agentCtx{
		ID: "a-1", Ticket: "T-1", Policy: Policy{Nudges: 2, HeldRetry: 3, ParkGrace: 4},
		Caps: harness.Capabilities{MidTurnSteer: true, OutlivesDaemon: true, Joinable: true},
		Decl: DeclMerge, Summary: "s", HoldsSlot: true, PersonIn: true, Since: t0, Holder: "h", NoResume: true,
		AttachAbandoned: true, AttachNow: true, HandBackWhy: "w", HandingOver: true, Joined: true, SessionGone: true, JoinedGen: 7, Adopted: true, ReposAgain: true, Waiting: true, Resuming: true, EndReason: EndCancelled, FinishOwed: true, ParkStopping: true,
		HandBack: &HandBack{When: now(), Call: 3, Why: "w", SessionGone: true, Refining: true},
		Pending:  Calls{Attach: 1, HandBack: 2}, Deferred: []CallID{1, 2}, Lease: true, Recovering: true, left: Idle,
	}
	for _, g := range []GenName{GenConv, GenSettle, GenRedeliver, GenAttach, GenRepos} {
		c.Gens.Arm(g)
	}
	return c
}

func TestTheContextClonesDeeply(t *testing.T) {
	t.Parallel()
	charttest.AssertDeepClone(t, fullCtx())
	charttest.AssertDeepClone(t, newCtx())
}

// A clone's changes, a hand-back's included, never reach the original: an
// aborted microstep's actions work on one.
func TestACloneIsIndependent(t *testing.T) {
	t.Parallel()
	c := fullCtx()
	d := c.Clone()
	d.HandBack.Why = "changed"
	d.Gens.Disarm(GenConv)
	assert.Equal(t, "w", c.HandBack.Why)
	assert.True(t, c.armed(GenConv))
}
