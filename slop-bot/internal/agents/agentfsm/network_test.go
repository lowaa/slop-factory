package agentfsm

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

// cutOff ends r's turn for want of the network, at at.
func (r *harnessRun) cutOff(at time.Time, jitter float64) []Effect {
	return r.fire(TurnEnded{Conv: Conv{When: When{At: at}, Gen: r.gen(GenConv)}, Outcome: harness.TurnFailed,
		Cause: harness.FailureNetwork, Text: "no route", Jitter: jitter})
}

func TestALostNetworkWaitsWithoutNudgingOrStalling(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.m.Context().Nudges = testPolicy.Nudges
	r.m.Context().Waiting = true
	effects := r.cutOff(t0, 1)
	assert.False(t, has[LoadSettleFacts](effects), "a process exit could overtake the wait")
	require.Equal(t, NetworkWait, r.leaf())
	assert.True(t, has[QueueForSlot](effects))
	assert.False(t, has[Deliver](effects) || has[TellUser](effects) || has[Nudge](effects))
	assert.Equal(t, testPolicy.Nudges, r.m.Context().Nudges)
	st := r.status()
	assert.False(t, st.Active, "it holds no slot")
	assert.False(t, st.LimitWait)
	assert.Equal(t, t0, st.NetworkSince)
	assert.Equal(t, t0.Add(testPolicy.NetworkFirst), st.NetworkRetryAt)
	for _, ev := range []Event{Tell{When: now()}, SlotServed{When: now()}, StallDue{When: now()}, LimitCleared{When: now()}} {
		assert.Empty(t, r.fire(ev))
		assert.Equal(t, NetworkWait, r.leaf())
	}

	effects = r.fire(NetworkRetry{When: now()})
	assert.Equal(t, Idle, r.leaf())
	assert.Contains(t, effects, Effect(Notify{Notice: NoticeNetworkRetry}))
	assert.True(t, has[Deliver](effects))
	assert.Zero(t, r.status().NetworkRetryAt)
	assert.Equal(t, t0, r.status().NetworkSince, "not over until the API answers")
	assert.Empty(t, r.fire(NetworkRetry{When: now()}))
}

// Each failure in a row waits longer, to a limit, and jitter spreads agents
// that failed together over the later half of the wait.
func TestTheNetworkRetryGrowsAndIsSpread(t *testing.T) {
	t.Parallel()
	r := working(t)
	at := t0
	for i, want := range []time.Duration{1, 2, 4, 5, 5} {
		r.cutOff(at, 1)
		assert.Equal(t, at.Add(want*time.Minute), r.status().NetworkRetryAt, "failure %d", i+1)
		assert.Equal(t, t0, r.status().NetworkSince)
		at = r.status().NetworkRetryAt
		r.fire(NetworkRetry{When: When{At: at}})
		r.fire(TurnStarted{Conv: r.conv()})
	}
	r = working(t)
	r.cutOff(t0, 0)
	assert.Equal(t, t0.Add(testPolicy.NetworkFirst/2), r.status().NetworkRetryAt)
	r = working(t)
	r.cutOff(t0, 0.5)
	assert.Equal(t, t0.Add(testPolicy.NetworkFirst*3/4), r.status().NetworkRetryAt)
}

// An outage is over once the API has shown it answers: a tool call, or a
// turn that ended in any other way. The harness's own words don't show it.
func TestWhatEndsAnOutage(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		ev   func(r *harnessRun) Event
		over bool
	}{
		"text":          {func(r *harnessRun) Event { return Progress{Conv: r.conv()} }, false},
		"another start": {func(r *harnessRun) Event { return TurnStarted{Conv: r.conv()} }, false},
		"a tool":        {func(r *harnessRun) Event { return Progress{Conv: r.conv(), Answered: true} }, true},
		"a turn done":   {func(r *harnessRun) Event { return TurnEnded{Conv: r.conv(), Outcome: harness.TurnCompleted} }, true},
		"a plan limit": {func(r *harnessRun) Event {
			return TurnEnded{Conv: r.conv(), Outcome: harness.TurnFailed, Cause: harness.FailureLimit}
		}, true},
		"another failure": {func(r *harnessRun) Event { return TurnEnded{Conv: r.conv(), Outcome: harness.TurnFailed} }, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := working(t)
			r.cutOff(t0, 1)
			r.fire(NetworkRetry{When: now()})
			r.fire(TurnStarted{Conv: r.conv()})
			r.fire(c.ev(r))
			assert.Equal(t, c.over, r.status().NetworkSince.IsZero())
			assert.Equal(t, c.over, r.m.Context().NetworkTries == 0)
		})
	}
}

// A harness that waits for the network itself stays in its turn.
func TestAHarnessReconnectingStaysInItsTurn(t *testing.T) {
	t.Parallel()
	r := working(t)
	assert.Empty(t, r.fire(Reconnecting{Conv{When: now(), Gen: 0}}), "stale")
	assert.Zero(t, r.status().NetworkSince)
	assert.Empty(t, r.fire(Reconnecting{r.conv()}))
	assert.Empty(t, r.fire(Reconnecting{Conv{When: When{At: t0.Add(time.Hour)}, Gen: r.gen(GenConv)}}))
	assert.Equal(t, Working, r.leaf())
	assert.Equal(t, t0, r.status().NetworkSince, "from the first")
	assert.True(t, r.status().Active)

	r = joined(t)
	r.fire(Reconnecting{r.conv()})
	assert.Zero(t, r.status().NetworkSince, "a person's turn is theirs to watch")
}

func TestADoneSaidBeforeTheNetworkWentStillFinishes(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.fire(Declare{When: now(), Decl: DeclDone, Summary: "s"})
	effects := r.cutOff(t0, 1)
	assert.True(t, has[Finish](effects))
	assert.Zero(t, r.status().NetworkRetryAt)
}

func TestAnExitDuringANetworkWaitKeepsTheWait(t *testing.T) {
	t.Parallel()
	r := working(t)
	r.cutOff(t0, 1)
	due := r.status().NetworkRetryAt
	r.fire(HarnessExited{Conv: r.conv(), Code: 1})
	r.fire(Resume{When: now(), Recovery: true})
	effects := r.fire(Resumed{When: now(), Gen: r.gen(GenConv)})
	assert.Equal(t, NetworkWait, r.leaf())
	assert.True(t, has[QueueForSlot](effects))
	assert.Equal(t, due, r.status().NetworkRetryAt)
}
