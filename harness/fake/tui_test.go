package fake_test

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/harness/testwait"
)

// inprocTUI is the fake's TUI mode run in this process over pipes (stdin is
// not a terminal, so there is no raw mode), so its key handling is measured
// and a test can read its screen draws.
type inprocTUI struct {
	stdin   io.WriteCloser
	screens chan string
	exited  chan int
	s       *fake.Session
	ctx     context.Context
}

// startTUI runs the fake's TUI mode in-process, with args after --tui.
func startTUI(t *testing.T, args ...string) *inprocTUI {
	t.Helper()
	// A hook that does nothing: the fake still reports each hook it runs.
	return startTUIHooked(t, []string{"true"}, args...)
}

// startTUIHooked is startTUI with hookCmd run for each hook.
func startTUIHooked(t *testing.T, hookCmd []string, args ...string) *inprocTUI {
	t.Helper()
	ctl, err := fake.NewController()
	require.NoError(t, err)
	t.Cleanup(func() { _ = ctl.Close() })
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	p := &inprocTUI{stdin: inW, screens: make(chan string, 4096), exited: make(chan int, 1)}
	hook, err := json.Marshal(hookCmd)
	require.NoError(t, err)
	env := map[string]string{fake.EnvControl: ctl.Socket(), fake.EnvID: "t1", fake.EnvHookCmd: string(hook)}
	go func() {
		buf := make([]byte, 64<<10)
		for {
			n, err := outR.Read(buf)
			if n > 0 {
				p.screens <- string(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		code := fake.Main(append([]string{"--tui"}, args...), inR, outW, func(k string) string { return env[k] })
		_ = outW.Close()
		p.exited <- code
	}()
	t.Cleanup(func() { _ = inW.Close(); _ = outR.Close() })
	ctx := testwait.Context(t, "the TUI fake's steps")
	p.ctx = ctx
	p.s, err = ctl.Next(ctx)
	require.NoError(t, err)
	require.True(t, p.s.TUI)
	return p
}

func (p *inprocTUI) press(t *testing.T, keys string) {
	t.Helper()
	_, err := p.stdin.Write([]byte(keys))
	require.NoError(t, err)
}

func (p *inprocTUI) do(t *testing.T, c fake.Command) {
	t.Helper()
	_, err := p.s.Do(p.ctx, c)
	require.NoError(t, err)
}

// screenWith waits for a draw containing want.
func (p *inprocTUI) screenWith(t *testing.T, want string) string {
	t.Helper()
	for {
		select {
		case s := <-p.screens:
			if strings.Contains(s, want) {
				return s
			}
		case <-p.ctx.Done():
			require.FailNow(t, "no screen with "+want)
		}
	}
}

// hooksThrough is the events of the hooks the fake ran, up to and including
// last.
func (p *inprocTUI) hooksThrough(t *testing.T, last string) []string {
	t.Helper()
	var events []string
	for {
		r, err := p.s.Await(p.ctx, fake.RepHook)
		require.NoError(t, err)
		events = append(events, r.Event)
		if r.Event == last {
			return events
		}
	}
}

func TestTUILoneEscapeCancelsTheTurn(t *testing.T) {
	t.Parallel()
	p := startTUI(t)
	p.do(t, fake.Command{Cmd: fake.CmdTurnStart})
	p.screenWith(t, "busy")

	// A lone ESC is the Escape key once its wait for a sequence runs out.
	p.press(t, "\x1b")
	_, err := p.s.Await(p.ctx, fake.RepInterrupt)
	require.NoError(t, err)
	p.screenWith(t, "interrupted")
	p.do(t, fake.Command{Cmd: fake.CmdText, Text: "after"})
	assert.Contains(t, p.hooksThrough(t, fake.HookText), fake.HookTurnEnd, "the cancel ended the turn by hook")
}

func TestTUIQuietCancelRunsNoTurnEndHook(t *testing.T) {
	t.Parallel()
	p := startTUI(t)
	p.do(t, fake.Command{Cmd: fake.CmdQuietCancel, On: true})
	p.do(t, fake.Command{Cmd: fake.CmdTurnStart})
	p.press(t, "\x1b")
	_, err := p.s.Await(p.ctx, fake.RepInterrupt)
	require.NoError(t, err)
	p.screenWith(t, "interrupted")
	p.do(t, fake.Command{Cmd: fake.CmdText, Text: "after"})
	assert.NotContains(t, p.hooksThrough(t, fake.HookText), fake.HookTurnEnd)
}

func TestTUIIgnoredInterruptKeepsTheTurn(t *testing.T) {
	t.Parallel()
	p := startTUI(t)
	p.do(t, fake.Command{Cmd: fake.CmdIgnoreInterrupts, On: true})
	p.do(t, fake.Command{Cmd: fake.CmdTurnStart})
	p.press(t, "\x1b")
	_, err := p.s.Await(p.ctx, fake.RepInterrupt)
	require.NoError(t, err)

	p.do(t, fake.Command{Cmd: fake.CmdText, Text: "still"})
	s := p.screenWith(t, "still")
	assert.Contains(t, s, "busy")
	assert.NotContains(t, s, "interrupted")
}

func TestTUICancelOutsideATurnClearsTheInput(t *testing.T) {
	t.Parallel()
	p := startTUI(t)
	p.press(t, "abc")
	p.screenWith(t, "> abc")
	p.press(t, "\x1b")
	_, err := p.s.Await(p.ctx, fake.RepInterrupt)
	require.NoError(t, err)
	s := p.screenWith(t, "idle")
	assert.NotContains(t, s, "abc")
}

func TestTUIDroppedSubmitsAreReportedAsDropped(t *testing.T) {
	t.Parallel()
	p := startTUI(t)
	p.do(t, fake.Command{Cmd: fake.CmdDropSubmits, Count: 1})
	p.press(t, "hi\r")
	r, err := p.s.Await(p.ctx, fake.RepKey)
	require.NoError(t, err)
	assert.True(t, r.Dropped)

	p.press(t, "\r")
	r, err = p.s.Await(p.ctx, fake.RepKey)
	require.NoError(t, err)
	assert.False(t, r.Dropped)
	r, err = p.s.Await(p.ctx, fake.RepUser)
	require.NoError(t, err)
	assert.Equal(t, "hi", r.Text, "the dropped Enter left the input for the next")
}

func TestTUIExitsWhenTheTerminalGoesAway(t *testing.T) {
	t.Parallel()
	p := startTUI(t)
	require.NoError(t, p.stdin.Close())
	assert.Equal(t, 0, <-p.exited)

	// A test scripting the gone fake is told why it went, and its last
	// report never reaches the stream a test reads in order.
	_, err := p.s.Do(p.ctx, fake.Command{Cmd: fake.CmdText, Text: "late"})
	require.ErrorContains(t, err, "the fake exited 0: its stdin ended: EOF")
	_, err = p.s.Await(p.ctx, fake.RepExiting)
	require.ErrorContains(t, err, "session ended waiting for exiting (the fake exited 0: its stdin ended: EOF)")
}

func TestTUIToldToExitSaysSo(t *testing.T) {
	t.Parallel()
	p := startTUI(t)
	p.do(t, fake.Command{Cmd: fake.CmdExit, Code: 3})
	assert.Equal(t, 3, <-p.exited)
	_, err := p.s.Await(p.ctx, fake.RepExiting)
	require.ErrorContains(t, err, "the fake exited 3: it was told to exit")
}

func TestTUIResumingMissingIDWarnsAndStartsANewConversation(t *testing.T) {
	t.Parallel()
	p := startTUI(t, "--resume", fake.MissingID)
	assert.Equal(t, "t1", p.s.ID)
	assert.False(t, p.s.Resumed)
	screen := p.screenWith(t, "fake-tui t1")
	assert.True(t, strings.HasPrefix(screen, "\x1b[H\x1b[2Jwarning: conversation \""+fake.MissingID+"\" not found\r\n"), screen)
}

func TestTUIRunsCommandsAndTheRestOfItsHooks(t *testing.T) {
	t.Parallel()
	p := startTUI(t)
	p.do(t, fake.Command{Cmd: fake.CmdUsage})
	assert.Contains(t, p.hooksThrough(t, fake.HookUsage), fake.HookUsage)
	p.do(t, fake.Command{Cmd: fake.CmdStep})
	p.hooksThrough(t, fake.HookStep)
	p.do(t, fake.Command{Cmd: fake.CmdHook, Text: "a_new_hook"})
	p.hooksThrough(t, "a_new_hook")

	r, err := p.s.Do(p.ctx, fake.Command{Cmd: fake.CmdRun, Argv: []string{"sh", "-c", "exit 3"}})
	require.NoError(t, err)
	assert.Equal(t, 3, r.Code)
	_, err = p.s.Do(p.ctx, fake.Command{Cmd: "bogus"})
	require.ErrorContains(t, err, `unknown command "bogus"`)
}

func TestTUIBackspaceTakesTheLastRune(t *testing.T) {
	t.Parallel()
	p := startTUI(t)
	p.press(t, "\x7fné\x7fo\r")
	r, err := p.s.Await(p.ctx, fake.RepUser)
	require.NoError(t, err)
	assert.Equal(t, "no", r.Text)
}

// On its own, with no controller, the TUI answers each message with a turn
// that echoes it.
func TestTUIAutonomousEchoesEachMessage(t *testing.T) {
	t.Parallel()
	hooks := filepath.Join(t.TempDir(), "hooks")
	hook, err := json.Marshal([]string{"sh", "-c", `cat >> "$0"; echo >> "$0"`, hooks})
	require.NoError(t, err)
	env := map[string]string{fake.EnvID: "alone", fake.EnvHookCmd: string(hook)}
	code := fake.Main([]string{"--tui"}, strings.NewReader("hi\r"+fake.TUIQuit+"\r"), io.Discard, func(k string) string { return env[k] })
	assert.Equal(t, 0, code)
	got, err := os.ReadFile(hooks) // #nosec G304 -- the test's own file
	require.NoError(t, err)
	assert.Contains(t, string(got), `"text":"echo: hi"`)
	assert.Contains(t, string(got), `"outcome":"completed"`)
}

// A turn-end hook that has a message for the harness keeps the turn going
// with it, as agy's Stop hook does.
func TestTUITurnEndHookCanKeepTheTurnGoing(t *testing.T) {
	t.Parallel()
	p := startTUIHooked(t, []string{"sh", "-c", `[ "$1" != turn_end ] || echo '{"continue":true,"inject":[{"from":"user","text":"one more"}]}'`, "hook"})
	p.do(t, fake.Command{Cmd: fake.CmdTurnStart})
	p.do(t, fake.Command{Cmd: fake.CmdTurnEnd, Outcome: "completed"})
	r, err := p.s.Await(p.ctx, fake.RepUser)
	require.NoError(t, err)
	assert.Equal(t, &fake.Report{Rep: fake.RepUser, Text: "one more", From: "user", MidTurn: true, Via: fake.ViaHook}, r)
}

func TestTUIResumedConversationSaysSoInItsTitle(t *testing.T) {
	t.Parallel()
	startTUI(t, "--resume", "t9").screenWith(t, "fake-tui t9 (resumed)")
}
