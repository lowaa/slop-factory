package cli

import (
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpchost"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpchost/rpchosttest"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/sessionhost"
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

func TestAHostedAgentWorksATicketThroughTheDaemon(t *testing.T) {
	t.Parallel()
	e := newHostedE2E(t)
	s, agent := e.working("Add export")
	assert.Contains(t, e.sessions(), rpchost.Session(ident.AgentID(agent)), "its harness runs in a session of its own")

	e.agent(s, "done", "--summary", "Exported.")
	e.do(s, fake.CmdTurnEnd)
	e.await("agent.finished", nil)
	// Its stop closes stdin, which reaches the fake through the wrapper.
	require.Eventually(t, func() bool {
		return !slices.Contains(e.sessions(), rpchost.Session(ident.AgentID(agent)))
	}, 20*time.Second, 10*time.Millisecond, "the session goes with it")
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
