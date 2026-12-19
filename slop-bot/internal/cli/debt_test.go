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

func (h *harness) debt(t *testing.T, args ...string) api.Debt {
	t.Helper()
	var d api.Debt
	require.NoError(t, json.Unmarshal([]byte(h.ok(t, append(args, "--json")...)), &d))
	return d
}

func (h *harness) debts(t *testing.T, args ...string) []api.Debt {
	t.Helper()
	var ds []api.Debt
	require.NoError(t, json.Unmarshal([]byte(h.ok(t, append([]string{"debt", "list", "--json"}, args...)...)), &ds))
	return ds
}

// An agent records the debt it notices against its ticket; a repeat
// returns the open item; a ticket filed to pay it down closes it when done,
// however it gets there.
func TestDebtIsRecordedByAnAgentAndPaidDownByATicket(t *testing.T) {
	t.Parallel()
	e := newE2EWithConfig(t, "user: ada\nharnesses: {claude-code: {}}\n"+
		"repos: [{name: app, path: "+filepath.Join(t.TempDir(), "app")+"}, {name: lib, path: "+filepath.Join(t.TempDir(), "lib")+"}]\n")
	h := e.h
	s, tk := e.started()

	r := e.agent(s, "debt", "add", "--repo", "app", "--where", "internal/retry.go:40", "--kind", "code",
		"Retry helper duplicated in two packages: fixes land in one only")
	assert.Equal(t, "recorded debt item 1\n", r.Stdout)
	r = e.agent(s, "debt", "add", "--repo", "app", "--where", "internal/retry.go:52", "retry helper duplicated in two packages, fixes land in one")
	assert.Contains(t, r.Stdout, "debt item 1 already says that (open): Retry helper duplicated")
	e.agent(s, "debt", "add", "--repo", "lib", "lib has no README")
	h.ok(t, "debt", "add", "--repo", "app", "Flaky e2e on slow machines")

	item := h.debt(t, "debt", "show", "1")
	assert.Equal(t, tk.ID, item.RecordedBy, "linked to the recording agent's ticket")
	assert.Equal(t, "internal/retry.go", item.Path)
	assert.Equal(t, 40, item.Line)
	assert.Equal(t, "code", item.Kind)
	assert.True(t, item.Open)
	assert.Empty(t, h.debt(t, "debt", "show", "3").RecordedBy, "the user's is no ticket's")

	list := h.ok(t, "debt", "list", "--repo", "app")
	assert.Contains(t, list, "internal/retry.go:40")
	assert.Contains(t, list, "Flaky e2e")
	assert.NotContains(t, list, "README")
	assert.Len(t, h.debts(t), 3)

	var st api.Status
	require.NoError(t, json.Unmarshal([]byte(h.ok(t, "status", "--json")), &st))
	assert.Equal(t, map[string]int{"app": 2, "lib": 1}, st.Debt)

	// The paydown ticket's agent runs; the user marks it done by hand.
	paydown := h.ticket(t, "ticket", "create", "--title", "merge the retry helpers", "--assign", "--debt", "1")
	assert.True(t, paydown.Background, "a debt paydown runs on spare capacity")
	assert.Contains(t, h.ok(t, "ticket", "show", paydown.ID), "- pays down debt 1 (app, open): Retry helper duplicated")
	linked := h.debt(t, "debt", "show", "1")
	assert.Equal(t, "paydown "+paydown.ID, debtState(&linked))
	assert.Equal(t, exitFailed, h.run(t, "ticket", "create", "--title", "again", "--debt", "1"))
	assert.Contains(t, h.err.String(), "already being paid down by another ticket")

	ps, err := e.ctl.Next(e.ctx())
	require.NoError(t, err)
	_, err = ps.Expect(e.ctx(), fake.RepUser)
	require.NoError(t, err)
	// Disabling new items leaves settlement of linked items in force.
	require.NoError(t, os.WriteFile(h.config, []byte(readFile(t, h.config)+"debt: {enabled: false}\n"), 0o600))
	h.ok(t, "config", "reload")
	for _, st := range []string{"open", "in_progress", "done"} {
		if cur := h.ticket(t, "ticket", "show", paydown.ID).Status; cur != st {
			h.ok(t, "ticket", "set", paydown.ID, "--status", st)
		}
	}
	e.await(api.EventFinished, func(ev *api.Event) bool { return ev.Ticket == paydown.ID })

	paid := h.debt(t, "debt", "show", "1")
	assert.False(t, paid.Open)
	assert.Equal(t, paydown.ID, paid.ClosedBy)
	assert.Contains(t, h.ok(t, "debt", "show", "1"), "fixed by ticket "+paydown.ID+": paid down by ticket "+paydown.ID)
	assert.Len(t, h.debts(t), 2, "closed items leave the default list")
	assert.Len(t, h.debts(t, "--all"), 3)

	// The agent closes one as not worth it, with its reason.
	closed := e.agent(s, "debt", "close", "2", "--reason", "lib is internal-only")
	assert.Equal(t, "closed debt item 2\n", closed.Stdout)
	assert.Equal(t, "lib is internal-only", h.debt(t, "debt", "show", "2").CloseReason)

	fixed := h.debt(t, "debt", "close", "3", "--reason", "covered by the retry fix", "--ticket", paydown.ID)
	assert.Equal(t, paydown.ID, fixed.ClosedBy)
	assert.Empty(t, h.debts(t, "--open"))
	assert.Len(t, h.ticket(t, "ticket", "show", paydown.ID).Debt, 2)
}

func TestDebtRefusalsExitAsTheirKind(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	require.NoError(t, os.WriteFile(h.config, []byte("user: ada\nharnesses: {claude-code: {}}\nrepos: [{name: app, path: "+filepath.Join(h.home, "app")+"}]\n"), 0o600))
	startDaemon(t, h)

	assert.Equal(t, exitDataErr, h.run(t, "debt", "add", "--repo", "typo", "x"))
	assert.Contains(t, h.err.String(), `repo "typo" isn't in this machine's config`)
	assert.Equal(t, exitDataErr, h.run(t, "debt", "add", "--repo", "app", "--kind", "vibes", "x"))
	assert.Equal(t, exitDataErr, h.run(t, "debt", "add", "--repo", "app", "--where", "/etc/passwd", "x"))
	assert.Equal(t, exitUsage, h.run(t, "debt", "add", "x"), "--repo is required")
	assert.Equal(t, exitNoInput, h.run(t, "debt", "show", "9"))
	assert.Equal(t, exitDataErr, h.run(t, "debt", "show", "nine"))
	assert.Equal(t, exitUsage, h.run(t, "debt", "list", "--open", "--all"))

	h.ok(t, "debt", "add", "--repo", "app", "x")
	assert.Equal(t, exitUsage, h.run(t, "debt", "close", "1"), "--reason is required")
	assert.Equal(t, exitNoInput, h.run(t, "debt", "close", "1", "--reason", "fixed", "--ticket", "99"), "no such ticket")
	assert.Equal(t, exitNoInput, h.run(t, "ticket", "create", "--title", "t", "--debt", "9"))
	assert.Empty(t, h.debts(t, "--all")[0].ClosedBy)
	h.ok(t, "debt", "close", "1", "--reason", "fixed")
	assert.Equal(t, exitFailed, h.run(t, "debt", "close", "1", "--reason", "again"))
	assert.Contains(t, h.err.String(), "closed")
	assert.Equal(t, exitFailed, h.run(t, "ticket", "create", "--title", "t", "--debt", "1"), "a closed item can't be paid down")
	var ts []api.Ticket
	require.NoError(t, json.Unmarshal([]byte(h.ok(t, "ticket", "list", "--json")), &ts))
	assert.Empty(t, ts, "a refused link files no ticket")
}

func TestADebtItemShowsItsWholeStory(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	at := time.Date(2026, 12, 18, 3, 4, 0, 0, time.UTC)
	require.NoError(t, writeDebt(&b, &api.Debt{
		ID: 4, Repo: "app", Path: "a.go", Line: 3, Kind: "test", Body: "untested\n", RecordedBy: "7", CreatedAt: at,
		ClosedAt: &at, CloseReason: "covered", ClosedBy: "9",
	}))
	assert.Equal(t, "# debt 4 (closed)\n\n- repo: app\n- where: a.go:3\n- kind: test\n- recorded by: ticket 7, 2026-12-18 03:04\n"+
		"- closed: 2026-12-18 03:04, fixed by ticket 9: covered\n\nuntested\n", b.String())
	assert.Equal(t, strings.Repeat("x", summaryMax-1)+"…", summary(strings.Repeat("x", summaryMax+5)+"\nmore"))
}

func TestDebtRecordingFollowsTheTargetRepoAcrossReloads(t *testing.T) {
	t.Parallel()
	cfg := "user: ada\nrepos: [{name: app, path: " + t.TempDir() + "}, {name: lib, path: " + t.TempDir() + "}]\n"
	e := newE2EWithConfig(t, cfg)
	h := e.h
	s, tk := e.started()
	e.agent(s, "debt", "add", "--repo", "app", "Original issue")
	paydown := h.ticket(t, "ticket", "create", "--title", "Fix original", "--debt", "1")
	original := h.debt(t, "debt", "show", "1")
	require.Equal(t, paydown.ID, original.Paydown)
	require.Equal(t, tk.ID, original.RecordedBy)

	reload := func(body string) string {
		t.Helper()
		require.NoError(t, os.WriteFile(h.config, []byte(body), 0o600))
		return h.ok(t, "config", "reload")
	}
	off := "debt: {enabled: false}\n" + strings.Replace(cfg, "name: lib", "name: lib, debt: {enabled: true}", 1)
	out := reload(off)
	assert.Contains(t, out, "debt.enabled")
	assert.Contains(t, out, "repos.lib")
	for _, body := range []string{"New issue", "Original issue"} {
		r := e.agentRun(s, "debt", "add", "--repo", "app", body)
		assert.Equal(t, exitNoPerm, r.Code)
		assert.Contains(t, r.Stderr, `agent debt recording is disabled for repo "app"`)
	}
	assert.Equal(t, []api.Debt{original}, h.debts(t, "--all"))
	e.agent(s, "debt", "add", "--repo", "lib", "Missing docs")
	assert.Equal(t, tk.ID, h.debt(t, "debt", "show", "2").RecordedBy)
	h.ok(t, "debt", "add", "--repo", "app", "Manual issue")
	assert.Empty(t, h.debt(t, "debt", "show", "3").RecordedBy)
	closed := h.debt(t, "debt", "close", "3", "--reason", "obsolete")
	assert.Equal(t, "obsolete", closed.CloseReason)
	assert.Len(t, h.debts(t, "--repo", "app"), 1)
	assert.Equal(t, original, h.debt(t, "debt", "show", "1"))

	reload(cfg)
	assert.Equal(t, closed, h.debt(t, "debt", "show", "3"))
	assert.Equal(t, original, h.debt(t, "debt", "show", "1"))
	e.agent(s, "debt", "add", "--repo", "app", "New issue")
	assert.Len(t, h.debts(t, "--all"), 4)
}

func (e *e2e) agentBriefing(ticket string) string {
	e.t.Helper()
	ev := e.await(api.EventSpawned, func(ev *api.Event) bool { return ev.Ticket == ticket })
	p, err := (&app{deps: e.h.deps}).paths()
	require.NoError(e.t, err)
	return readFile(e.t, filepath.Join(p.AgentDir(ev.Agent), "briefing.md"))
}

func TestDebtBriefingsFollowTheTicketRepos(t *testing.T) {
	t.Parallel()
	appRepo, libRepo := t.TempDir(), t.TempDir()
	gitRepo(t, appRepo)
	gitRepo(t, libRepo)
	e := newE2EWithConfig(t, "user: ada\nrepos: [{name: app, debt: {enabled: false}, path: "+appRepo+"}, {name: lib, path: "+libRepo+"}]\n")
	s, appTicket := e.started("--repo", "app")
	disabled := e.agentBriefing(appTicket.ID)
	assert.NotContains(t, disabled, "debt add")
	assert.NotContains(t, disabled, "Record debt")
	assert.Contains(t, disabled, "debt close")
	assert.Contains(t, disabled, "--debt <id>")
	assert.Equal(t, exitNoPerm, e.agentRun(s, "debt", "add", "--repo", "app", "issue").Code)

	for _, args := range [][]string{{"--repo", "lib"}, {"--repo", "app", "--repo", "lib"}, {}} {
		_, tk := e.started(args...)
		brief := e.agentBriefing(tk.ID)
		assert.Contains(t, brief, "only in `lib`.")
		assert.Contains(t, brief, "debt add --repo")
	}
}
