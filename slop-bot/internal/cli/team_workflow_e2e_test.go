package cli

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
)

const teamWorkflowCfg = "user: ada\nharnesses: {claude-code: {}}\nworkflow: {enabled: true}\n"

// The team workflow's whole path, as a team using it drives it: the lead
// files a task, a dev works it and submits, a fresh reviewer approves, the
// lead merges and closes the task, then submits the epic, which the user
// approves and the lead closes. Changes made for tickets outside the
// workflow must leave every step of it as it is.
func TestTheTeamWorkflowRunsFromEpicToClose(t *testing.T) {
	t.Parallel()
	e := newE2EWithConfig(t, teamWorkflowCfg)
	epic := e.h.ticket(t, "ticket", "create", "--title", "Build auth", "--assign")
	require.NotNil(t, epic.Workflow)
	assert.Equal(t, "epic", epic.Workflow.Kind)

	lead := e.next("You are the lead for epic ticket " + epic.ID)
	e.do(lead, fake.CmdTurnStart)
	filed := e.agentTicket(lead, "ticket", "create", "--title", "Login form", "--body", "the form and its route")
	assert.Equal(t, "preparing", filed.Status)
	require.NotNil(t, filed.Workflow)
	assert.Equal(t, "task", filed.Workflow.Kind)
	assert.Equal(t, epic.ID, filed.Workflow.EpicID)
	e.agent(lead, "wait", "--note", "waiting for the login form")
	e.do(lead, fake.CmdTurnEnd)
	leadAgent := e.await("agent.state", toState("waiting_merge")).Agent

	// The user takes the lead's filing; its dev starts and submits.
	e.h.ok(t, "ticket", "assign", filed.ID, "me")
	dev := e.next("You are the dev for ticket " + filed.ID)
	e.do(dev, fake.CmdTurnStart)
	e.agentOnceStarted(dev, "review", "submit", "--pr", "https://example.test/pr/7", "--note", "form and route done")
	e.do(dev, fake.CmdTurnEnd)

	reviewer := e.next("Review ticket " + filed.ID)
	e.do(reviewer, fake.CmdTurnStart)
	e.agent(reviewer, "review", "approve", "--note", "looks good")
	e.do(reviewer, fake.CmdTurnEnd)

	// The lead is woken to merge, and closes its child done.
	woken, err := lead.Expect(e.ctx(), fake.RepUser)
	require.NoError(t, err)
	assert.Contains(t, woken.Text, filed.ID+" (Login form) is approved and ready to merge: https://example.test/pr/7")
	e.do(lead, fake.CmdTurnStart)
	closed := e.agentTicket(lead, "ticket", "set", filed.ID, "--status", "done", "--comment", "merged #7")
	assert.Equal(t, "done", closed.Status)
	require.NotNil(t, closed.Workflow)
	assert.Equal(t, "done", closed.Workflow.Stage)

	// The lead submits the epic; the user approves it; the lead closes it.
	e.agent(lead, "review", "submit", "--note", "the login form is merged")
	e.do(lead, fake.CmdTurnEnd)
	e.await("agent.state", func(ev *api.Event) bool { return ev.Agent == leadAgent && toState("waiting_merge")(ev) })
	_, err = control.Call(e.ctx(), e.client(), api.ReviewDecisionRoute, &api.ReviewDecision{Action: "approve", Comment: "ship it"}, control.Params(epic.ID))
	require.NoError(t, err)
	approved, err := lead.Expect(e.ctx(), fake.RepUser)
	require.NoError(t, err)
	assert.Contains(t, approved.Text, "approved epic")
	e.do(lead, fake.CmdTurnStart)
	e.agent(lead, "done", "--summary", "auth delivered")
	e.do(lead, fake.CmdTurnEnd)
	e.await("agent.finished", func(ev *api.Event) bool { return ev.Agent == leadAgent })

	shown := e.h.ticket(t, "ticket", "show", epic.ID)
	assert.Equal(t, "done", shown.Status)
	require.NotNil(t, shown.Workflow)
	assert.Equal(t, "done", shown.Workflow.Stage)
	child := e.h.ticket(t, "ticket", "show", filed.ID)
	assert.Equal(t, "done", child.Status)
}

// agentOnceStarted is e.agent for a command that moves the agent (a review
// hand-off), which is refused while its start is still settling: the
// kick-off has landed, so the start is all but done, but nothing outside
// the agents package can see the moment it is. The refusal says to try
// again; it is tried a bounded number of times, each a whole CLI round trip.
func (e *e2e) agentOnceStarted(s *fake.Session, args ...string) {
	e.t.Helper()
	for range 50 {
		r := e.agentRun(s, args...)
		if r.Code == 0 {
			return
		}
		require.Contains(e.t, r.Stderr, "is starting or being resumed; try again in a moment", "slop-bot %v: %s%s", args, r.Stdout, r.Stderr)
	}
	e.t.Fatalf("slop-bot %v: the agent's start never settled", args)
}

// next is the next agent session the daemon starts, its kick-off checked
// for want.
func (e *e2e) next(want string) *fake.Session {
	e.t.Helper()
	s, err := e.ctl.Next(e.ctx())
	require.NoError(e.t, err)
	kick, err := s.Expect(e.ctx(), fake.RepUser)
	require.NoError(e.t, err)
	require.Contains(e.t, kick.Text, want)
	return s
}

// agentTicket is e.agent for a command that prints a ticket.
func (e *e2e) agentTicket(s *fake.Session, args ...string) api.Ticket {
	e.t.Helper()
	r := e.agent(s, append(args, "--json")...)
	var tk api.Ticket
	require.NoError(e.t, json.Unmarshal([]byte(r.Stdout), &tk), r.Stdout)
	return tk
}
