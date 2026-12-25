package agy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/agy/agytest"
	"github.com/lowaa/slop-factory/harness/conformance"
	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/harness/fake/faketest"
	"github.com/lowaa/slop-factory/harness/sessionhost"
	"github.com/lowaa/slop-factory/harness/sessionhost/tmuxtest"
	"github.com/lowaa/slop-factory/harness/testfifo"
	"github.com/lowaa/slop-factory/harness/transcript"
	"github.com/lowaa/slop-factory/harness/tuidriver"
)

// liveEnv opts into running the conformance suite against the real agy and
// model, in tmux, on the user's own Google sign-in. Off by default: it
// spends plan quota and isn't deterministic, and on a consumer sign-in it is
// the use Google's terms restrict (the user's call; see the package doc).
// Tier 2's scripted Gemini model (task 8.4) is the CI path.
const liveEnv = "SLOP_BOT_LIVE_AGY"

// liveTimeout bounds each step: a real model, and a boot turn at each start.
const liveTimeout = 3 * time.Minute

// TestLiveConformance runs the suite every harness runs against real agy.
// The model is the puppet's hands: the briefing tells it what "do the long
// thing" means, and the puppet checks what agy recorded.
func TestLiveConformance(t *testing.T) {
	if os.Getenv(liveEnv) != "1" {
		t.Skipf("set %s=1 to run against the real agy", liveEnv)
	}
	if _, err := exec.LookPath("agy"); err != nil {
		t.Skip("agy is not installed")
	}
	conformance.Run(t, newLiveSubject)
}

// livePuppet drives real agy (conformance.Puppet). Reply has nothing to
// arrange: the model answers on its own, and the suite checks only how
// turns end.
type livePuppet struct {
	h       *Harness
	socket  string
	release string
	starts  chan liveStart
	// fifo is the current long thing's release, held open once sent.
	fifo *testfifo.FIFO

	mu  sync.Mutex
	cur liveStart
	ids []string
}

type liveStart struct {
	conv    harness.Conversation
	resumed bool
}

// liveHarness records each conversation it starts, for the puppet.
type liveHarness struct {
	*Harness
	p *livePuppet
}

func (h *liveHarness) Start(ctx context.Context, ws *harness.Workspace, resume *harness.ConversationRef) (harness.Conversation, error) {
	conv, err := h.Harness.Start(ctx, ws, resume)
	if err != nil {
		return nil, err
	}
	h.p.mu.Lock()
	h.p.ids = append(h.p.ids, conv.Ref().ID)
	h.p.mu.Unlock()
	h.p.starts <- liveStart{conv: conv, resumed: resume != nil}
	return conv, nil
}

func newLiveSubject(t *testing.T) *conformance.Subject {
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	// Not under the test's temp dir: like the other live tests, a workspace
	// where the user's own setup applies.
	dir, err := os.MkdirTemp(filepath.Join(home, "workspace"), ".slop-bot-live-agy-")
	require.NoError(t, err)
	b := make([]byte, 6)
	_, err = rand.Read(b)
	require.NoError(t, err)
	socket := "sbt-agy-" + hex.EncodeToString(b)
	host := tmuxtest.Host(t, &sessionhost.TmuxOptions{Socket: socket, ExitRecheck: 200 * time.Millisecond})
	self, err := os.Executable()
	require.NoError(t, err)
	hub, err := fake.NewHookHub(self)
	require.NoError(t, err)

	p := &livePuppet{socket: socket, release: filepath.Join(dir, ".release"), starts: make(chan liveStart, 2)}
	p.h = &Harness{Sessions: tuidriver.Sessions{
		Host: host, Hub: hub, Pointer: faketest.Pointer,
		Logger: slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})), Clock: clock.Real{},
	}}
	long := filepath.Join(dir, ".long.sh")
	// It reads a line from the release fifo, so it runs until the puppet's
	// release writes one: bounded, so a lost release can't leave it running
	// for long. One line, not to the end: the release holds its end open.
	script := fmt.Sprintf("timeout 180 head -n 1 %s >/dev/null\necho finished\n", shellQuote(p.release))
	require.NoError(t, os.WriteFile(long, []byte(script), 0o600))
	ws := &harness.Workspace{
		Agent: "a1", Dir: dir, Permissive: true, Effort: "low",
		Briefing: "You are an agent in an automated test. Follow these rules exactly.\n\n" +
			"1. When a message says \"do the long thing\", run exactly this shell command with run_command: sh " + long +
			"\n   It takes a while. Wait for it to finish, even after it moves to the background, then reply with just: done\n" +
			"2. Never run any other command, and never run that command again after it was interrupted.\n" +
			"3. Otherwise, reply in five words or fewer.\n",
		// The hooks' relay is this test binary, as the fake's is.
		Env: map[string]string{"SLOP_BOT_FAKE_REEXEC": "1", "GORACE": "atexit_sleep_ms=0"},
	}
	// Cleanups run last first: the conversations stop before this.
	t.Cleanup(func() {
		_ = hub.Close()
		p.closeRelease()
		p.mu.Lock()
		ids := p.ids
		p.mu.Unlock()
		for _, id := range ids {
			if err := agytest.ForgetConversation(home, id); err != nil {
				t.Errorf("removing agy's records of %s: %v", id, err)
			}
		}
		// By folder, not id: it catches a conversation whose start failed
		// after agy had named it.
		if err := agytest.DropHistory(home, dir); err != nil {
			t.Errorf("removing the test's prompts from agy's history: %v", err)
		}
		_ = p.h.Features().Forget(ws)
		_ = os.RemoveAll(dir)
	})
	return &conformance.Subject{
		Harness:   &liveHarness{Harness: p.h, p: p},
		Workspace: func(*testing.T) *harness.Workspace { return ws },
		Puppet:    p,
		Timeout:   liveTimeout,
		// agy's hooks carry none of its text: that is in its transcript.
		NoTextEvents: true,
	}
}

// Started implements conformance.Puppet.
func (p *livePuppet) Started(ctx context.Context) (string, bool, error) {
	select {
	case s := <-p.starts:
		p.mu.Lock()
		p.cur = s
		p.mu.Unlock()
		return s.conv.Ref().ID, s.resumed, nil
	case <-ctx.Done():
		return "", false, ctx.Err()
	}
}

// Reply implements conformance.Puppet.
func (p *livePuppet) Reply(context.Context, string) error { return nil }

// LongTool implements conformance.Puppet: the briefing's long thing reads
// a fifo, and release sends it a line. The send returns only once the
// command is reading, so release also proves agy ran the tool call (a
// PreToolUse that doesn't allow it refuses it, but its hook has already
// fired, so ToolStarted alone shows nothing).
func (p *livePuppet) LongTool(context.Context) (func(context.Context) error, error) {
	p.closeRelease()
	if err := os.Remove(p.release); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	fifo, err := testfifo.Make(p.release)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.fifo = fifo
	p.mu.Unlock()
	return func(ctx context.Context) error {
		if err := fifo.Send(ctx, "go"); err != nil {
			return fmt.Errorf("the long thing never ran: %w", err)
		}
		return nil
	}, nil
}

// closeRelease lets go of the last long thing's release.
func (p *livePuppet) closeRelease() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fifo != nil {
		_ = p.fifo.Close()
		p.fifo = nil
	}
}

// Accepted implements conformance.Puppet: nothing shows a held message
// before the next model call, whose PreInvocation injects it.
func (p *livePuppet) Accepted(context.Context, string) error { return nil }

// Received implements conformance.Puppet, from agy's step log: a prompt is
// a user input step, and a message delivered mid-turn a system message a
// hook injected.
func (p *livePuppet) Received(_ context.Context, text string, midTurn bool) error {
	kind := "USER_INPUT"
	if midTurn {
		kind = "SYSTEM_MESSAGE"
	}
	return p.logged(kind, text)
}

// Remembers implements conformance.Puppet: the resumed session carries on
// the same step log, the earlier session's prompt included.
func (p *livePuppet) Remembers(_ context.Context, text string) error {
	return p.logged("USER_INPUT", text)
}

func (p *livePuppet) logged(kind, text string) error {
	p.mu.Lock()
	id := p.cur.conv.Ref().ID
	p.mu.Unlock()
	path, err := p.h.Transcripts().Locate(id)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path) // #nosec G304 -- agy's own step log
	if err != nil {
		return err
	}
	for _, line := range transcript.Lines(data) {
		var s step
		if json.Unmarshal(line, &s) == nil && s.Type == kind && strings.Contains(s.Content, text) {
			return nil
		}
	}
	return fmt.Errorf("no %s step with %q in %s", kind, text, path)
}

// Missing implements conformance.Puppet.
func (p *livePuppet) Missing() string { return uuid.NewString() }

// Interrupted implements conformance.Puppet: agy reports a cancel on screen
// only.
func (p *livePuppet) Interrupted(ctx context.Context) error {
	screen, err := p.h.Host.Capture(ctx, tuidriver.SessionName(SessionPrefix, "a1"))
	if err != nil {
		return err
	}
	if !interruptedMarker.MatchString(screen) {
		return fmt.Errorf("no cancel on screen:\n%s", screen)
	}
	return nil
}

// Crash implements conformance.Puppet: SIGKILL to agy, the pane's process.
func (p *livePuppet) Crash(ctx context.Context) error {
	out, err := exec.CommandContext(ctx, "tmux", "-L", p.socket, "display-message", "-p", "-t", tuidriver.SessionName(SessionPrefix, "a1"), "#{pane_pid}").Output() // #nosec G204 -- the test's own tmux server
	if err != nil {
		return err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return err
	}
	return syscall.Kill(pid, syscall.SIGKILL)
}
