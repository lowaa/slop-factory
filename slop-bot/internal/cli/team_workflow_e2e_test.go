package cli

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/briefing"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
)

const (
	teamWorkflowCfg     = "user: ada\nharnesses: {claude-code: {}}\nworkflow: {enabled: true}\n"
	teamWorkflowOffCfg  = "user: ada\nharnesses: {claude-code: {}}\nworkflow: {enabled: false}\n"
	teamWorkflowAutoCfg = teamWorkflowOffCfg + "autonomy: {enabled: true, tickets_per_agent: 1}\n"
)

// The team workflow's whole path, as a team using it drives it: the lead
// files a task, a dev works it and submits, a fresh reviewer approves, the
// lead merges and closes the task, then submits the epic, which the user
// approves and the lead closes. Changes made for tickets outside the
// workflow must leave every step of it as it is.
func TestTheTeamWorkflowRunsFromEpicToClose(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		cfg      string
		explicit bool
		autonomy bool
	}{
		{name: "default on, autonomy off, user accepts", cfg: teamWorkflowCfg},
		{name: "default off with an explicit epic, autonomy off, user accepts", cfg: teamWorkflowOffCfg, explicit: true},
		{name: "default off with an explicit epic, autonomy on", cfg: teamWorkflowAutoCfg, explicit: true, autonomy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runTeamWorkflowEpicToClose(t, tc.cfg, tc.explicit, tc.autonomy)
		})
	}
}

func runTeamWorkflowEpicToClose(t *testing.T, cfg string, explicitEpic, autonomy bool) {
	t.Helper()
	e := newE2EWithConfig(t, cfg)
	args := []string{"ticket", "create", "--title", "Build auth", "--assign"}
	if explicitEpic {
		args = append(args, "--workflow")
	}
	epic := e.h.ticket(t, args...)
	runEpicToClose(t, e, &epic, autonomy)
}

// A dev can't submit commits as work without a PR. The ticket's repo has a
// default branch of its own name, so what it is measured against can only
// have come from that repo, not from the directory the daemon runs in.
func TestReviewSubmitWithoutAPRIsRefusedForCommitsInTheTicketsRepo(t *testing.T) {
	t.Parallel()
	home := realTempDir(t)
	seed, repo, ws := filepath.Join(home, "origin"), filepath.Join(home, "app"), filepath.Join(home, "ws")
	gitRepo(t, seed)
	git := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", args...).CombinedOutput() // #nosec G204 -- the test's own git calls
		require.NoError(t, err, "git %v: %s", args, out)
	}
	git("-C", seed, "branch", "-m", "submit-trunk")
	git("clone", "-q", seed, repo)
	e := newE2EWithConfig(t, teamWorkflowCfg+"workspace_dir: "+ws+"\nrepos: [{name: app, path: "+repo+"}]\n")
	tk := e.h.ticket(t, "ticket", "create", "--title", "Login form", "--kind", "task", "--assign", "--repo", "app")
	dev := e.next("You are the dev for ticket " + tk.ID)
	e.do(dev, fake.CmdTurnStart)
	wt := filepath.Join(ws, "t"+tk.ID+"-app")
	git("-C", wt, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "work")

	argv := []string{"/usr/bin/env", fakeReexec + "=", cliReexec + "=1", e.self, "review", "submit", "--note", "no PR"}
	r, err := dev.Do(e.ctx(), fake.Command{Cmd: fake.CmdRun, Argv: argv})
	require.NoError(t, err)
	assert.NotZero(t, r.Code)
	assert.Contains(t, r.Stdout+r.Stderr, "no commits on the branch")

	git("-C", wt, "reset", "-q", "--hard", "origin/submit-trunk")
	e.agent(dev, "review", "submit", "--note", "nothing to change after all")
	e.do(dev, fake.CmdTurnEnd)
	e.next("Review ticket " + tk.ID)
}

// runEpicToClose drives epic, filed in the workflow and assigned, from its
// lead's start to its close.
func runEpicToClose(t *testing.T, e *e2e, epic *api.Ticket, autonomy bool) {
	t.Helper()
	require.NotNil(t, epic.Workflow)
	assert.Equal(t, "epic", epic.Workflow.Kind)

	lead := e.next("You are the lead for epic ticket " + epic.ID)
	e.do(lead, fake.CmdTurnStart)
	// The command comes straight from the lead's RoleBrief: whatever the
	// briefing tells the lead to run is what this test runs.
	filed := e.agentTicket(lead, leadTicketCreate(t, epic.ID, "Login form", "the form and its route")...)
	assert.Equal(t, "preparing", filed.Status)
	require.NotNil(t, filed.Workflow)
	assert.Equal(t, "task", filed.Workflow.Kind)
	assert.Equal(t, epic.ID, filed.Workflow.EpicID)
	var leadAgent string
	if autonomy {
		// Autonomy on: the lead's filing is assigned and starts by itself.
		assert.Equal(t, "ada", filed.Assignee)
		e.agent(lead, "wait", "--note", "waiting for the login form")
		e.do(lead, fake.CmdTurnEnd)
		leadAgent = e.await("agent.state", toState("waiting_merge")).Agent
	} else {
		// Autonomy off: the lead's filing waits for the user; the lead asks
		// once listing it and ends its turn.
		assert.Empty(t, filed.Assignee)
		e.agent(lead, "ask", "I filed "+filed.ID+" (Login form); accept it to start its dev.")
		e.do(lead, fake.CmdTurnEnd)
		leadAgent = e.await("agent.state", toState("waiting_user")).Agent
		e.assertWaitingForUser(t, filed.ID)
		// The user accepts the filing; its dev starts.
		e.h.ok(t, "ticket", "assign", filed.ID, "me")
	}
	dev := e.next("You are the dev for ticket " + filed.ID)
	e.do(dev, fake.CmdTurnStart)
	e.agent(dev, "review", "submit", "--note", "form and route done, no PR for this one")
	e.do(dev, fake.CmdTurnEnd)

	reviewer := e.next("Review ticket " + filed.ID)
	e.do(reviewer, fake.CmdTurnStart)
	e.agent(reviewer, "review", "approve", "--note", "looks good")
	e.do(reviewer, fake.CmdTurnEnd)

	// The lead is woken to merge, and closes its child done.
	woken, err := lead.Expect(e.ctx(), fake.RepUser)
	require.NoError(t, err)
	assert.Contains(t, woken.Text, filed.ID+" (Login form) is approved and ready to merge")
	e.do(lead, fake.CmdTurnStart)
	closed := e.agentTicket(lead, "ticket", "set", filed.ID, "--status", "done", "--comment", "merged #7")
	assert.Equal(t, "done", closed.Status)
	require.NotNil(t, closed.Workflow)
	assert.Equal(t, "done", closed.Workflow.Stage)

	// The lead submits the epic; the user approves it; the lead closes it.
	e.agent(lead, "review", "submit", "--note", "the login form is merged")
	e.do(lead, fake.CmdTurnEnd)
	settled := "waiting_merge"
	if !autonomy {
		// The lead's ask is still open, so it settles waiting on the user.
		settled = "waiting_user"
	}
	e.await("agent.state", func(ev *api.Event) bool { return ev.Agent == leadAgent && toState(settled)(ev) })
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

// leadTicketCreate returns the ticket create command from the lead's actual
// RoleBrief, with its quoted title/body placeholders filled in.
func leadTicketCreate(t *testing.T, epicID, title, body string) []string {
	t.Helper()
	brief := briefing.RoleBrief(briefing.RoleLead, "slop-bot", epicID, "")
	const start = `"slop-bot ticket create --title`
	i := strings.Index(brief, start)
	require.NotEqual(t, -1, i, "the lead briefing has a ticket create command:\n%s", brief)
	cmd := brief[i+len(`"slop-bot `):]
	end := strings.Index(cmd, " [--")
	require.NotEqual(t, -1, end, "the lead's ticket create command ends before its optional flags:\n%s", brief)
	args := strings.Fields(cmd[:end])
	filled := []string{title, body}
	for i, tok := range args {
		if strings.Contains(tok, "...") {
			require.NotEmpty(t, filled, "too many placeholders in the lead's command")
			args[i], filled = filled[0], filled[1:]
		}
	}
	require.Empty(t, filled, "the lead's command should have title and body placeholders")
	return args
}

// assertWaitingForUser checks the status, Console attention and kanban ticket
// list all show a lead-filed child waiting for the user to accept it.
func (e *e2e) assertWaitingForUser(t *testing.T, ticket string) {
	t.Helper()
	status := e.h.ok(t, "status")
	assert.Contains(t, status, "agent-filed ticket waiting for you")
	assert.Contains(t, status, ticket)
	st, err := control.Call(e.ctx(), e.client(), api.StatusRoute, nil)
	require.NoError(t, err)
	require.NotNil(t, st.Attention)
	found := false
	for _, item := range st.Attention.Items {
		if item.Kind == "unassigned" && item.Ticket == ticket {
			found = true
		}
	}
	assert.True(t, found, "Console attention lists the waiting filing")
	list, err := control.Call(e.ctx(), e.client(), api.ListTicketsRoute, nil)
	require.NoError(t, err)
	found = false
	for _, tk := range *list {
		if tk.ID == ticket {
			found = true
		}
	}
	assert.True(t, found, "kanban's ticket list includes the waiting filing")
}
