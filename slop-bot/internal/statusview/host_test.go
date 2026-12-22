package statusview_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/statusview"
)

func TestTheHostLineSaysWhatStateMeansAndHowToUndoIt(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 28, 14, 2, 0, 0, time.Local)
	later := at.Add(29 * time.Minute)
	turn := api.HostAgent{Agent: "a1", Ticket: "1", Doing: api.DoingTurn, Since: at}
	person := api.HostAgent{Agent: "a2", Ticket: "2", Doing: api.DoingAttached}
	for want, h := range map[string]*api.Host{
		"": nil,
		"cordoned since 14:02: no new tickets start (slop-bot uncordon)":          {State: api.HostCordoned, Since: at},
		"cordoned since Nov 26 14:02: no new tickets start (slop-bot uncordon)":   {State: api.HostCordoned, Since: at.AddDate(0, 0, -2)},
		"drained since 14:31: safe to switch off (slop-bot uncordon)":             {State: api.HostDrained, Since: later, Agents: 4},
		"draining since 14:02: 2 of 4 agents still in a turn (slop-bot uncordon)": {State: api.HostDraining, Since: at, Agents: 4, Left: []api.HostAgent{turn, turn}},
		"draining since 14:02: about to be drained (slop-bot uncordon)":           {State: api.HostDraining, Since: at, Agents: 4},
		"draining since 14:02: 1 of 1 agents still in a turn, turns cut short at 14:31 (slop-bot uncordon)": {
			State: api.HostDraining, Since: at, Deadline: later, Agents: 1, Left: []api.HostAgent{turn}},
		"draining since 14:02: 3 of 4 agents still running: 2 in a turn, 1 attached to a person (slop-bot uncordon)": {
			State: api.HostDraining, Since: at, Agents: 4, Left: []api.HostAgent{turn, person, turn}},
	} {
		assert.Equal(t, want, statusview.Host(h, later))
	}
}

func TestWhoADrainWaitsForSaysWhatEndsIt(t *testing.T) {
	t.Parallel()
	for want, a := range map[string]api.HostAgent{
		"agent a1 (ticket 1): in a turn for 12m": {Agent: "a1", Ticket: "1", Doing: api.DoingTurn, Since: now.Add(-12 * time.Minute)},
		"ticket 3: starting":                     {Ticket: "3", Doing: api.DoingStart},
		"agent a1 (ticket 1): attached to a person: it waits for the hand-back (`slop-bot detach a1`)": {Agent: "a1", Ticket: "1", Doing: api.DoingAttached},
		"agent a1 (ticket 1): with a person in the session: it waits for them to leave":                {Agent: "a1", Ticket: "1", Doing: api.DoingPersonIn},
		"agent a1 (ticket 1): something new":                                                           {Agent: "a1", Ticket: "1", Doing: "something new"},
	} {
		assert.Equal(t, want, statusview.HostAgent(&a, now))
	}
}

// The table tells an agent the drain paused from one parked for a slot, and
// from one still in its turn.
func TestADrainShowsOnEachAgentAndAboveTheTable(t *testing.T) {
	t.Parallel()
	st := snapshot()
	st.Host = &api.Host{State: api.HostDraining, Since: now, Agents: 3, Left: []api.HostAgent{{Agent: "a2", Ticket: "2", Doing: api.DoingTurn}}}
	st.Agents[0].Drain = api.DoingTurn
	st.Agents[1].Drain, st.Agents[1].ParkedAt = api.DrainPaused, ptr(now)
	st.Agents[2].State, st.Agents[2].Drain = "limit_wait", api.DrainPaused
	view := newModel(t, 200, 12, st).View().Content
	assert.True(t, strings.HasPrefix(view, "draining since "), view)
	assert.Contains(t, view, "working (finishing its turn) 1m")
	assert.Contains(t, view, "waiting_user (paused) 2h")
	assert.Contains(t, view, "limit_wait (paused)")
	assert.NotContains(t, view, "parked")
	assert.LessOrEqual(t, strings.Count(view, "\n")+1, 12, "it fits the terminal still")
}
