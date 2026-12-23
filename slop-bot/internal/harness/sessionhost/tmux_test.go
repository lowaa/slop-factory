package sessionhost_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness/sessionhost"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/sessionhost/tmuxtest"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
)

func ctxFor(t *testing.T) context.Context {
	t.Helper()
	return testwait.Context(t, "tmux")
}

// shell starts a session running script, with only PATH (and extra) set.
func shell(ctx context.Context, t *testing.T, host *sessionhost.Tmux, name, script string, extra ...string) string {
	t.Helper()
	dir := t.TempDir()
	env := append([]string{"PATH=" + os.Getenv("PATH")}, extra...)
	require.NoError(t, host.Start(ctx, &sessionhost.StartSpec{Name: name, Argv: []string{"sh", "-c", script}, Env: env, Dir: dir}))
	return dir
}

// waitDead waits for the session's process to exit, on tmux's own signal.
func waitDead(ctx context.Context, t *testing.T, host *sessionhost.Tmux, name string) *sessionhost.Status {
	t.Helper()
	for {
		require.NoError(t, host.WaitExit(ctx, name))
		st, err := host.Status(ctx, name)
		require.NoError(t, err)
		if st.Dead {
			return st
		}
	}
}

func TestEnvironmentIsExactlyTheSpecs(t *testing.T) {
	t.Parallel()
	ctx := ctxFor(t)
	host := tmuxtest.New(t)
	// The first session starts the server; its environment must not become
	// the second's.
	dir1 := shell(ctx, t, host, "one", `env > env.txt`, "SLOP_BOT_AGENT_TOKEN=first", "ONLY_ONE=1")
	dir2 := shell(ctx, t, host, "two", `env > env.txt`, "SLOP_BOT_AGENT_TOKEN=second")
	waitDead(ctx, t, host, "one")
	waitDead(ctx, t, host, "two")

	env1 := readEnv(t, dir1)
	env2 := readEnv(t, dir2)
	assert.Equal(t, "first", env1["SLOP_BOT_AGENT_TOKEN"])
	assert.Equal(t, "second", env2["SLOP_BOT_AGENT_TOKEN"])
	assert.NotContains(t, env2, "ONLY_ONE", "one session's environment leaked into another's")
	assert.NotContains(t, env2, "HOME", "the test process's environment leaked into the session")
	assert.NotContains(t, env2, "TMUX", "an agent's own tmux would reach slop-bot's server")
	assert.NotContains(t, env2, "TMUX_PANE")
}

// update-environment is a server-wide option, which tmux applies at every
// attach, a person's included: left naming a session's variables, it
// would copy those of whoever attached next over any session's own. Start
// sets it only for the session it creates.
func TestStartLeavesUpdateEnvironmentAsItWas(t *testing.T) {
	t.Parallel()
	ctx := ctxFor(t)
	host := tmuxtest.New(t)
	shell(ctx, t, host, "one", `sleep 1000`, "SLOP_BOT_AGENT_TOKEN=first")

	argv := host.AttachCommand("one")
	at := slices.Index(argv, "attach-session")
	require.Positive(t, at)
	args := append(append([]string{}, argv[1:at]...), "show-options", "-gv", "update-environment")
	out, err := exec.CommandContext(ctx, argv[0], args...).Output() // #nosec G204 -- the test's own tmux
	require.NoError(t, err)
	assert.NotContains(t, string(out), "SLOP_BOT_AGENT_TOKEN")
	assert.NotContains(t, string(out), "PATH")
}

func readEnv(t *testing.T, dir string) map[string]string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "env.txt"))
	require.NoError(t, err)
	env := map[string]string{}
	for _, l := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			env[k] = v
		}
	}
	return env
}

func TestExitStatusOfADeadPane(t *testing.T) {
	t.Parallel()
	ctx := ctxFor(t)
	host := tmuxtest.New(t)
	shell(ctx, t, host, "exits", `exit 3`)
	shell(ctx, t, host, "signalled", `kill -TERM $$`)
	assert.Equal(t, 3, waitDead(ctx, t, host, "exits").ExitStatus)
	assert.Equal(t, 128+int(syscall.SIGTERM), waitDead(ctx, t, host, "signalled").ExitStatus)

	names, err := host.List(ctx)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"exits", "signalled"}, names, "dead panes remain until killed")
}

// A lost wakeup (see WaitExit) mustn't hang the caller: each wait returns
// by the recheck interval, through its own signal, live session or not.
func TestWaitExitIsBounded(t *testing.T) {
	t.Parallel()
	ctx := ctxFor(t)
	host := tmuxtest.New(t)
	shell(ctx, t, host, "long", `exec sleep 1000`)
	require.NoError(t, host.WaitExit(ctx, "long"))
	st, err := host.Status(ctx, "long")
	require.NoError(t, err)
	assert.False(t, st.Dead)
}

// patient waits far longer than the test's deadline: only a signal can end
// one of its waits in time.
func patient(t *testing.T, socket string) *sessionhost.Tmux {
	t.Helper()
	return tmuxtest.Host(t, &sessionhost.TmuxOptions{Socket: socket, ExitRecheck: time.Hour})
}

// socketName is a fresh server's name, for two hosts that share it.
func socketName(t *testing.T) string {
	t.Helper()
	b := make([]byte, 6)
	_, err := rand.Read(b)
	require.NoError(t, err)
	return "sbt-" + hex.EncodeToString(b)
}

func TestKillWakesAWaiter(t *testing.T) {
	t.Parallel()
	ctx := ctxFor(t)
	host := patient(t, socketName(t))
	shell(ctx, t, host, "long", `sleep 1000`)
	waited := make(chan error, 1)
	go func() { waited <- host.WaitExit(ctx, "long") }()
	require.NoError(t, host.Kill(ctx, "long"))
	require.NoError(t, <-waited)
	_, err := host.Status(ctx, "long")
	assert.ErrorIs(t, err, sessionhost.ErrNoSession)
}

func TestPaneDeathWakesAWaiter(t *testing.T) {
	t.Parallel()
	ctx := ctxFor(t)
	host := patient(t, socketName(t))
	shell(ctx, t, host, "reads", `read x; exit 4`)
	require.NoError(t, host.SendKeys(ctx, "reads", "Enter"))
	// Status, not the signal, first: tmux 3.4 sometimes reaps (and so fires
	// pane-died) only once Status makes it. There's no event for the
	// death itself, so this waits on the tmux state, bounded.
	testwait.Until(t, "the pane to die", func() bool {
		st, err := host.Status(ctx, "reads")
		return err == nil && st.Dead
	})
	require.NoError(t, host.WaitExit(ctx, "reads"), "the pane-died hook signalled, and tmux kept it")
	st, err := host.Status(ctx, "reads")
	require.NoError(t, err)
	assert.Equal(t, &sessionhost.Status{Dead: true, ExitStatus: 4}, st)
}

// tmux keeps a timed-out wait registered and gives it the next signal;
// WaitExit releases it, so the signal is kept for the next wait.
func TestASignalAfterTimedOutWaitsIsKept(t *testing.T) {
	t.Parallel()
	ctx := ctxFor(t)
	socket := socketName(t)
	hasty := tmuxtest.Host(t, &sessionhost.TmuxOptions{Socket: socket, ExitRecheck: 20 * time.Millisecond})
	shell(ctx, t, hasty, "long", `sleep 1000`)
	for range 3 {
		require.NoError(t, hasty.WaitExit(ctx, "long"))
	}
	require.NoError(t, hasty.Kill(ctx, "long"))
	require.NoError(t, patient(t, socket).WaitExit(ctx, "long"))
}

func TestArgumentsAreLiteral(t *testing.T) {
	t.Parallel()
	ctx := ctxFor(t)
	host := tmuxtest.New(t)
	// tmux takes a trailing ";" as the end of a command.
	_ = shell(ctx, t, host, "args", `printf '%s' "$0" > arg.txt; exec cat`, "unused")
	// A directory of its own: in args' it raced args' own write of arg.txt,
	// which can land after this one on a loaded machine.
	dir := t.TempDir()
	require.NoError(t, host.Start(ctx, &sessionhost.StartSpec{Name: "semi", Argv: []string{"sh", "-c", `printf '%s' "$0" > arg.txt`, "p;"}, Env: []string{"PATH=" + os.Getenv("PATH")}, Dir: dir}))
	waitDead(ctx, t, host, "semi")
	b, err := os.ReadFile(filepath.Join(dir, "arg.txt"))
	require.NoError(t, err)
	assert.Equal(t, "p;", string(b))

	require.NoError(t, host.SetTag(ctx, "args", "v", "val;"))
	v, err := host.Tag(ctx, "args", "v")
	require.NoError(t, err)
	assert.Equal(t, "val;", v)

	require.NoError(t, host.SendText(ctx, "args", "x;"))
	testwait.Until(t, "the typed text, its ; kept", func() bool {
		s, err := host.Capture(ctx, "args")
		return err == nil && strings.Contains(s, "x;")
	})

	// tmux runs a one-element command through `sh -c`: here it must not be.
	require.NoError(t, host.Start(ctx, &sessionhost.StartSpec{Name: "one", Argv: []string{"exit 7"}, Env: []string{"PATH=" + os.Getenv("PATH")}}))
	assert.Equal(t, 127, waitDead(ctx, t, host, "one").ExitStatus, "exec'd, not found, rather than run by a shell")
}

func TestAnEmptiedServerHasNoSessions(t *testing.T) {
	t.Parallel()
	ctx := ctxFor(t)
	host := tmuxtest.New(t)
	shell(ctx, t, host, "only", `exec sleep 1000`)
	require.NoError(t, host.Kill(ctx, "only"))
	for name, err := range map[string]error{
		"Status":   func() error { _, err := host.Status(ctx, "only"); return err }(),
		"SendKeys": host.SendKeys(ctx, "only", "Enter"),
		"Capture":  func() error { _, err := host.Capture(ctx, "only"); return err }(),
		"SetTag":   host.SetTag(ctx, "only", "v", "1"),
		"Kill":     host.Kill(ctx, "only"),
	} {
		assert.ErrorIs(t, err, sessionhost.ErrNoSession, name)
	}
}

func TestKeysTextAndPaste(t *testing.T) {
	t.Parallel()
	ctx := ctxFor(t)
	host := tmuxtest.New(t)
	// Turn on bracketed paste, as a TUI does, and record the raw bytes the
	// terminal delivers up to the final Enter.
	dir := shell(ctx, t, host, "rec", `printf '\033[?2004h'; stty raw -echo; touch ready; dd bs=1 count=19 2>/dev/null | od -An -c > got.txt`)
	testwait.Until(t, "the recorder to be ready", func() bool { _, err := os.Stat(filepath.Join(dir, "ready")); return err == nil })

	require.NoError(t, host.SendText(ctx, "rec", "ab"))
	require.NoError(t, host.Paste(ctx, "rec", "x\ny"))
	require.NoError(t, host.SendKeys(ctx, "rec", "Escape", "Enter"))
	waitDead(ctx, t, host, "rec")
	b, err := os.ReadFile(filepath.Join(dir, "got.txt"))
	require.NoError(t, err)
	got := strings.Join(strings.Fields(string(b)), " ")
	// ab, then the bracketed paste (tmux sends its newline as CR), then
	// Escape and Enter.
	assert.Equal(t, `a b 033 [ 2 0 0 ~ x \r y 033 [ 2 0 1 ~ 033 \r`, got)
}

func TestCaptureShowsTheScreen(t *testing.T) {
	t.Parallel()
	ctx := ctxFor(t)
	host := tmuxtest.New(t)
	shell(ctx, t, host, "show", `printf '⣷ esc to cancel\n'; exec sleep 1000`)
	testwait.Until(t, "UTF-8 on the screen, from a server started with no locale", func() bool {
		screen, err := host.Capture(ctx, "show")
		return err == nil && strings.Contains(screen, "⣷ esc to cancel")
	})
}

func TestTagsAttachAndMissingSessions(t *testing.T) {
	t.Parallel()
	ctx := ctxFor(t)
	host := tmuxtest.New(t)

	names, err := host.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, names, "no server yet is no sessions")

	shell(ctx, t, host, "agent-1", `exec sleep 1000`)
	shell(ctx, t, host, "agent-12", `exec sleep 1000`)
	require.NoError(t, host.SetTag(ctx, "agent-1", "conversation", "c-42"))
	v, err := host.Tag(ctx, "agent-1", "conversation")
	require.NoError(t, err)
	assert.Equal(t, "c-42", v)
	v, err = host.Tag(ctx, "agent-12", "conversation")
	require.NoError(t, err)
	assert.Empty(t, v)

	st, err := host.Status(ctx, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, &sessionhost.Status{}, st)
	detach := tmuxtest.Attach(ctx, t, host, "agent-1")
	st, err = host.Status(ctx, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, 1, st.Attached)
	detach()

	_, err = host.Status(ctx, "agent-")
	assert.ErrorIs(t, err, sessionhost.ErrNoSession)
	assert.ErrorIs(t, host.SendKeys(ctx, "nope", "Enter"), sessionhost.ErrNoSession)
	assert.Error(t, host.Start(ctx, &sessionhost.StartSpec{Name: "bad:name", Argv: []string{"true"}}))
	assert.Error(t, host.Start(ctx, &sessionhost.StartSpec{Name: "agent-1", Argv: []string{"true"}}), "names are unique")

	// Targets are exact: with agent-1 gone, nothing reaches agent-12 by its
	// prefix.
	require.NoError(t, host.Kill(ctx, "agent-1"))
	_, err = host.Status(ctx, "agent-1")
	assert.ErrorIs(t, err, sessionhost.ErrNoSession)
	assert.ErrorIs(t, host.SendKeys(ctx, "agent-1", "Enter"), sessionhost.ErrNoSession)
	assert.ErrorIs(t, host.SetTag(ctx, "agent-1", "conversation", "x"), sessionhost.ErrNoSession)
	assert.ErrorIs(t, host.Kill(ctx, "agent-1"), sessionhost.ErrNoSession)
	st, err = host.Status(ctx, "agent-12")
	require.NoError(t, err)
	assert.False(t, st.Dead)
}

func TestAHostThatCantBeRunSafelyIsRefused(t *testing.T) {
	t.Parallel()
	_, err := sessionhost.NewTmux(&sessionhost.TmuxOptions{Binary: "/opt/my tmux/tmux"})
	require.ErrorContains(t, err, "needs shell quoting")
	_, err = sessionhost.NewTmux(&sessionhost.TmuxOptions{Binary: "/bin/tmux", Socket: "a b"})
	require.ErrorContains(t, err, `invalid socket name "a b"`)
}

func TestASessionNeedsACommand(t *testing.T) {
	t.Parallel()
	err := tmuxtest.New(t).Start(ctxFor(t), &sessionhost.StartSpec{Name: "empty"})
	require.ErrorContains(t, err, "no command")
}

// Input is a person's bytes as they typed them: no bracketed paste, and a
// newline stays one.
func TestInputIsLiteralBytes(t *testing.T) {
	t.Parallel()
	ctx := ctxFor(t)
	host := tmuxtest.New(t)
	dir := shell(ctx, t, host, "rec", `printf '\033[?2004h'; stty raw -echo; touch ready; dd bs=1 count=4 2>/dev/null | od -An -c > got.txt`)
	testwait.Until(t, "the recorder to be ready", func() bool { _, err := os.Stat(filepath.Join(dir, "ready")); return err == nil })
	require.NoError(t, host.Input(ctx, "rec", []byte("a\nb\r")))
	waitDead(ctx, t, host, "rec")
	b, err := os.ReadFile(filepath.Join(dir, "got.txt"))
	require.NoError(t, err)
	assert.Equal(t, `a \n b \r`, strings.Join(strings.Fields(string(b)), " "))

	require.Error(t, host.Input(ctx, "gone", []byte("x")), "no such session")
}
