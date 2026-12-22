package tuidriver_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake/faketest"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/tuidriver"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/versions"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
)

// warningsAfterClose lets go of the conversation and returns the warnings
// it emitted: Close waits for its watchers, so none is still to come.
func warningsAfterClose(t *testing.T, r *rig) []string {
	t.Helper()
	require.NoError(t, r.conv.Close())
	var out []string
	for ev := range r.conv.Events() {
		if ev.Kind == harness.Warning {
			out = append(out, ev.Text)
		}
	}
	return out
}

// idleClock is a fake clock that says when the screen watcher, the one user
// of its tickers, is back waiting for its next tick: it asks for the
// ticker's channel each time it waits, so by then it has handled the last
// read whole.
type idleClock struct {
	*clock.Fake
	waits chan struct{}
}

func (c *idleClock) NewTicker(d time.Duration) clock.Ticker {
	return &idleTicker{Ticker: c.Fake.NewTicker(d), waits: c.waits}
}

type idleTicker struct {
	clock.Ticker
	waits chan struct{}
}

func (t *idleTicker) C() <-chan time.Time {
	t.waits <- struct{}{}
	return t.Ticker.C()
}

// screenRig is a rig whose screen the test has read, a poll at a time,
// warning after a stretch of unknown screen of unknownAfter.
func screenRig(t *testing.T, unknownAfter time.Duration) (*rig, func()) {
	t.Helper()
	clk := clock.NewFake(t0)
	waits := make(chan struct{}, 1)
	r := &rig{clk: clk, TUI: faketest.NewTUI(t, &faketest.TUIOptions{
		Clock: &idleClock{Fake: clk, waits: waits}, PollInterval: poll, ConfirmTimeout: confirm, UnknownScreenAfter: unknownAfter,
	})}
	ctx := testwait.Context(t, "the rig's steps")
	r.ctx = ctx
	r.conv = r.launch(t, nil)
	idle := func() {
		select {
		case <-waits:
		case <-ctx.Done():
			require.FailNow(t, "the screen watcher never waited for its next tick")
		}
	}
	idle()
	// poll runs one screen read, and returns once it has been handled: one
	// still under way would take its time from the next poll's clock.
	return r, func() {
		r.clk.Advance(poll)
		idle()
	}
}

// startTurn starts a turn without reading the events, as inTurn does: a
// warning before it would be lost. The fake acks a command once its hook
// has been answered, so the turn is running by then.
func startTurn(t *testing.T, r *rig) {
	t.Helper()
	r.do(t, fake.Command{Cmd: fake.CmdTurnStart})
}

// onScreen waits for the fake's screen to show text.
func (r *rig) onScreen(t *testing.T, text string) {
	t.Helper()
	testwait.Until(t, "the fake's screen to show "+text, func() bool {
		s, err := r.Host.Capture(r.ctx, fake.SessionName("a1"))
		return err == nil && strings.Contains(s, text)
	})
}

// A footer the profile doesn't know leaves a turn's end unseen: once a
// running turn's screen has matched no marker for a while, that is warned
// of, once for the stretch. An idle screen, or one during a tool call (a
// permission prompt waiting on a person), isn't.
func TestAnUnknownScreenInARunningTurnIsWarnedOfOnce(t *testing.T) {
	t.Parallel()
	const after = 3 * poll
	r, pollScreen := screenRig(t, after)
	// Each phase draws its own footer, so the warning's last line says
	// which phase it came from.
	r.do(t, fake.Command{Cmd: fake.CmdFooter, Text: "[fake] drifted while waiting"})
	r.onScreen(t, "drifted while waiting")
	for range 6 {
		pollScreen() // idle: no turn to lose
	}
	startTurn(t, r)
	r.do(t, fake.Command{Cmd: fake.CmdToolStart, Tool: "bash", Text: "true"})
	r.do(t, fake.Command{Cmd: fake.CmdFooter, Text: "[fake] in a tool, drifted"})
	r.onScreen(t, "in a tool, drifted")
	for range 6 {
		pollScreen() // a tool call: maybe a prompt
	}
	r.do(t, fake.Command{Cmd: fake.CmdToolEnd, Tool: "bash"})
	r.do(t, fake.Command{Cmd: fake.CmdFooter, Text: "[fake] a footer of a newer release"})
	r.onScreen(t, "a newer release")
	for range 12 {
		pollScreen()
	}

	got := warningsAfterClose(t, r)
	require.Len(t, got, 1)
	// The stretch's first read starts it, and the read a full threshold
	// later warns: an earlier warning would name a shorter stretch.
	assert.Equal(t, `fake's screen has matched neither its busy nor its idle marker for 3s of a running turn (its last line: "[fake] a footer of a newer release"): its TUI may have changed, and the turn's end may go unseen`, got[0])
}

// A stretch ends when the screen reads again, so a later one is warned of
// afresh.
func TestEachStretchOfUnknownScreenIsWarnedOf(t *testing.T) {
	t.Parallel()
	r, pollScreen := screenRig(t, 2*poll)
	startTurn(t, r)
	for range 2 {
		r.do(t, fake.Command{Cmd: fake.CmdFooter, Text: "[fake] drifted"})
		r.onScreen(t, "drifted")
		for range 5 {
			pollScreen()
		}
		r.do(t, fake.Command{Cmd: fake.CmdFooter})
		r.onScreen(t, "[fake] busy")
		pollScreen()
		pollScreen()
	}
	assert.Len(t, warningsAfterClose(t, r), 2)
}

// A hook the profile can't read is answered, and counted: past a
// threshold, it is warned of.
func TestUnknownHooksAreWarnedOfPastAThreshold(t *testing.T) {
	t.Parallel()
	r, hub := tapped(t)
	for range 20 {
		require.NoError(t, hub.run(r.ctx, fake.SessionName("a1"), "NewHook", &fake.HookPayload{ConversationID: r.fake.ID}))
	}
	got := warningsAfterClose(t, r)
	require.Len(t, got, 1)
	assert.Equal(t, `20 hooks from fake this session were unknown or undecodable, the last hook NewHook (fake: unknown hook "NewHook"): its protocol may have changed`, got[0])
}

func versionWarnings(t *testing.T, args []string, tested versions.Range) []string {
	t.Helper()
	r := newRig(t)
	r.Harness.VersionArgs, r.Harness.Tested = args, tested
	// Not launch, which skips what comes before Ready: the warning may
	// come before it.
	conv, err := r.Harness.Start(r.ctx, faketest.Workspace(t, "a1"), nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conv.Stop(context.Background(), true) })
	// Start returns once the version is checked.
	r.conv = conv.(*tuidriver.Conversation)
	return warningsAfterClose(t, r)
}

// The harness's version is checked as its session starts, against the
// profile's tested range.
func TestTheHarnessVersionIsCheckedAtStart(t *testing.T) {
	t.Parallel()
	assert.Empty(t, versionWarnings(t, []string{"--version"}, versions.Range{Min: "1.4", Below: "1.5"}))
	assert.Equal(t, []string{"fake 1.4.2 is outside the tested range (1.0 up to 1.4): its protocol may have changed"},
		versionWarnings(t, []string{"--version"}, versions.Range{Min: "1.0", Below: "1.4"}))
}

// A version the harness no longer prints where the profile reads it is
// drift too: the check can't happen.
func TestAnUnreadableVersionIsWarnedOf(t *testing.T) {
	t.Parallel()
	got := versionWarnings(t, []string{"--version", "garbled"}, versions.Range{Min: "1.4", Below: "1.5"})
	require.Len(t, got, 1)
	assert.Contains(t, got[0], `couldn't read fake's version (`)
	assert.Contains(t, got[0], `--version garbled: no version in "fakeharness, version unknown"), to check it against the tested range (1.4 up to 1.5)`)
}

// A tool call between two screen reads ends the stretch, though no read saw
// it: what follows is a stretch of its own.
func TestAToolCallBetweenReadsEndsTheStretch(t *testing.T) {
	t.Parallel()
	r, pollScreen := screenRig(t, 10*poll)
	startTurn(t, r)
	r.do(t, fake.Command{Cmd: fake.CmdFooter, Text: "[fake] drifted"})
	r.onScreen(t, "drifted")
	// Reads and ticks needn't pair one to one, so the margins are wide:
	// the stretch is some 8s old at the tool, and the new one at most 4s
	// at the end, either side of 10s.
	for range 8 {
		pollScreen()
	}
	r.do(t, fake.Command{Cmd: fake.CmdToolStart, Tool: "bash", Text: "true"})
	r.do(t, fake.Command{Cmd: fake.CmdToolEnd, Tool: "bash"})
	for range 4 {
		pollScreen()
	}
	assert.Empty(t, warningsAfterClose(t, r), "at most four reads into the new stretch")
}
