package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
)

func (h *harness) ok(t *testing.T, args ...string) string {
	t.Helper()
	code := h.run(t, args...)
	require.Equal(t, 0, code, "slop-bot %v: %s", args, h.err.String())
	return h.out.String()
}

func (h *harness) ticket(t *testing.T, args ...string) api.Ticket {
	t.Helper()
	var tk api.Ticket
	require.NoError(t, json.Unmarshal([]byte(h.ok(t, append(args, "--json")...)), &tk))
	return tk
}

func TestARepoNotInTheConfigIsRefused(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	require.NoError(t, os.WriteFile(h.config, []byte("user: ada\nharnesses: {claude-code: {}}\n"+
		"repos: [{name: app, path: "+filepath.Join(h.home, "app")+"}]\n"), 0o600))
	startDaemon(t, h)

	assert.Equal(t, exitDataErr, h.run(t, "ticket", "create", "--title", "t", "--repo", "app", "--repo", "typo"))
	assert.Contains(t, h.err.String(), `repo "typo" isn't in this machine's config (repos: app)`)
	tk := h.ticket(t, "ticket", "create", "--title", "t", "--repo", "app")
	assert.Equal(t, exitDataErr, h.run(t, "ticket", "set", tk.ID, "--repo", "app", "--repo", "app"))
	assert.Contains(t, h.err.String(), `repo "app" is named twice`)
	assert.Equal(t, exitDataErr, h.run(t, "ticket", "set", tk.ID, "--repo", "typo"))
	assert.Contains(t, h.ok(t, "ticket", "show", tk.ID), "app")
}

func TestTicketLifecycleThroughTheCLI(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	require.NoError(t, os.WriteFile(h.config, []byte("user: ada\nharnesses: {claude-code: {}, pi: {}}\n"+
		"repos: [{name: app, path: "+filepath.Join(h.home, "app")+"}]\n"), 0o600))
	startDaemon(t, h)

	first := h.ticket(t, "ticket", "create", "--title", "Add export", "--body", "CSV, please", "--harness", "pi", "--effort", "low", "--repo", "app", "--assign")
	assert.Equal(t, "preparing", first.Status)
	assert.Equal(t, "ada", first.Assignee, "--assign is slop-bot's configured user")
	assert.Equal(t, api.AgentSpec{Harness: "pi", Effort: "low"}, first.Agent)
	assert.Equal(t, api.Principal{Kind: "user"}, first.CreatedBy)

	second := h.ticket(t, "ticket", "create", "--title", "Schema first", "--status", "open")
	out := h.ok(t, "ticket", "block", first.ID, "--on", second.ID)
	assert.Contains(t, out, first.ID+" now waits on "+second.ID)

	shown := h.ticket(t, "ticket", "show", first.ID)
	require.NotNil(t, shown.Blockers)
	require.Len(t, shown.Blockers.BlockedBy, 1)
	assert.Equal(t, second.ID, shown.Blockers.BlockedBy[0].Ticket.ID)

	text := h.ok(t, "ticket", "show", first.ID)
	assert.Contains(t, text, "# "+first.ID+": Add export")
	assert.Contains(t, text, "waits on "+second.ID)
	assert.Contains(t, text, "CSV, please")

	list := h.ok(t, "ticket", "list", "--mine")
	assert.Contains(t, list, "Add export")
	assert.NotContains(t, list, "Schema first", "unassigned")
	assert.Contains(t, list, "blocked")

	set := h.ticket(t, "ticket", "set", first.ID, "--auto-merge", "--urgent", "--reason", "main is red")
	assert.True(t, set.AutoMerge)
	assert.True(t, set.Urgent)

	bg := h.ticket(t, "ticket", "create", "--title", "Pay down lint debt", "--background")
	assert.True(t, bg.Background)
	assert.Contains(t, h.ok(t, "ticket", "show", bg.ID), "- background: true")
	assert.Contains(t, h.ok(t, "ticket", "list"), "background")
	cleared := h.ticket(t, "ticket", "set", bg.ID, "--background=false")
	assert.False(t, cleared.Background)
	assert.Equal(t, exitDataErr, h.run(t, "ticket", "set", first.ID, "--background"))
	assert.Contains(t, h.err.String(), "either urgent or background")

	h.ok(t, "ticket", "comment", first.ID, "Decided: CSV only, no XLSX")
	assert.Contains(t, h.ok(t, "ticket", "show", first.ID), "Decided: CSV only, no XLSX")

	assert.Contains(t, h.ok(t, "ticket", "unblock", first.ID, "--on", second.ID), "no longer waits on")
	assert.Contains(t, h.ok(t, "ticket", "unblock", first.ID, "--on", second.ID), "wasn't waiting on")

	assert.Contains(t, h.ok(t, "ticket", "assign", second.ID), "assignee: ada")
	assert.Contains(t, h.ok(t, "ticket", "cancel", second.ID), "cancelled")
}

// "Not now" is for what an agent filed; the user's own ticket never asks.
func TestATicketOfTheUsersOwnCantBePutOff(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	startDaemon(t, h)
	own := h.ticket(t, "ticket", "create", "--title", "mine")
	assert.Equal(t, exitDataErr, h.run(t, "ticket", "put-off", own.ID))
	assert.Contains(t, h.err.String(), "only an unfinished ticket an agent filed")
	assert.NotEqual(t, 0, h.run(t, "ticket", "put-off", own.ID, "--undo", "--reason", "x"))
	assert.False(t, h.ticket(t, "ticket", "put-off", own.ID, "--undo").PutOff)
}

func TestAPutOffTicketSaysSo(t *testing.T) {
	t.Parallel()
	tk := &api.Ticket{ID: "9", Title: "Follow up", PutOff: true, PutOffReason: "after the release"}
	assert.Equal(t, "put-off", flags(tk))
	var b strings.Builder
	require.NoError(t, writeTicket(&b, tk))
	assert.Contains(t, b.String(), "- put off: true (after the release)\n")
}

func TestABadAgentSpecIsRefusedAtFilingAndEdit(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	startDaemon(t, h)

	assert.Equal(t, exitDataErr, h.run(t, "ticket", "create", "--title", "x", "--harness", "agy"))
	assert.Contains(t, h.err.String(), `harness "agy" isn't configured on this machine`)

	assert.Equal(t, exitDataErr, h.run(t, "ticket", "create", "--title", "x", "--effort", "minimal"))
	assert.Contains(t, h.err.String(), `effort "minimal" isn't one claude-code accepts`, "blank harness resolves to default_harness")

	tk := h.ticket(t, "ticket", "create", "--title", "x")
	assert.Equal(t, exitDataErr, h.run(t, "ticket", "set", tk.ID, "--harness", "cursor"))
	assert.Contains(t, h.err.String(), `harness "cursor"`)
}

func TestSettingOneAgentFieldKeepsTheOthers(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	startDaemon(t, h)

	tk := h.ticket(t, "ticket", "create", "--title", "x", "--harness", "pi", "--model", "m1")
	set := h.ticket(t, "ticket", "set", tk.ID, "--effort", "low")
	assert.Equal(t, api.AgentSpec{Harness: "pi", Model: "m1", Effort: "low"}, set.Agent)
	assert.Equal(t, set.Agent, h.ticket(t, "ticket", "show", tk.ID).Agent, "persisted, not just echoed")

	cleared := h.ticket(t, "ticket", "set", tk.ID, "--model", "")
	assert.Equal(t, api.AgentSpec{Harness: "pi", Effort: "low"}, cleared.Agent, "an explicit empty clears just that field")
}

func TestTicketErrorsCarryTheReason(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	startDaemon(t, h)
	assert.Equal(t, exitNoInput, h.run(t, "ticket", "show", "999"))
	assert.Contains(t, h.err.String(), "not found")
	a := h.ticket(t, "ticket", "create", "--title", "a")
	b := h.ticket(t, "ticket", "create", "--title", "b", "--blocked-on", a.ID)
	assert.Equal(t, 1, h.run(t, "ticket", "block", a.ID, "--on", b.ID))
	assert.Contains(t, h.err.String(), "cycle")
}

// A fake can receive its first message before the daemon releases the
// ticket's start slot. Retry only that refusal, as the CLI advises.
func (e *e2e) moveAfterStart(ticket, harness string) int {
	e.t.Helper()
	ctx := e.ctx()
	for {
		code := e.h.run(e.t, "ticket", "move", ticket, "--harness", harness)
		if code == 0 || !strings.Contains(e.h.err.String(), "is starting or being resumed") {
			return code
		}
		require.NoError(e.t, ctx.Err(), e.h.err.String())
	}
}

// A move through the CLI and the daemon: the agent stops, the next starts
// on the other harness with a handover, and `ticket show` lists both.
func TestMovingATicketThroughTheCLI(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.fakes = []string{"claude-code", "codex"}
	e := newE2EFrom(t, h, "user: ada\nharnesses: {claude-code: {}, codex: {}}\n", nil)
	s, tk := e.started()
	e.agent(s, "ask", "CSV or XLSX?")
	e.do(s, fake.CmdTurnEnd)
	e.await("agent.state", toState("waiting_user"))

	assert.Equal(t, exitUsage, e.h.run(t, "ticket", "move", tk.ID), "the harness is required")
	require.Zero(t, e.moveAfterStart(tk.ID, "codex"), e.h.err.String())
	assert.Contains(t, e.h.out.String(), "moving ticket "+tk.ID+" from claude-code to codex")
	next, err := e.ctl.Next(e.ctx())
	require.NoError(t, err)
	kick, err := next.Expect(e.ctx(), fake.RepUser)
	require.NoError(t, err)
	assert.Contains(t, kick.Text, "## Handover")
	assert.Contains(t, kick.Text, "CSV or XLSX?")

	shown := e.h.ok(t, "ticket", "show", tk.ID)
	assert.Contains(t, shown, "- agent: harness=codex")
	assert.Contains(t, shown, "- harnesses:\n")
	assert.Regexp(t, `  - .*: claude-code, \S+ done, moved to codex\n  - .*: codex, \S+ \w+\n`, shown)

	assert.NotEqual(t, 0, e.moveAfterStart(tk.ID, "codex"))
	assert.Contains(t, e.h.err.String(), "already runs codex")
	r := e.agentRun(next, "ticket", "move", tk.ID, "--harness", "claude-code")
	assert.NotEqual(t, 0, r.Code, "an agent can't move a ticket")
}

func TestATicketShowsItsHarnesses(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	start := time.Date(2026, 12, 18, 9, 30, 0, 0, time.UTC)
	require.NoError(t, writeTicket(&b, &api.Ticket{ID: "7", Title: "t", Harnesses: []api.HarnessRun{
		{Agent: "t7-a", Spec: api.AgentSpec{Harness: "claude-code", Model: "claude-opus-5-5"}, State: "done", Started: start, MovedTo: "codex"},
		{Agent: "t7-b", Spec: api.AgentSpec{Harness: "codex", Effort: "high"}, State: "working", Started: start.Add(time.Hour)},
	}}))
	assert.Contains(t, b.String(), "- harnesses:\n"+
		"  - 2026-12-18 09:30: claude-code claude-opus-5-5, t7-a done, moved to codex\n"+
		"  - 2026-12-18 10:30: codex (high), t7-b working\n")
}
