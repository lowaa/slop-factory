package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/doctor/doctortest"
	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
)

// newE2EWithFakes is newE2EWithConfig with the fake run as each of names.
func newE2EWithFakes(t *testing.T, cfg string, names ...string) *e2e {
	t.Helper()
	h := newHarness(t)
	h.fakes = names
	return newE2EFrom(t, h, cfg, nil)
}

// spawnedOn is the harness ticket's agent was spawned on, once it has
// been, its session taken off the controller.
func (e *e2e) spawnedOn(ticket string) string {
	e.t.Helper()
	_, err := e.ctl.Next(e.ctx())
	require.NoError(e.t, err)
	ev := e.await(api.EventSpawned, func(ev *api.Event) bool { return ev.Ticket == ticket })
	var p api.SpawnedPayload
	require.NoError(e.t, json.Unmarshal(ev.Payload, &p))
	return p.Harness
}

// The user switches the default while agents run: unstarted tickets that
// leave their harness blank follow it, and nothing else moves. The switch
// outlives a restart, and a reset goes back to the file's.
func TestTheDefaultHarnessIsSwitchedLiveAndKept(t *testing.T) {
	t.Parallel()
	e := newE2EWithFakes(t, "user: ada\ndefault_harness: claude-code\nharnesses: {claude-code: {}, pi: {}}\n", "claude-code", "pi")
	assert.Equal(t, "default harness: claude-code (the config file's default_harness)\n", e.h.ok(t, "harness", "default"))
	before := e.h.ticket(t, "ticket", "create", "--title", "before", "--assign")
	assert.Equal(t, "claude-code", e.spawnedOn(before.ID))

	assert.Contains(t, e.h.ok(t, "harness", "default", "pi"),
		"default harness: pi (switched with `slop-bot harness default`; the config file's is claude-code)")
	assert.Contains(t, e.h.ok(t, "status"), "default harness: pi (switched")
	after := e.h.ticket(t, "ticket", "create", "--title", "after", "--assign")
	assert.Equal(t, "pi", e.spawnedOn(after.ID), "a blank harness follows the new default")
	named := e.h.ticket(t, "ticket", "create", "--title", "named", "--harness", "claude-code", "--assign")
	assert.Equal(t, "claude-code", e.spawnedOn(named.ID), "a ticket that named its harness keeps it")

	var st api.Status
	require.NoError(t, json.Unmarshal([]byte(e.h.ok(t, "status", "--json")), &st))
	harnessOf := map[string]string{}
	for _, a := range st.Agents {
		harnessOf[a.Ticket] = a.Harness
	}
	assert.Equal(t, map[string]string{before.ID: "claude-code", after.ID: "pi", named.ID: "claude-code"}, harnessOf,
		"the agent started before the switch stays where its conversation is")

	for _, tk := range []api.Ticket{before, after, named} {
		e.h.ok(t, "ticket", "cancel", tk.ID)
		e.await(api.EventFinished, func(ev *api.Event) bool { return ev.Ticket == tk.ID })
	}
	e.stop()
	e.restart()
	assert.Contains(t, e.h.ok(t, "harness", "default"), "default harness: pi (switched", "kept in state.db")
	assert.Equal(t, "default harness: claude-code (the config file's default_harness)\n", e.h.ok(t, "harness", "default", "--reset"))
	assert.NotContains(t, e.h.ok(t, "status"), "default harness:", "status shows it only when switched")

	events := e.h.ok(t, "events")
	assert.Contains(t, events, `"payload":{"by":"user","old":"claude-code","new":"pi","source":"override"}`)
	assert.Contains(t, events, `"payload":{"by":"user","old":"pi","new":"claude-code","source":"file"}`)
}

func TestTheDefaultMustBeAHarnessTheDaemonRuns(t *testing.T) {
	t.Parallel()
	// pi is configured, but no fake runs as it: it isn't loaded.
	e := newE2EWithConfig(t, "user: ada\nharnesses: {claude-code: {}, pi: {}}\n")
	assert.Equal(t, exitFailed, e.h.run(t, "harness", "default", "pi"))
	assert.Contains(t, e.h.err.String(), "pi is configured, but this daemon can't run it")
	assert.Equal(t, exitDataErr, e.h.run(t, "harness", "default", "codex"))
	assert.Contains(t, e.h.err.String(), `"codex" (configured: claude-code, pi)`)
	assert.Equal(t, exitUsage, e.h.run(t, "harness", "default", "pi", "--reset"))
	assert.Equal(t, exitDataErr, e.h.run(t, "harness", "default", ""))
	assert.Contains(t, e.h.ok(t, "harness", "default"), "claude-code (slop-bot's default: the config file sets no default_harness)")
}

// The config file gains a harness and a repo, then loses the harness; a
// reload applies each without a restart, and refuses to take a harness
// from under an agent that runs on it.
func TestAReloadAddsAndRemovesHarnessesAndRepos(t *testing.T) {
	t.Parallel()
	const base = "user: ada\nharnesses: {claude-code: {}}\n"
	e := newE2EWithFakes(t, base, "claude-code", "pi")
	config := func(harnesses, rest string) {
		require.NoError(t, os.WriteFile(e.h.config, []byte("user: ada\nharnesses: {"+harnesses+"}\n"+rest), 0o600))
	}
	list := e.h.ok(t, "harness", "list", "--no-check")
	assert.Regexp(t, `claude-code +\* +yes +\S+ +- +0`, list)
	assert.NotContains(t, list, "pi")
	assert.Equal(t, exitDataErr, e.h.run(t, "ticket", "create", "--title", "x", "--repo", "web"))
	assert.Equal(t, exitDataErr, e.h.run(t, "ticket", "create", "--title", "x", "--harness", "pi"))

	web := t.TempDir()
	config("claude-code: {}, pi: {}", "repos: [{name: web, path: "+web+"}]\nlog_level: debug\n")
	list = e.h.ok(t, "harness", "list", "--no-check")
	assert.Regexp(t, `pi +no \(reload\)`, list)
	assert.Contains(t, list, "pi: added in the config file; `slop-bot config reload` loads it")

	reload := e.h.ok(t, "config", "reload")
	assert.Contains(t, reload, "applied:\n  harnesses.pi added\n  repos.web added\n")
	assert.Regexp(t, `not applied, needs a restart:\n +log_level +info → debug`, reload)
	assert.Regexp(t, `pi +yes`, e.h.ok(t, "harness", "list", "--no-check"))
	e.h.ok(t, "ticket", "create", "--title", "x", "--repo", "web")

	// An agent on pi keeps it in until it ends.
	onPi := e.h.ticket(t, "ticket", "create", "--title", "on pi", "--harness", "pi", "--assign")
	assert.Equal(t, "pi", e.spawnedOn(onPi.ID))
	config("claude-code: {}", "repos: [{name: web, path: "+web+"}]\nlog_level: debug\n")
	assert.Equal(t, exitFailed, e.h.run(t, "config", "reload"))
	assert.Contains(t, e.h.err.String(), "config reload refused, so nothing was applied: harness pi has agents that haven't ended")
	assert.Regexp(t, `pi +yes`, e.h.ok(t, "harness", "list", "--no-check"), "still loaded")
	assert.Contains(t, e.h.ok(t, "harness", "list", "--no-check"), "pi: removed from the config file")

	e.h.ok(t, "ticket", "cancel", onPi.ID)
	e.await(api.EventFinished, func(ev *api.Event) bool { return ev.Ticket == onPi.ID })
	reload = e.h.ok(t, "config", "reload")
	assert.Contains(t, reload, "applied:\n  harnesses.pi removed\n")
	assert.NotContains(t, e.h.ok(t, "harness", "list", "--no-check"), "pi")

	events := e.h.ok(t, "events")
	assert.Contains(t, events, `"type":"config.reloaded"`)
	assert.Contains(t, events, `"applied":["harnesses.pi added","repos.web added"],"pending":["log_level"]`)
}

// Each harness is checked as doctor checks it, in this shell: claude-code
// passes, pi isn't installed.
func TestHarnessListRunsDoctorsChecks(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	cmds := doctortest.NewCommands()
	cmds.OnPath("claude", "/bin/claude")
	cmds.Answer("claude --version", &execx.Result{Stdout: "2.1.0 (Claude Code)\n"})
	cmds.Answer("claude auth status", &execx.Result{Stdout: `{"loggedIn":true,"authMethod":"claude.ai"}`})
	h.deps.Commands = cmds
	e := newE2EFrom(t, h, "user: ada\nharnesses: {claude-code: {model: opus}, pi: {}}\n", nil)

	list := e.h.ok(t, "harness", "list")
	assert.Regexp(t, `claude-code +\* +yes +stream-json +opus +0 +- +(ok|warn)`, list)
	assert.Regexp(t, `pi +no +\S+ +- +0 +- +FAIL`, list)
	assert.Contains(t, list, "pi: fail binary: pi isn't on PATH (fix: ")

	var l harnessListing
	require.NoError(t, json.Unmarshal([]byte(e.h.ok(t, "harness", "list", "--json")), &l))
	require.Len(t, l.Harnesses, 2)
	assert.Equal(t, "binary", l.Harnesses[0].Checks[0].Name)
	assert.Equal(t, "ok", l.Harnesses[0].Checks[0].Level)
	assert.NotContains(t, e.h.ok(t, "harness", "list", "--no-check"), "FAIL", "--no-check runs none")
}

// The daemon runs doctor's checks itself, in its own environment, so what
// fails is in status without anyone running `doctor`.
func TestStatusHasTheDaemonsFailingChecks(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.deps.Commands = doctortest.NewCommands() // nothing is installed
	e := newE2EFrom(t, h, "user: ada\nharnesses: {claude-code: {}}\n", nil)

	var out string
	testwait.Until(t, "the daemon's checks as it starts", func() bool {
		out = e.h.ok(t, "status")
		return strings.Contains(out, "failing check")
	})
	assert.Contains(t, out, "2 failing checks: `slop-bot doctor` says how to fix it")
	assert.Contains(t, out, "harness claude-code, binary: claude isn't on PATH")
	assert.Contains(t, out, "prerequisites, git: not on PATH")
	assert.NotContains(t, out, "platform", "a running daemon has passed those")
}

func TestAnAgentCantSwitchTheDefaultOrReload(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	s, _ := e.started()
	for _, userOnly := range [][]string{{"harness", "default"}, {"harness", "default", "claude-code"}, {"harness", "default", "--reset"}, {"config", "reload"}} {
		r := e.agentRun(s, userOnly...)
		assert.Equal(t, exitNoPerm, r.Code, "%v", userOnly)
	}
}

func TestSwitchReleasesAnUnstartedTicketFromTheOldPlanHold(t *testing.T) {
	t.Parallel()
	e := newE2EWithFakes(t, "user: ada\nharnesses: {claude-code: {}, pi: {}}\n", "claude-code", "pi")
	s, _ := e.started()
	_, err := s.Do(e.ctx(), fake.Command{Cmd: fake.CmdLimit, Used: 100})
	require.NoError(t, err)
	e.agent(s, "ask", "Continue?")
	e.do(s, fake.CmdTurnEnd)
	e.await("agent.state", toState("waiting_user"))
	assert.Regexp(t, `claude-code .*held `, e.h.ok(t, "harness", "list", "--no-check"))

	// A model prevents automatic fallback while the default is held.
	waiting := e.h.ticket(t, "ticket", "create", "--title", "queued", "--model", "shared", "--assign")
	e.await(api.EventHeld, func(ev *api.Event) bool { return ev.Ticket == waiting.ID })
	e.h.ok(t, "harness", "default", "pi")
	assert.Equal(t, "pi", e.spawnedOn(waiting.ID))
}

func TestReloadProtectsWorktreesAndAppliesTheFileDefaultAtomically(t *testing.T) {
	t.Parallel()
	home := realTempDir(t)
	repo, ws := filepath.Join(home, "src"), filepath.Join(home, "ws")
	gitRepo(t, repo)
	base := "user: ada\nworkspace_dir: " + ws + "\nharnesses: {claude-code: {}, pi: {}}\n"
	e := newE2EWithFakes(t, base+"repos: [{name: app, path: "+repo+"}]\n", "claude-code", "pi")
	s, tk := e.started("--repo", "app")
	require.NoError(t, os.WriteFile(e.h.config, []byte(base+"repos: [{name: app, path: "+repo+", watch_github: true}]\n"), 0o600))
	assert.Contains(t, e.h.ok(t, "config", "reload"), "repos.app changed", "watching GitHub touches no worktree")
	require.NoError(t, os.WriteFile(e.h.config, []byte(base+"default_harness: pi\n"), 0o600))
	assert.Equal(t, exitFailed, e.h.run(t, "config", "reload"))
	assert.Contains(t, e.h.err.String(), "repo app has agents' worktrees")
	assert.Contains(t, e.h.ok(t, "harness", "default"), "default harness: claude-code")

	e.agent(s, "done", "--summary", "Done.")
	e.do(s, fake.CmdTurnEnd)
	e.await(api.EventFinished, func(ev *api.Event) bool { return ev.Ticket == tk.ID })
	assert.Contains(t, e.h.ok(t, "config", "reload"), "repos.app removed")
	assert.Contains(t, e.h.ok(t, "harness", "default"), "default harness: pi")
	assert.Equal(t, exitDataErr, e.h.run(t, "ticket", "create", "--title", "missing", "--repo", "app"))
}
