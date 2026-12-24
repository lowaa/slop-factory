package statusview_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/statusview"
)

func TestLimitWaitShowsLastReset(t *testing.T) {
	t.Parallel()
	until := now.Add(time.Hour)
	st := &api.Status{Agents: []api.AgentStatus{{State: "limit_wait", Harness: "codex"}}, Limits: []api.HarnessLimit{
		{Harness: "codex", Held: true, LapsesAt: until},
		{Harness: "codex", Held: true, LapsesAt: now.Add(time.Minute)},
		{Harness: "other", Held: true, LapsesAt: until.Add(time.Hour)},
		{Harness: "codex", LapsesAt: until.Add(time.Hour)},
	}}
	assert.Equal(t, "plan limit until "+until.Local().Format("Jan 2 15:04"), statusview.Rows(st, now)[0][4])
	assert.Equal(t, "plan reset, waiting for slot", statusview.Rows(st, until)[0][4])
}

func TestANetworkWaitSaysWhenItTriesNext(t *testing.T) {
	t.Parallel()
	since, due := now.Add(-time.Minute), now.Add(2*time.Minute)
	cell := func(a *api.AgentStatus) string {
		a.Since = now
		return statusview.Rows(&api.Status{Agents: []api.AgentStatus{*a}}, now)[0][4]
	}
	assert.Equal(t, "waiting for the network, next try in 2m", cell(&api.AgentStatus{State: "network_wait", NetworkSince: &since, NextTryAt: &due}))
	assert.Equal(t, "waiting for the network, next try when a slot is free", cell(&api.AgentStatus{State: "network_wait", NetworkSince: &since, NextTryAt: &since}))
	assert.Equal(t, "waiting for the network, trying now", cell(&api.AgentStatus{State: "working", NetworkSince: &since}))
	assert.Equal(t, "stalled 0s", cell(&api.AgentStatus{State: "stalled", NetworkSince: &since}))
	assert.Equal(t, "network_wait (paused) 0s", cell(&api.AgentStatus{State: "network_wait", NetworkSince: &since, NextTryAt: &due, Drain: api.DrainPaused}))
}

// A stopped agent's ticket isn't the user's: neither its plan's reset nor
// the network starts it, so its row says it is stopped, as a paused one's
// says it is paused.
func TestAWaitOfAStoppedAgentSaysItIsStopped(t *testing.T) {
	t.Parallel()
	since, due := now.Add(-time.Minute), now.Add(2*time.Minute)
	cell := func(a *api.AgentStatus) string {
		a.Since, a.Harness, a.NotAssigned, a.Assignee = now, "codex", true, "grace"
		st := &api.Status{Agents: []api.AgentStatus{*a}, Limits: []api.HarnessLimit{{Harness: "codex", Held: true, LapsesAt: due}}}
		return statusview.Rows(st, now)[0][4]
	}
	assert.Equal(t, "limit_wait (stopped: assigned to grace) 0s", cell(&api.AgentStatus{State: "limit_wait"}))
	assert.Equal(t, "network_wait (stopped: assigned to grace) 0s", cell(&api.AgentStatus{State: "network_wait", NetworkSince: &since, NextTryAt: &due}))
}
