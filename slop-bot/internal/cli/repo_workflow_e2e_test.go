package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/ticketservertest"
)

// sampleRepos are two disposable git repos, trial and plain, and the
// config lines that name them with their own team workflow defaults.
type sampleRepos struct {
	trial, plain, ws string
}

func newSampleRepos(t *testing.T) *sampleRepos {
	t.Helper()
	home := realTempDir(t)
	r := &sampleRepos{trial: filepath.Join(home, "trial"), plain: filepath.Join(home, "plain"), ws: filepath.Join(home, "ws")}
	// Each is a clone, so its agents' branches have an origin/main to
	// count their commits from.
	for _, dir := range []string{r.trial, r.plain} {
		seed := dir + "-origin"
		gitRepo(t, seed)
		out, err := exec.Command("git", "clone", "-q", seed, dir).CombinedOutput() // #nosec G204 -- the test's own git call
		require.NoError(t, err, "git clone: %s", out)
	}
	return r
}

// config is the repos' lines, global the workflow.enabled line (or none),
// and trial/plain each repo's own default: "" inherits.
func (r *sampleRepos) config(global, trial, plain string) string {
	own := func(v string) string {
		if v == "" {
			return ""
		}
		return ", workflow: {enabled: " + v + "}"
	}
	cfg := fmt.Sprintf("workspace_dir: %s\nrepos:\n  - {name: trial, path: %s%s}\n  - {name: plain, path: %s%s}\n",
		r.ws, r.trial, own(trial), r.plain, own(plain))
	if global != "" {
		cfg += "workflow: {enabled: " + global + "}\n"
	}
	return cfg
}

const agentCfg = "user: ada\nharnesses: {claude-code: {}}\n"

// With the global default off, a ticket filed in trial, whose own default
// is on, runs the whole team workflow: lead, dev, reviewer and the lead's
// close.
func TestARepoDefaultPutsATicketThroughTheTeamWorkflowWithTheGlobalOff(t *testing.T) {
	t.Parallel()
	repos := newSampleRepos(t)
	e := newE2EWithConfig(t, agentCfg+repos.config("false", "true", ""))
	epic := e.h.ticket(t, "ticket", "create", "--title", "Build auth", "--assign", "--repo", "trial", "--repo", "plain")
	require.NotNil(t, epic.Workflow, "trial's default put it in")
	assert.Equal(t, &api.WorkflowChoice{In: true, Source: "repo", Repo: "trial"}, epic.WorkflowChoice)
	runEpicToClose(t, e, &epic, false)
}

// With the global default on, a ticket filed in a repo whose own default
// is off is a single agent's from start to done, and what its agent files
// stays outside the workflow even in a repo whose default is on.
func TestARepoDefaultKeepsATicketSingleAgentWithTheGlobalOn(t *testing.T) {
	t.Parallel()
	repos := newSampleRepos(t)
	e := newE2EWithConfig(t, agentCfg+repos.config("true", "true", "false"))
	s, tk := e.started("--repo", "plain")
	require.Nil(t, tk.Workflow)
	assert.Equal(t, &api.WorkflowChoice{In: false, Source: "repo", Repo: "plain"}, tk.WorkflowChoice)
	follow := e.agentTicket(s, "ticket", "create", "--title", "follow-up", "--repo", "trial")
	assert.Nil(t, follow.Workflow, "an agent outside files outside, even in trial")
	assert.Equal(t, "parent", follow.WorkflowChoice.Source)
	argv := append([]string{"/usr/bin/env", fakeReexec + "=", cliReexec + "=1", e.self}, "review", "submit", "--note", "no PR")
	r, err := s.Do(e.ctx(), fake.Command{Cmd: fake.CmdRun, Argv: argv})
	require.NoError(t, err)
	assert.NotZero(t, r.Code, "no workflow to submit to")
	assert.Contains(t, r.Stdout+r.Stderr, "filed outside the workflow")
	e.agent(s, "done", "--summary", "done alone")
	e.do(s, fake.CmdTurnEnd)
	e.await("agent.finished", func(ev *api.Event) bool { return ev.Ticket == tk.ID })
	shown := e.h.ticket(t, "ticket", "show", tk.ID)
	assert.Equal(t, "done", shown.Status)
	assert.Nil(t, shown.Workflow)
}

// The CLI says what decided each filing; a reload resets a repo to inherit
// or flips it, and neither it, a restart, nor editing a ticket's repos
// moves a ticket already filed. MCP files the same way.
func TestRepoWorkflowDefaultsThroughTheCLIReloadAndRestart(t *testing.T) {
	t.Parallel()
	repos := newSampleRepos(t)
	e := newE2EWithConfig(t, agentCfg+repos.config("", "true", ""))
	h := e.h
	file := func(want string, args ...string) string {
		t.Helper()
		out := h.ok(t, append([]string{"ticket", "create", "--title", "t"}, args...)...)
		assert.Contains(t, out, want)
		id := strings.TrimSuffix(strings.Fields(strings.TrimPrefix(out, "# "))[0], ":")
		return id
	}
	in := map[string]bool{}
	in[file("- team workflow: in (repo trial's default, repos[].workflow.enabled)", "--repo", "trial")] = true
	in[file("- team workflow: out (the default, workflow.enabled, not set)", "--repo", "plain", "--repo", "trial")] = false
	in[file("- team workflow: out (your choice)", "--repo", "trial", "--workflow=false")] = false
	in[file("- team workflow: in (a workflow kind or parent)", "--repo", "plain", "--kind", "epic")] = true
	viaMCP := mcpCreate(t, h, map[string]any{"title": "from mcp", "repos": []string{"trial"}})
	assert.Equal(t, &api.WorkflowChoice{In: true, Source: "repo", Repo: "trial"}, viaMCP.WorkflowChoice)
	in[viaMCP.ID] = true
	viaMCP = mcpCreate(t, h, map[string]any{"title": "mcp out", "repos": []string{"trial"}, "workflow": false})
	assert.Equal(t, &api.WorkflowChoice{In: false, Source: "choice"}, viaMCP.WorkflowChoice)
	in[viaMCP.ID] = false
	assertPlaces := func(when string) {
		t.Helper()
		for id, want := range in {
			tk := h.ticket(t, "ticket", "show", id)
			assert.Equal(t, want, tk.Workflow != nil, "ticket %s %s", id, when)
			if want {
				assert.Equal(t, "lead_intake", tk.Workflow.Stage, "ticket %s %s", id, when)
			}
		}
	}

	// Reset trial to inherit: new filings in trial follow the global off.
	require.NoError(t, os.WriteFile(h.config, []byte(agentCfg+repos.config("", "", "")), 0o600))
	assert.Contains(t, h.ok(t, "config", "reload"), "repos.trial")
	in[file("- team workflow: out (the default, workflow.enabled, not set)", "--repo", "trial")] = false
	assertPlaces("after resetting trial to inherit")

	// Flip it the other way: global on, trial off.
	require.NoError(t, os.WriteFile(h.config, []byte(agentCfg+repos.config("true", "false", "")), 0o600))
	h.ok(t, "config", "reload")
	in[file("- team workflow: out (repo trial's default, repos[].workflow.enabled)", "--repo", "trial")] = false
	in[file("- team workflow: in (the default, workflow.enabled, from the config file)", "--repo", "plain")] = true
	assertPlaces("after flipping the defaults")

	// Editing repos, so another repo is primary, never moves a ticket in
	// or out.
	for id := range in {
		h.ok(t, "ticket", "set", id, "--repo", "plain", "--repo", "trial")
	}
	assertPlaces("after editing their repos")

	e.stop()
	e.restart()
	assertPlaces("after a restart")
}

// mcpCreate files a ticket through `slop-bot mcp`'s ticket_create.
func mcpCreate(t *testing.T, h *harness, args map[string]any) api.Ticket {
	t.Helper()
	call, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "ticket_create", "arguments": args}})
	require.NoError(t, err)
	h.deps.Stdin = strings.NewReader(string(call) + "\n")
	defer func() { h.deps.Stdin = nil }()
	var resp struct {
		Result mcpToolResult `json:"result"`
	}
	require.NoError(t, json.Unmarshal([]byte(h.ok(t, "mcp")), &resp))
	require.False(t, resp.Result.IsError, "%+v", resp.Result)
	require.Len(t, resp.Result.Content, 1)
	var tk api.Ticket
	require.NoError(t, json.Unmarshal([]byte(resp.Result.Content[0].Text), &tk))
	return tk
}

// workflowHost is a slop-bot on a shared ticket server with its own
// clones of trial and plain, and its own defaults for them.
type workflowHost struct {
	*host
	repos *sampleRepos
	base  string
}

func newWorkflowHost(t *testing.T, srv *ticketservertest.Server, name, global, trial string) *workflowHost {
	t.Helper()
	h := newHarness(t)
	machine := machineID(t, h)
	repos := newSampleRepos(t)
	// Room for the role pools beside the normal ones, on either default.
	base := strings.Replace(serverConfig(name, srv.URL(), srv.TokenFile("ada", machine)), "max_live: 20", "max_live: 40", 1)
	cfg := base + repos.config(global, trial, "")
	return &workflowHost{host: &host{e2e: newE2EFrom(t, h, cfg, newFastClock()), name: name, machine: machine}, repos: repos, base: base}
}

// Two hosts on one ticket server disagree on every default. Each filing's
// place is decided where it is filed and holds on the other host, which
// schedules it by its row and not its own defaults, through a reload and
// a restart.
func TestHostsThatDisagreeOnDefaultsHonourEachOthersFilings(t *testing.T) {
	t.Parallel()
	srv := ticketservertest.New(t)
	den := newWorkflowHost(t, srv, "den", "false", "true")
	attic := newWorkflowHost(t, srv, "attic", "true", "false")

	// Filed on den, where trial is on; worked on attic, where it is off.
	epic := den.create("Trial epic", "--repo", "trial", "--need", "host:attic")
	require.NotNil(t, epic.Workflow)
	assert.Equal(t, "repo", epic.WorkflowChoice.Source)
	// Filed on attic, where trial is off; worked on den, where it is on.
	single := attic.create("Plain work", "--repo", "trial", "--need", "host:den")
	assert.Nil(t, single.Workflow)
	assert.Equal(t, &api.WorkflowChoice{In: false, Source: "repo", Repo: "trial"}, single.WorkflowChoice)

	lead := attic.next("You are the lead for epic ticket " + epic.ID)
	attic.do(lead, fake.CmdTurnStart)
	worker := den.next("You've been assigned ticket " + single.ID)
	den.do(worker, fake.CmdTurnStart)

	// Each host sees the other's filing as it was filed.
	for _, h := range []*workflowHost{den, attic} {
		assert.NotNil(t, h.h.ticket(t, "ticket", "show", epic.ID).Workflow, "on %s", h.name)
		assert.Nil(t, h.h.ticket(t, "ticket", "show", single.ID).Workflow, "on %s", h.name)
	}

	// Both hosts swap their defaults; den restarts too. Nothing moves.
	require.NoError(t, os.WriteFile(den.h.config, []byte(den.base+den.repos.config("true", "false", "")), 0o600))
	den.h.ok(t, "config", "reload")
	require.NoError(t, os.WriteFile(attic.h.config, []byte(attic.base+attic.repos.config("false", "true", "")), 0o600))
	attic.h.ok(t, "config", "reload")
	den.do(worker, fake.CmdTurnEnd)
	den.stop()
	den.restart()
	for _, h := range []*workflowHost{den, attic} {
		e := h.h.ticket(t, "ticket", "show", epic.ID)
		require.NotNil(t, e.Workflow, "on %s", h.name)
		assert.Equal(t, "epic", e.Workflow.Kind)
		assert.Nil(t, h.h.ticket(t, "ticket", "show", single.ID).Workflow, "on %s", h.name)
	}

	// The lead's hand-off works as on any epic: its child is a task, which
	// attic's dev pool takes.
	child := attic.agentTicket(lead, leadTicketCreate(t, epic.ID, "Login form", "the form")...)
	require.NotNil(t, child.Workflow)
	assert.Equal(t, "task", child.Workflow.Kind)
	assert.Equal(t, epic.ID, child.Workflow.EpicID)
}
