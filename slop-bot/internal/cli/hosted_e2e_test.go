package cli

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpchost"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpchost/rpchosttest"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/sessionhost"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// hostedE2E is an e2e whose fake runs in a tmux session of its own, as the
// daemon runs the real programmatic harnesses.
type hostedE2E struct {
	*e2e
	tmux *sessionhost.Tmux
	host *rpchost.Host
}

func newHostedE2E(t *testing.T) *hostedE2E {
	t.Helper()
	h := newHarness(t)
	ctl, err := fake.NewController()
	require.NoError(t, err)
	self, err := os.Executable()
	require.NoError(t, err)
	host, tmux := rpchosttest.Host(t, &rpchosttest.Options{})
	transcripts := filepath.Join(h.home, "fake-transcripts")
	require.NoError(t, os.MkdirAll(transcripts, 0o700))
	h.builders["claude-code"] = fixed(&e2eHarness{
		Harness: &fake.Harness{
			Binary: self, Control: ctl.Socket(), TranscriptDir: transcripts, Host: host,
			Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{},
		},
		h: h,
	})
	stop := startDaemon(t, h)
	t.Cleanup(func() { _ = ctl.Close() })
	return &hostedE2E{e2e: &e2e{t: t, h: h, ctl: ctl, self: self, stop: stop, transcripts: transcripts}, tmux: tmux, host: host}
}

func (e *hostedE2E) sessions() []string {
	e.t.Helper()
	names, err := e.tmux.List(e.ctx())
	require.NoError(e.t, err)
	return names
}

func TestProgrammaticAgentStartsThroughRPCHostOnAnEmptyTmuxServer(t *testing.T) {
	h := newHarness(t)
	host := h.privateTmux(t)
	t.Setenv("HOME", h.home)
	t.Setenv("SSH_AUTH_SOCK", filepath.Join(h.runtime, "ssh-agent"))
	t.Setenv("HTTPS_PROXY", "http://proxy.invalid")
	e := newE2EFrom(t, h, "", nil)
	// Set TMPDIR after the controller has chosen its process-wide socket root.
	t.Setenv("TMPDIR", h.runtime)

	h.ticket(t, "ticket", "create", "--title", "Add export", "--assign")
	spawned := e.awaitExcept(api.EventSpawned, nil, func(ev *api.Event) bool {
		return ev.Type == api.EventSpawnFailed
	})
	names, err := host.List(e.ctx())
	require.NoError(t, err)
	require.Contains(t, names, rpchost.Session(ident.AgentID(spawned.Agent)), "no direct-child fallback")

	// A HOME inherited from the server would mask a missing wrapper environment.
	cmd := exec.CommandContext(e.ctx(), "tmux", "-L", h.tmuxSocket, "show-environment", "-g")
	cmd.Env = []string{}
	global, err := cmd.Output()
	require.NoError(t, err)
	// tmux adds PWD itself, even when started with an empty environment.
	for line := range strings.Lines(string(global)) {
		name, _, _ := strings.Cut(line, "=")
		assert.NotEqual(t, "HOME", name)
	}

	s, err := e.ctl.Next(e.ctx())
	require.NoError(t, err)
	_, err = s.Expect(e.ctx(), fake.RepUser)
	require.NoError(t, err)
	// These reach the harness separately, through its launch spec.
	r, err := s.Do(e.ctx(), fake.Command{Cmd: fake.CmdRun, Argv: []string{
		"sh", "-c", `printf '%s\n' "$SSH_AUTH_SOCK" "$HTTPS_PROXY" "$TMPDIR"`,
	}})
	require.NoError(t, err)
	require.Zero(t, r.Code, r.Stderr)
	assert.Equal(t, filepath.Join(h.runtime, "ssh-agent")+"\nhttp://proxy.invalid\n"+h.runtime+"\n", r.Stdout)
}

func TestAHostedAgentWorksATicketThroughTheDaemon(t *testing.T) {
	t.Parallel()
	e := newHostedE2E(t)
	s, agent := e.working("Add export")
	assert.Contains(t, e.sessions(), rpchost.Session(ident.AgentID(agent)), "its harness runs in a session of its own")

	e.agent(s, "done", "--summary", "Exported.")
	e.do(s, fake.CmdTurnEnd)
	e.await("agent.finished", nil)
	// Its stop closes stdin, which reaches the fake through the wrapper.
	testwait.Until(t, "the session to go with its agent", func() bool {
		return !slices.Contains(e.sessions(), rpchost.Session(ident.AgentID(agent)))
	})
	_, err := os.Stat(e.host.AgentDir(ident.AgentID(agent)))
	assert.ErrorIs(t, err, os.ErrNotExist, "and its files")
}

// `slop-bot rpc-host` is the wrapper: it exits with its harness's status,
// having recorded it.
func TestRPCHostExitsAsItsHarness(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	sh, err := exec.LookPath("sh")
	require.NoError(t, err)
	for script, want := range map[string]int{"exit 0": exitOK, "exit 3": 3} {
		dir := t.TempDir()
		for _, f := range []string{"stdin", "ctl"} {
			require.NoError(t, syscall.Mkfifo(filepath.Join(dir, f), 0o600))
		}
		spec, err := json.Marshal(map[string]any{"path": sh, "args": []string{"-c", script}, "dir": dir})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "spec.json"), spec, 0o600))
		assert.Equal(t, want, h.run(t, "rpc-host", dir), script)
		status, err := os.ReadFile(filepath.Join(dir, "exit"))
		require.NoError(t, err)
		assert.Equal(t, strconv.Itoa(want)+"\n", string(status))
	}
}

// restart stops the daemon, has during run what happens while it is away,
// and starts it again on the same state: the hosted session runs on
// through it, and the new daemon takes it back.
func (e *hostedE2E) restart(agent string, during func()) {
	e.t.Helper()
	e.stop()
	assert.Contains(e.t, e.sessions(), rpchost.Session(ident.AgentID(agent)), "the session outlives the daemon")
	if during != nil {
		during()
	}
	e.e2e.restart()
	resumed := e.await("agent.resumed", nil)
	assert.JSONEq(e.t, `{"adopted":true}`, string(resumed.Payload), "taken back, not resumed by id")
}

// noNewSession says the agent's harness wasn't started again: the
// conversation went on in the session the old daemon started.
func (e *hostedE2E) noNewSession() {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(e.ctx(), 200*time.Millisecond)
	defer cancel()
	_, err := e.ctl.Next(ctx)
	assert.ErrorIs(e.t, err, context.DeadlineExceeded, "no second session")
}

// A restart mid-turn leaves the turn running. What the harness does while
// no daemon reads (here, it asks permission) is heard by the next, once;
// what the old daemon heard isn't heard again. The agent is told of the
// restart in the same session, and finishes there.
func TestARestartedDaemonTakesBackAHostedAgentMidTurn(t *testing.T) {
	t.Parallel()
	e := newHostedE2E(t)
	s, agent := e.working("Add export")
	_, err := s.Do(e.ctx(), fake.Command{Cmd: fake.CmdPermission, Request: "req-1", Tool: "Bash", Text: `{"command":"ls"}`})
	require.NoError(t, err)
	e.await("agent.asked", nil)
	require.NotEmpty(t, e.h.ok(t, "allow", e.askID()))
	_, err = s.Expect(e.ctx(), fake.RepPermission)
	require.NoError(t, err)

	e.restart(agent, func() {
		_, err := s.Do(e.ctx(), fake.Command{Cmd: fake.CmdPermission, Request: "req-2", Tool: "Bash", Text: `{"command":"make"}`})
		require.NoError(t, err)
	})
	e.await("agent.state", toState("waiting_user"))
	require.NotEmpty(t, e.h.ok(t, "allow", e.askID()))
	// The restart's note is steered into the turn, before or after the
	// answer reaches it.
	got := map[string]*fake.Report{}
	for len(got) < 2 {
		r, err := s.Expect(e.ctx(), fake.RepPermission)
		require.NotNil(t, r, "%v", err)
		got[r.Rep] = r
	}
	require.Contains(t, got, fake.RepPermission)
	assert.Equal(t, "req-2", got[fake.RepPermission].ID)
	require.Contains(t, got, fake.RepUser)
	assert.Contains(t, got[fake.RepUser].Text, "slop-bot restarted while you worked")
	assert.Equal(t, 2, e.count("agent.asked", "1"), "each request asked once, across the restart")
	e.agent(s, "done", "--summary", "Exported.")
	e.do(s, fake.CmdTurnEnd)
	e.await("agent.finished", nil)
	e.noNewSession()
}

// askID is the one open permission ask's id.
func (e *hostedE2E) askID() string {
	e.t.Helper()
	asks := e.h.ok(e.t, "asks")
	_, rest, ok := strings.Cut(asks, "asks permission (ask ")
	require.True(e.t, ok, asks)
	id, _, _ := strings.Cut(rest, ",")
	return id
}

// Between turns, a restart leaves the agent waiting in the same session,
// which takes the answer when it comes.
func TestARestartedDaemonTakesBackAHostedAgentBetweenTurns(t *testing.T) {
	t.Parallel()
	e := newHostedE2E(t)
	s, agent := e.working("Add export")
	e.agent(s, "ask", "CSV or XLSX?")
	e.do(s, fake.CmdTurnEnd)
	e.await("agent.state", toState("waiting_user"))

	e.restart(agent, nil)
	e.h.ok(t, "tell", agent, "CSV")
	pointer, err := s.Expect(e.ctx(), fake.RepUser)
	require.NoError(t, err, "the answer reaches the same session")
	assert.Contains(t, pointer.Text, "CSV")
	assert.NotContains(t, pointer.Text, "restarted", "nothing was cut short")
	e.noNewSession()
}

// A permission ask pending at a restart stays open, and its answer reaches
// the request it was asked for.
func TestAPermissionAskSurvivesARestart(t *testing.T) {
	t.Parallel()
	e := newHostedE2E(t)
	s, agent, id := e.asking("touch x")

	e.restart(agent, nil)
	asks := e.h.ok(t, "asks")
	assert.Contains(t, asks, agent+" asks permission (ask "+id, "the same ask, still open")
	assert.Equal(t, 1, strings.Count(asks, "asks permission"), "asked once")
	assert.Contains(t, e.h.ok(t, "allow", id), "allowed: ask "+id)
	got, err := s.Expect(e.ctx(), fake.RepPermission)
	require.NoError(t, err)
	assert.Equal(t, "req-1", got.ID)
	assert.True(t, got.Allow)
	e.await("agent.state", toState("refining"))
	e.noNewSession()
}

// A harness that exits while no daemon reads is an exit the next daemon
// hears: the agent is recovered, resumed by id in a new session.
func TestAHostedHarnessThatExitsWhileTheDaemonIsAwayIsRecovered(t *testing.T) {
	t.Parallel()
	e := newHostedE2E(t)
	s, agent := e.working("Add export")
	e.restart(agent, func() {
		_, err := s.Do(e.ctx(), fake.Command{Cmd: fake.CmdExit, Code: 3})
		require.NoError(t, err)
	})
	again, err := e.ctl.Next(e.ctx())
	require.NoError(t, err, "resumed in a new session")
	assert.Equal(t, s.ID, again.ID, "on the same conversation")
	note, err := again.Expect(e.ctx(), fake.RepUser)
	require.NoError(t, err)
	assert.Contains(t, note.Text, "ended unexpectedly")
}

// `service stop` (paths.StopEndsAgents) ends the hosted sessions a restart
// would leave running.
func TestAStopThatEndsAgentsEndsTheHostedSessions(t *testing.T) {
	t.Parallel()
	e := newHostedE2E(t)
	s, agent := e.working("Add export")
	e.agent(s, "ask", "CSV or XLSX?")
	e.do(s, fake.CmdTurnEnd)
	e.await("agent.state", toState("waiting_user"))

	p, err := paths.Resolve(e.h.deps.Env)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(p.StopEndsAgents(), nil, 0o600))
	e.stop()
	assert.NotContains(t, e.sessions(), rpchost.Session(ident.AgentID(agent)), "ended with the daemon")
}

// A hosted agent mid-turn, or waiting on a permission ask, runs on through
// the restart an upgrade makes: upgrade-build doesn't wait for it.
func TestUpgradeBuildDoesntWaitForAHostedAgent(t *testing.T) {
	t.Parallel()
	e := newHostedE2E(t)
	u := newUpgradeFixture(t, e.h)
	u.installed(t)
	_, agent, _ := e.asking("touch x")

	assert.Equal(t, 0, u.upgrade(t), e.h.err.String())
	assert.NotContains(t, e.h.err.String(), "would interrupt agent "+agent)
	u.assertUpgraded(t)
}

// A session gone by the restart (killed meanwhile) took its pending
// request with it: the ask closes, and the agent, resumed by id in a new
// session, is told its turn may have been cut short.
func TestAPermissionAskWhoseSessionWentAtARestartCloses(t *testing.T) {
	t.Parallel()
	e := newHostedE2E(t)
	s, agent, id := e.asking("touch x")
	e.stop()
	require.NoError(t, e.tmux.Kill(e.ctx(), rpchost.Session(ident.AgentID(agent))))
	e.e2e.restart()

	again, err := e.ctl.Next(e.ctx())
	require.NoError(t, err, "resumed in a new session")
	assert.Equal(t, s.ID, again.ID)
	note, err := again.Expect(e.ctx(), fake.RepUser)
	require.NoError(t, err)
	assert.Contains(t, note.Text, "may have been cut short")
	assert.NotContains(t, e.h.ok(t, "asks"), "asks permission")
	assert.Equal(t, exitFailed, e.h.run(t, "allow", id), "the ask is closed")
}
