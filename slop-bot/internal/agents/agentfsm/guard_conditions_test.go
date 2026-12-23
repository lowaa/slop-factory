package agentfsm

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Each condition of these guards decides on its own. Most of the cases here
// are ones the machine's owner never brings about, so the exploration, which
// fires only what can come, can't tell a guard that lost a condition.
func TestEachConditionOfAGuardCounts(t *testing.T) {
	t.Parallel()
	running := func(change func(c *agentCtx)) *agentCtx {
		c := withConv(newCtx())
		change(c)
		return c
	}
	same := func(*agentCtx) {}
	exit := HarnessExited{Conv: Conv{When: now(), Gen: 7}}
	overtaken := func(change func(c *agentCtx)) *agentCtx {
		return running(func(c *agentCtx) {
			c.Resuming, c.JoinedGen = true, 7
			change(c)
		})
	}
	resuming := func(c *agentCtx) { c.Resuming = true }
	waitsOnCall := func(c *agentCtx) { c.Pending.Attach = 5 }
	inHandBack := func(c *agentCtx) { c.HandBack = &HandBack{When: now()} }
	for name, c := range map[string]struct {
		guard  guard
		ctx    *agentCtx
		ev     Event
		leaves []State
		want   bool
	}{
		"current: an event of no conversation": {currentConv, running(same), Tell{When: now()}, []State{Idle}, false},
		"current: one being resumed":           {currentConv, running(resuming), Ready{firstConv()}, []State{Idle}, false},
		"current: the running one's":           {currentConv, running(same), Ready{firstConv()}, []State{Idle}, true},

		"deliverable: between turns": {canRetryLimit, running(same), LimitCleared{When: now()}, []State{LimitWait, NoTurn}, true},
		"deliverable: in a turn":     {canRetryLimit, running(same), LimitCleared{When: now()}, []State{Working, Turning}, false},

		"abandonable: another attach's call": {abandonable, running(waitsOnCall), AttachAbandoned{When: now(), Call: 6}, []State{Attaching}, false},
		"abandonable: nothing left to stop": {abandonable, func() *agentCtx { c := newCtx(); waitsOnCall(c); return c }(),
			AttachAbandoned{When: now(), Call: 5}, []State{Attaching}, false},
		"abandonable: its own call": {abandonable, running(waitsOnCall), AttachAbandoned{When: now(), Call: 5}, []State{Attaching}, true},

		"not in a hand-back: attached, none begun":   {notInHandBack, running(same), FinishFailed{When: now()}, []State{Attached}, true},
		"not in a hand-back: one held, not attached": {notInHandBack, running(inHandBack), FinishFailed{When: now()}, []State{Idle}, true},
		"not in a hand-back: attached, one begun":    {notInHandBack, running(inHandBack), FinishFailed{When: now()}, []State{Attached}, false},

		"joined exit: overtaken":            {exitJoined, overtaken(same), exit, []State{Attached}, true},
		"joined exit: not attached":         {exitJoined, overtaken(same), exit, []State{Idle}, false},
		"joined exit: no resume under way":  {exitJoined, overtaken(func(c *agentCtx) { c.Resuming = false }), exit, []State{Attached}, false},
		"joined exit: seen to go already":   {exitJoined, overtaken(func(c *agentCtx) { c.SessionGone = true }), exit, []State{Attached}, false},
		"joined exit: of another":           {exitJoined, overtaken(func(c *agentCtx) { c.JoinedGen = 6 }), exit, []State{Attached}, false},
		"joined exit: nobody had joined it": {exitJoined, overtaken(func(c *agentCtx) { c.JoinedGen = 0 }), HarnessExited{Conv: Conv{When: now()}}, []State{Attached}, false},

		"lands stopping: a failed resume": {resumeLandsStopping, running(resuming), ResumeFailed{When: now(), Gen: 1}, []State{Exited, Stopping}, false},
		"lands stopping: a stale one":     {resumeLandsStopping, running(resuming), Resumed{When: now(), Gen: 0}, []State{Exited, Stopping}, false},
		"lands stopping: not stopping":    {resumeLandsStopping, running(resuming), Resumed{When: now(), Gen: 1}, []State{Exited}, false},
		"lands stopping: current":         {resumeLandsStopping, running(resuming), Resumed{When: now(), Gen: 1}, []State{Exited, Stopping}, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, c.guard.Fn(c.ctx, c.ev, restored(t, c.ctx, c.leaves...).m))
		})
	}
}

// A hand-back rejoins a session only if a person joined it and it is still
// there. Otherwise it resumes, and only a joined session not yet seen to go
// still owes its exit.
func TestAHandBackResumesWhatItCannotRejoin(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		joined, gone, evGone bool
		verdict              handBackVerdict
		exitOwed             bool
	}{
		"joined, still there":          {joined: true, verdict: handBackRejoin},
		"joined, told it goes":         {joined: true, evGone: true, verdict: handBackResume, exitOwed: true},
		"joined, seen to go":           {joined: true, gone: true, verdict: handBackResume},
		"never joined":                 {verdict: handBackResume},
		"never joined, its CLI's gone": {gone: true, verdict: handBackResume},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := withConv(newCtx())
			ctx.Lease, ctx.Holder, ctx.Joined, ctx.SessionGone = true, "h", c.joined, c.gone
			r := restored(t, ctx, Attached)
			ev := HandBack{When: now(), Call: 2, Holder: "h", SessionGone: c.evGone}
			assert.Equal(t, c.verdict, classifyHandBack(ctx, ev, r.m))
			r.fire(ev)
			assert.Equal(t, c.exitOwed, r.m.Context().JoinedGen != 0)
		})
	}
}
