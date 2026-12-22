package rpchost_test

import (
	"bufio"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpchost"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpchost/rpchosttest"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/sessionhost"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

func TestMain(m *testing.M) {
	rpchosttest.ExecIfWrapper()
	os.Exit(m.Run())
}

func ctx(t *testing.T) context.Context {
	t.Helper()
	return testwait.Step(t, "the host's step")
}

// echo echoes each line it reads, and says when it reads EOF.
const echo = `while IFS= read -r l; do printf '%s\n' "$l"; done; echo EOF`

func sh(t *testing.T, script string) *harness.LaunchSpec {
	t.Helper()
	path, err := exec.LookPath("sh")
	require.NoError(t, err)
	return &harness.LaunchSpec{Path: path, Args: []string{"-c", script}, Env: []string{"PATH=" + os.Getenv("PATH")}, Dir: t.TempDir()}
}

// lines reads p's stdout a line at a time.
type lines struct {
	t *testing.T
	r *bufio.Reader
}

func readLines(t *testing.T, p *rpchost.Process) *lines {
	return &lines{t: t, r: bufio.NewReader(p.Stdout())}
}

func (l *lines) next() string {
	l.t.Helper()
	s, err := l.r.ReadString('\n')
	require.NoError(l.t, err, "read %q", s)
	return strings.TrimSuffix(s, "\n")
}

func write(t *testing.T, p *rpchost.Process, line string) {
	t.Helper()
	_, err := p.Stdin().Write([]byte(line + "\n"))
	require.NoError(t, err)
}

const agent = ident.AgentID("t1-a")

func TestAHostedHarnessTalksAndEndsAtEOF(t *testing.T) {
	t.Parallel()
	h, tmux := rpchosttest.Host(t, &rpchosttest.Options{})
	p, err := h.Start(ctx(t), agent, sh(t, echo))
	require.NoError(t, err)
	out := readLines(t, p)
	write(t, p, "hello")
	assert.Equal(t, "hello", out.next())

	require.NoError(t, p.Stdin().Close())
	assert.Equal(t, "EOF", out.next(), "closing stdin reaches the harness as EOF")
	_, err = out.r.ReadString('\n')
	assert.ErrorIs(t, err, io.EOF)
	assert.Equal(t, 0, p.ExitCode())
	assert.NoError(t, p.Signal(syscall.SIGTERM), "a late stop after the turn ended cannot reach another session")

	p.Release()
	names, err := tmux.List(ctx(t))
	require.NoError(t, err)
	assert.NotContains(t, names, rpchost.Session(agent), "the dead session goes")
}

// While no daemon writes, the wrapper holds stdin open: the harness reads
// on, and a new daemon carries on writing where the old one stopped.
func TestTheHarnessSeesNoEOFBetweenDaemons(t *testing.T) {
	t.Parallel()
	h, _ := rpchosttest.Host(t, &rpchosttest.Options{})
	p, err := h.Start(ctx(t), agent, sh(t, echo))
	require.NoError(t, err)
	out := readLines(t, p)
	write(t, p, "one")
	require.Equal(t, "one", out.next())
	require.NoError(t, p.Detach(&rpchost.Handoff{Offset: int64(len("one\n")), State: []byte(`{"k":1}`)}))

	q, off, err := h.Adopt(ctx(t), agent)
	require.NoError(t, err)
	assert.JSONEq(t, `{"k":1}`, string(off.State), "the handoff comes back")
	t.Cleanup(q.Release)
	require.Error(t, p.Signal(syscall.SIGTERM), "the old daemon cannot stop the adopted harness")
	require.Error(t, q.Signal(syscall.SIGHUP), "only TERM and KILL may be forwarded")
	write(t, q, "two")
	again := readLines(t, q)
	assert.Equal(t, "two", again.next(), "the harness read no EOF meanwhile, and the new daemon reads on from where it was")
	require.NoError(t, q.Stdin().Close())
	assert.Equal(t, "EOF", again.next())
	assert.Equal(t, 0, q.ExitCode())
}

func TestAHarnessThatExitsWhileNoDaemonReadsIsAdoptedToItsEnd(t *testing.T) {
	t.Parallel()
	h, _ := rpchosttest.Host(t, &rpchosttest.Options{})
	p, err := h.Start(ctx(t), agent, sh(t, `read -r l; echo "got $l"; echo bye >&2; exit 3`))
	require.NoError(t, err)
	require.NoError(t, p.Detach(&rpchost.Handoff{}))
	// Written by hand, as the daemon is away.
	var fifo *os.File
	require.True(t, testwait.Do(t, "the wrapper to hold its stdin", func() {
		fifo, err = os.OpenFile(filepath.Join(p.Dir(), "stdin"), os.O_WRONLY, 0)
	}))
	require.NoError(t, err)
	_, err = fifo.WriteString("x\n")
	require.NoError(t, err)
	require.NoError(t, fifo.Close())
	testwait.Until(t, "the harness to exit on its own", func() bool {
		_, err := os.Stat(filepath.Join(p.Dir(), "exit"))
		return err == nil
	})

	q, _, err := h.Adopt(ctx(t), agent)
	require.NoError(t, err)
	t.Cleanup(q.Release)
	out := readLines(t, q)
	assert.Equal(t, "got x", out.next())
	_, err = out.r.ReadString('\n')
	assert.ErrorIs(t, err, io.EOF)
	assert.Equal(t, 3, q.ExitCode())
	assert.Contains(t, q.Stderr(), "bye")
	_, err = q.Stdin().Write([]byte("late\n"))
	assert.Error(t, err, "nothing reads a harness that has gone")
	assert.NoError(t, q.Stdin().Close())
}

func TestAHarnessThatCantStartSaysWhy(t *testing.T) {
	t.Parallel()
	h, tmux := rpchosttest.Host(t, &rpchosttest.Options{})
	_, err := h.Start(ctx(t), agent, &harness.LaunchSpec{Path: "/nonexistent/harness"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "/nonexistent/harness")
	names, err := tmux.List(ctx(t))
	require.NoError(t, err)
	assert.NotContains(t, names, rpchost.Session(agent))
	_, err = os.Stat(h.AgentDir(agent))
	assert.ErrorIs(t, err, os.ErrNotExist, "nothing is left of it")
}

func TestSignalsReachTheHarnessThroughTheWrapper(t *testing.T) {
	t.Parallel()
	h, _ := rpchosttest.Host(t, &rpchosttest.Options{})
	p, err := h.Start(ctx(t), agent, sh(t, `trap 'echo term; exit 7' TERM; echo up; while :; do sleep 0.1; done`))
	require.NoError(t, err)
	t.Cleanup(p.Release)
	out := readLines(t, p)
	require.Equal(t, "up", out.next())
	require.NoError(t, p.Signal(syscall.SIGTERM))
	assert.Equal(t, "term", out.next())
	assert.Equal(t, 7, p.ExitCode())
}

func TestKillEndsAHarnessThatIgnoresTerm(t *testing.T) {
	t.Parallel()
	h, _ := rpchosttest.Host(t, &rpchosttest.Options{})
	p, err := h.Start(ctx(t), agent, sh(t, `trap '' TERM; echo up; while :; do sleep 0.1; done`))
	require.NoError(t, err)
	t.Cleanup(p.Release)
	require.Equal(t, "up", readLines(t, p).next())
	p.Kill()
	assert.Equal(t, 128+int(syscall.SIGKILL), p.ExitCode())
}

func TestASessionKilledUnderItIsAnExit(t *testing.T) {
	t.Parallel()
	h, tmux := rpchosttest.Host(t, &rpchosttest.Options{})
	p, err := h.Start(ctx(t), agent, sh(t, echo))
	require.NoError(t, err)
	t.Cleanup(p.Release)
	require.NoError(t, tmux.Kill(ctx(t), rpchost.Session(agent)))
	select {
	case <-p.Done():
	case <-ctx(t).Done():
		t.Fatal("no exit")
	}
	assert.NotZero(t, p.ExitCode())
}

// Output rotates into segments at line boundaries, and the segments read
// past are deleted once consumed: a long session keeps about one.
func TestOutputSegmentsAreReadInOrderAndDeletedOnceConsumed(t *testing.T) {
	t.Parallel()
	h, _ := rpchosttest.Host(t, &rpchosttest.Options{SegmentSize: 64})
	p, err := h.Start(ctx(t), agent, sh(t, `i=0; while [ $i -lt 50 ]; do echo "line number $i"; i=$((i+1)); done`))
	require.NoError(t, err)
	t.Cleanup(p.Release)
	out := readLines(t, p)
	var off int64
	for i := range 50 {
		l := out.next()
		require.Equal(t, "line number "+strconv.Itoa(i), l)
		off += int64(len(l) + 1)
	}
	segs, err := filepath.Glob(filepath.Join(p.Dir(), "out.*"))
	require.NoError(t, err)
	require.Greater(t, len(segs), 2, "rotated")
	p.Consumed(off)
	left, err := filepath.Glob(filepath.Join(p.Dir(), "out.*"))
	require.NoError(t, err)
	assert.LessOrEqual(t, len(left), 2, "only the segment being read, and any after it, is kept")
	assert.NotContains(t, left, segs[0])
}

// A start ends the agent's old session, whose wrapper goes on to record its
// harness's exit after the new session has begun: in its own directory,
// never the new one's, which would then read as exited.
func TestAnOldSessionsLateExitDoesntEndTheNewOne(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc for the old wrapper")
	}
	h, _ := rpchosttest.Host(t, &rpchosttest.Options{})
	old, err := h.Start(ctx(t), agent, sh(t, `trap 'sleep 0.3; exit 9' TERM; echo $$; while :; do sleep 0.05; done`))
	require.NoError(t, err)
	pid, err := strconv.Atoi(readLines(t, old).next())
	require.NoError(t, err)
	wrapper := parent(t, pid)
	require.NoError(t, old.Detach(&rpchost.Handoff{}))

	p, err := h.Start(ctx(t), agent, sh(t, echo))
	require.NoError(t, err)
	t.Cleanup(p.Release)
	// The old wrapper's last act is recording the exit.
	testwait.Until(t, "the old wrapper to go", func() bool { return syscall.Kill(wrapper, 0) != nil })

	_, err = os.Stat(filepath.Join(p.Dir(), "exit"))
	require.ErrorIs(t, err, os.ErrNotExist, "the new session isn't marked exited")
	out := readLines(t, p)
	write(t, p, "still here")
	assert.Equal(t, "still here", out.next())
	_, err = os.Stat(old.Dir())
	assert.ErrorIs(t, err, os.ErrNotExist, "the old session's files, its output among them, went with it")
}

// A write larger than the FIFO holds waits for the harness to read it,
// rather than failing: a harness busy in a turn reads its input late.
func TestAWriteWaitsForAHarnessSlowToRead(t *testing.T) {
	t.Parallel()
	h, _ := rpchosttest.Host(t, &rpchosttest.Options{})
	p, err := h.Start(ctx(t), agent, sh(t, `read -r go; echo "$go"; `+echo))
	require.NoError(t, err)
	t.Cleanup(p.Release)
	out := readLines(t, p)
	write(t, p, "go")
	require.Equal(t, "go", out.next())
	big := strings.Repeat("x", 1<<20)
	write(t, p, big)
	assert.Equal(t, big, out.next())
}

// parent is pid's parent, from /proc.
func parent(t *testing.T, pid int) int {
	t.Helper()
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	require.NoError(t, err)
	// After the command's closing parenthesis: state, then the ppid.
	f := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:]))
	ppid, err := strconv.Atoi(f[1])
	require.NoError(t, err)
	return ppid
}

// A wrapper that doesn't answer still has its harness killed: by ending
// the session. The stand-in holds its FIFOs, says it is ready, and ignores
// every command.
func TestKillEndsTheSessionWhenTheWrapperDoesntAnswer(t *testing.T) {
	t.Parallel()
	shell, err := exec.LookPath("sh")
	require.NoError(t, err)
	deaf := []string{shell, "-c", `exec 3<>"$0/stdin" 4<>"$0/ctl"; echo $$ >"$0/ready"; while :; do sleep 0.05; done`}
	h, tmux := rpchosttest.Host(t, &rpchosttest.Options{Command: deaf, KillWait: 50 * time.Millisecond})
	p, err := h.Start(ctx(t), agent, sh(t, echo))
	require.NoError(t, err)
	t.Cleanup(p.Release)
	p.Kill()
	names, err := tmux.List(ctx(t))
	require.NoError(t, err)
	assert.NotContains(t, names, rpchost.Session(agent))
}

// A session of the name that isn't one this host left can't be taken up:
// it is ended, and reported as none, so the agent is resumed by id.
func TestAdoptRefusesWhatIsntAHostedSession(t *testing.T) {
	t.Parallel()
	h, tmux := rpchosttest.Host(t, &rpchosttest.Options{})
	_, _, err := h.Adopt(ctx(t), agent)
	assert.ErrorIs(t, err, harness.ErrNoSession)

	sleep, err := exec.LookPath("sleep")
	require.NoError(t, err)
	for _, c := range []struct{ tag, why string }{
		{"", "names no directory"},
		{"../elsewhere", "names no directory"}, // never a path out of the agent's directory
		{"run", "never started"},
	} {
		require.NoError(t, tmux.Start(ctx(t), &sessionhost.StartSpec{Name: rpchost.Session(agent), Argv: []string{sleep, "1000"}}))
		if c.tag != "" {
			require.NoError(t, tmux.SetTag(ctx(t), rpchost.Session(agent), "slop-bot-rpc-dir", c.tag))
		}
		_, _, err = h.Adopt(ctx(t), agent)
		assert.ErrorIs(t, err, harness.ErrNoSession, c.tag)
		assert.ErrorContains(t, err, c.why, c.tag)
		names, err := tmux.List(ctx(t))
		require.NoError(t, err)
		assert.NotContains(t, names, rpchost.Session(agent), "%s: the session is ended", c.tag)
	}
}

// A wrapper killed while no daemon ran (so with no exit recorded) leaves
// a session that can't be read: it is ended, not adopted. The stand-in
// holds its FIFOs and says it is ready, like the wrapper, then dies when
// told to without a word.
func TestASessionWhoseWrapperDiedIsEndedNotAdopted(t *testing.T) {
	t.Parallel()
	shell, err := exec.LookPath("sh")
	require.NoError(t, err)
	dies := []string{shell, "-c", `exec 3<>"$0/stdin" 4<>"$0/ctl"; echo $$ >"$0/ready"; while [ ! -p "$0/die" ]; do sleep 0.01; done; read -r _ <"$0/die"`}
	h, tmux := rpchosttest.Host(t, &rpchosttest.Options{Command: dies})
	p, err := h.Start(ctx(t), agent, sh(t, echo))
	require.NoError(t, err)
	dir := p.Dir()
	require.NoError(t, syscall.Mkfifo(filepath.Join(dir, "die"), 0o600))
	require.NoError(t, p.Detach(&rpchost.Handoff{}))
	require.True(t, testwait.Do(t, "the stand-in wrapper to read its order to die", func() {
		err = os.WriteFile(filepath.Join(dir, "die"), []byte("now\n"), 0o600)
	}))
	require.NoError(t, err)
	require.NoError(t, tmux.WaitExit(ctx(t), rpchost.Session(agent)))

	_, _, err = h.Adopt(ctx(t), agent)
	assert.ErrorIs(t, err, harness.ErrNoSession)
	names, err := tmux.List(ctx(t))
	require.NoError(t, err)
	assert.NotContains(t, names, rpchost.Session(agent))
	assert.NoDirExists(t, dir)
}

func TestAWrapperThatFailsOrHangsFailsTheStart(t *testing.T) {
	t.Parallel()
	shell, err := exec.LookPath("sh")
	require.NoError(t, err)
	h, _ := rpchosttest.Host(t, &rpchosttest.Options{Command: []string{shell, "-c", "echo broken; exit 3"}})
	_, err = h.Start(ctx(t), agent, sh(t, echo))
	assert.ErrorContains(t, err, "wrapper exited with status 3")

	h, _ = rpchosttest.Host(t, &rpchosttest.Options{Command: []string{shell, "-c", "sleep 1000"}})
	short, cancel := context.WithTimeout(ctx(t), 200*time.Millisecond)
	defer cancel()
	_, err = h.Start(short, agent, sh(t, echo))
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	_, err = h.Start(ctx(t), agent, &harness.LaunchSpec{})
	assert.Error(t, err, "no command")
}

// A session its daemon died holding, rather than let go of, has no handoff:
// where its output was read to went with that daemon, so it isn't adopted
// (a resume by id follows), and it is ended rather than left running
// beside the resumed one.
func TestASessionLeftWithNoHandoffIsEndedNotAdopted(t *testing.T) {
	t.Parallel()
	h, tmux := rpchosttest.Host(t, &rpchosttest.Options{})
	p, err := h.Start(ctx(t), agent, sh(t, echo))
	require.NoError(t, err)
	dir := p.Dir()
	require.NoError(t, p.Detach(nil))

	_, _, err = h.Adopt(ctx(t), agent)
	assert.ErrorIs(t, err, harness.ErrNoSession)
	names, err := tmux.List(ctx(t))
	require.NoError(t, err)
	assert.NotContains(t, names, rpchost.Session(agent))
	assert.NoDirExists(t, dir)

	// And a handoff is taken once.
	p, err = h.Start(ctx(t), agent, sh(t, echo))
	require.NoError(t, err)
	require.NoError(t, p.Detach(&rpchost.Handoff{}))
	q, _, err := h.Adopt(ctx(t), agent)
	require.NoError(t, err)
	require.NoError(t, q.Detach(nil))
	_, _, err = h.Adopt(ctx(t), agent)
	assert.ErrorIs(t, err, harness.ErrNoSession, "a daemon that took the handoff and left none")
}
