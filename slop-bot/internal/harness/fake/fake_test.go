package fake_test

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/conformance"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake/faketest"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript"
)

func TestMain(m *testing.M) { faketest.Main(m) }

// The fake's transcript, read a line at a time as a follow does, is the
// same as read whole.
func TestTheFakesTranscriptStreams(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	r := (&fake.Harness{TranscriptDir: dir}).Transcripts()
	s, ok := r.(transcript.Streamer)
	require.True(t, ok)
	data := []byte(`{"kind":"user","text":"hi"}` + "\n" + `not json` + "\n" + `{"kind":"assistant","text":"hello"}` + "\n")
	var streamed []transcript.Entry
	p := s.NewParser()
	for _, line := range transcript.Lines(data) {
		streamed = append(streamed, p.Line(line)...)
	}
	assert.Equal(t, []transcript.Entry{{Kind: transcript.User, Text: "hi"}, {Kind: transcript.Assistant, Text: "hello"}}, streamed,
		"a line it can't read is passed over")
}

// Without steering, a message held for the turn's end goes when an
// interrupt ends the turn too: as the next turn's.
func TestTheNoSteerFakeTakesAHeldMessageAtAnInterrupt(t *testing.T) {
	t.Parallel()
	s := faketest.RPCNoSteerSubject(t)
	ctx, cancel := context.WithTimeout(context.Background(), faketest.Timeout)
	defer cancel()
	conv, err := s.Harness.Start(ctx, s.Workspace(t), nil)
	require.NoError(t, err)
	defer func() { _ = conv.Stop(context.Background(), true) }()
	p := s.Puppet.(*faketest.Puppet)
	_, _, err = p.Started(ctx)
	require.NoError(t, err)
	sess := p.Session()
	require.NoError(t, conv.Send(ctx, &harness.Message{Text: "go"}))
	_, err = sess.Await(ctx, fake.RepUser)
	require.NoError(t, err)
	_, err = sess.Do(ctx, fake.Command{Cmd: fake.CmdTurnStart})
	require.NoError(t, err)

	require.NoError(t, conv.Send(ctx, &harness.Message{Text: "after"}))
	require.NoError(t, conv.Interrupt(ctx))
	_, err = sess.Await(ctx, fake.RepInterrupt)
	require.NoError(t, err)
	r, err := sess.Await(ctx, fake.RepUser)
	require.NoError(t, err)
	assert.Equal(t, "after", r.Text)
	assert.False(t, r.MidTurn)
}

// A forced stop ends an in-process fake that is running a command, as a
// signal to its process group ends a fake in its own process: the command
// doesn't hold the exit up.
func TestAForcedStopEndsAnInProcessFakeRunningACommand(t *testing.T) {
	t.Parallel()
	s := faketest.InProcessSubject(t)
	ctx, cancel := context.WithTimeout(context.Background(), faketest.Timeout)
	defer cancel()
	conv, err := s.Harness.Start(ctx, s.Workspace(t), nil)
	require.NoError(t, err)
	p := s.Puppet.(*faketest.Puppet)
	_, _, err = p.Started(ctx)
	require.NoError(t, err)

	// The command says it has started through a FIFO, then runs until
	// killed.
	fifo := filepath.Join(t.TempDir(), "started")
	require.NoError(t, syscall.Mkfifo(fifo, 0o600))
	ran := make(chan error, 1)
	go func() {
		_, err := p.Session().Do(ctx, fake.Command{Cmd: fake.CmdRun, Argv: []string{"sh", "-c", `echo started > "$0"; exec sleep 600`, fifo}})
		ran <- err
	}()
	started, err := os.ReadFile(fifo) // #nosec G304 -- the test's own FIFO
	require.NoError(t, err)
	require.Equal(t, "started\n", string(started))

	require.NoError(t, conv.Stop(ctx, true))
	var exited *harness.Event
	for ev := range conv.Events() {
		if ev.Kind == harness.Exited {
			exited = &ev
		}
	}
	require.NotNil(t, exited)
	assert.Equal(t, 128+int(syscall.SIGTERM), exited.ExitCode, "ended as a signalled process is")
	// Whether the killed command's report beat the session's end is a race:
	// what matters is that the Do returned.
	select {
	case err := <-ran:
		t.Logf("the command's Do returned: %v", err)
	case <-ctx.Done():
		require.FailNow(t, "the command's Do never returned")
	}
}

func TestConformance(t *testing.T) {
	t.Parallel()
	conformance.Run(t, faketest.RPCSubject)
}

// Hosted in tmux, as the daemon runs it, the driver keeps the same
// contract.
func TestConformanceHosted(t *testing.T) {
	t.Parallel()
	conformance.Run(t, faketest.HostedSubject)
}

// fake/rpc as a harness that can't steer: the suite's cases for a driver
// without MidTurnSteer run against it.
func TestConformanceNoSteer(t *testing.T) {
	t.Parallel()
	conformance.Run(t, faketest.RPCNoSteerSubject)
}

// In the test's process the fake keeps the contract it keeps in its own,
// so the suites that run it there test the same driver.
func TestConformanceInProcess(t *testing.T) {
	t.Parallel()
	conformance.Run(t, faketest.InProcessSubject)
}

func TestConformanceInProcessNoSteer(t *testing.T) {
	t.Parallel()
	conformance.Run(t, faketest.InProcessNoSteerSubject)
}

// The same suite as fake/rpc: the proof that the core can't tell the two
// kits apart.
func TestConformanceTUI(t *testing.T) {
	t.Parallel()
	conformance.Run(t, faketest.TUISubject)
}

// A graceful Stop right after an idle Send must wait for the turn that Send
// started, even though the harness hasn't reported it yet.
func TestStopRightAfterSendWaitsForThatTurn(t *testing.T) {
	t.Parallel()
	for name, subject := range map[string]func(*testing.T) *conformance.Subject{
		"rpc": faketest.RPCSubject,
		"tui": faketest.TUISubject,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := subject(t)
			ctx, cancel := context.WithTimeout(context.Background(), faketest.Timeout)
			defer cancel()
			conv, err := s.Harness.Start(ctx, s.Workspace(t), nil)
			require.NoError(t, err)
			defer func() { _ = conv.Stop(context.Background(), true) }()
			p := s.Puppet.(*faketest.Puppet)
			_, _, err = p.Started(ctx)
			require.NoError(t, err)

			require.NoError(t, conv.Send(ctx, &harness.Message{Text: "work"}))
			// The fake hasn't started the turn yet; Stop must wait for it.
			stopped := conformance.StopWaiting(ctx, t, conv)
			sess := p.Session()
			_, err = sess.Await(ctx, fake.RepUser)
			require.NoError(t, err)
			for _, c := range []fake.Command{{Cmd: fake.CmdTurnStart}, {Cmd: fake.CmdTurnEnd}} {
				_, err := sess.Do(ctx, c)
				require.NoError(t, err)
			}
			require.NoError(t, <-stopped)
		})
	}
}

// The fake keeps a transcript of what it did, in the normalised format,
// and reports limits as a harness does: what the daemon's transcript and
// limit paths are tested with.
func TestTheFakeKeepsATranscriptAndReportsLimits(t *testing.T) {
	t.Parallel()
	s := faketest.RPCSubject(t)
	h := s.Harness.(*fake.Harness)
	h.TranscriptDir = t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), faketest.Timeout)
	defer cancel()
	conv, err := h.Start(ctx, s.Workspace(t), nil)
	require.NoError(t, err)
	defer func() { _ = conv.Stop(context.Background(), true) }()
	p := s.Puppet.(*faketest.Puppet)
	_, _, err = p.Started(ctx)
	require.NoError(t, err)
	sess := p.Session()

	require.NoError(t, conv.Send(ctx, &harness.Message{Text: "list it"}))
	_, err = sess.Expect(ctx, fake.RepUser)
	require.NoError(t, err)
	resets := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	for _, c := range []fake.Command{
		{Cmd: fake.CmdTurnStart}, {Cmd: fake.CmdToolStart, Tool: "shell", Text: "ls"}, {Cmd: fake.CmdToolEnd, Tool: "shell", Text: "a.txt"},
		{Cmd: fake.CmdText, Text: "one file"}, {Cmd: fake.CmdLimit, Window: "five_hour", Used: 97.5, ResetsAt: resets.Unix()}, {Cmd: fake.CmdTurnEnd},
	} {
		_, err := sess.Do(ctx, c)
		require.NoError(t, err)
	}
	var limit *harness.Limit
	for ev := range conv.Events() {
		if ev.Kind == harness.LimitReport {
			limit = ev.Limit
		}
		if ev.Kind == harness.TurnEnded {
			break
		}
	}
	assert.Equal(t, &harness.Limit{Window: "five_hour", UsedPercent: 97.5, ResetsAt: resets}, limit)

	r := h.Transcripts()
	path, err := r.Locate(conv.Ref().ID)
	require.NoError(t, err)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	entries, err := r.Parse(data)
	require.NoError(t, err)
	for i := range entries {
		assert.False(t, entries[i].At.IsZero())
		entries[i].At = time.Time{}
	}
	assert.Equal(t, []transcript.Entry{
		{Kind: transcript.User, Text: "list it"},
		{Kind: transcript.ToolCall, Tool: "shell", CallID: "call-1", Text: "ls"},
		{Kind: transcript.ToolResult, Tool: "shell", CallID: "call-1", Text: "a.txt"},
		{Kind: transcript.Assistant, Text: "one file"},
	}, entries)
}
