package rpcdriver

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/go-clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

// rawCodec reports what each line names, as a codec reports its
// harness's raw run starts and ends: "start", "end", or "end+start" (an
// interrupted turn's end with the next turn's start, from one line).
type rawCodec struct{ readyCodec }

func (rawCodec) Send(_ context.Context, w *Wire, msg *harness.Message, _ bool) error {
	return w.WriteLine([]byte(msg.Text))
}

func (rawCodec) Decode(line []byte, _ *Wire) ([]harness.Event, error) {
	var evs []harness.Event
	for _, part := range strings.Split(string(line), "+") {
		switch part {
		case "start":
			evs = append(evs, harness.Event{Kind: harness.TurnStarted})
		case "end":
			evs = append(evs, harness.Event{Kind: harness.TurnEnded, Outcome: harness.TurnInterrupted})
		}
	}
	return evs, nil
}

// startRaw runs a script that prints, for each line it reads, the line
// itself: the test scripts the harness's records through Send.
func startRaw(t *testing.T) *Conversation {
	t.Helper()
	sh, err := exec.LookPath("sh")
	require.NoError(t, err)
	c, err := Start(context.Background(), &Options{
		Harness: "test", Driver: "test", Codec: rawCodec{},
		Spec: &harness.LaunchSpec{Path: sh, Args: []string{"-c", `echo ready; while read l; do echo "$l"; done`},
			Env: []string{"PATH=" + os.Getenv("PATH")}, Dir: t.TempDir()},
		Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{},
	})
	require.NoError(t, err)
	t.Cleanup(func() { c.proc.Kill() })
	return c
}

func turnKinds(t *testing.T, c *Conversation) []harness.EventKind {
	t.Helper()
	var out []harness.EventKind
	for ev := range c.Events() {
		if ev.Kind == harness.TurnStarted || ev.Kind == harness.TurnEnded {
			out = append(out, ev.Kind)
		}
	}
	return out
}

func TestTheKitBracketsTurnsWhateverTheCodecReports(t *testing.T) {
	t.Parallel()
	c := startRaw(t)
	ctx := context.Background()
	// A duplicate start, then an end with a start in one line, then the
	// end of that turn.
	for _, line := range []string{"start", "start", "end+start", "end"} {
		require.NoError(t, c.Send(ctx, &harness.Message{Text: line}))
	}
	require.NoError(t, c.Stop(ctx, false))

	assert.Equal(t, []harness.EventKind{
		harness.TurnStarted, harness.TurnEnded, harness.TurnStarted, harness.TurnEnded,
	}, turnKinds(t, c))
}

// A Send never waits on the harness reading its stdin: one that did held a
// codec's lock (Codex's) across the write, so Decode stopped, stdout
// filled, and a harness blocked writing it never read stdin again. Here
// the harness never reads, and the message is far past a pipe's buffer.
func TestSendDoesNotWaitForTheHarnessToRead(t *testing.T) {
	t.Parallel()
	sh, err := exec.LookPath("sh")
	require.NoError(t, err)
	c, err := Start(context.Background(), &Options{
		Harness: "test", Driver: "test", Codec: rawCodec{},
		Spec:   &harness.LaunchSpec{Path: sh, Args: []string{"-c", `echo ready; exec sleep 1000`}, Env: []string{"PATH=" + os.Getenv("PATH")}, Dir: t.TempDir()},
		Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}, KillGrace: time.Millisecond,
	})
	require.NoError(t, err)
	t.Cleanup(func() { c.proc.Kill() })

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sent := make(chan error, 1)
	go func() { sent <- c.Send(ctx, &harness.Message{Text: strings.Repeat("x", 1<<20)}) }()
	select {
	case err := <-sent:
		require.NoError(t, err)
	case <-ctx.Done():
		require.FailNow(t, "Send waited for the harness to read")
	}
	require.NoError(t, c.Stop(ctx, true))
}

// A consumer that sees Exited and sends at once is told the session has
// exited: the exit is marked in the step that queues Exited, not after.
func TestASendRightAfterExitedIsErrExited(t *testing.T) {
	t.Parallel()
	sh, err := exec.LookPath("sh")
	require.NoError(t, err)
	c, err := Start(context.Background(), &Options{
		Harness: "test", Driver: "test", Codec: rawCodec{},
		Spec:   &harness.LaunchSpec{Path: sh, Args: []string{"-c", `echo ready`}, Env: []string{"PATH=" + os.Getenv("PATH")}, Dir: t.TempDir()},
		Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{},
	})
	require.NoError(t, err)
	for ev := range c.Events() {
		if ev.Kind == harness.Exited {
			require.ErrorIs(t, c.Send(context.Background(), &harness.Message{Text: "late"}), harness.ErrExited)
			require.ErrorIs(t, c.Interrupt(context.Background()), harness.ErrExited)
		}
	}
}

func TestAnUnannouncedTurnEndGetsItsStart(t *testing.T) {
	t.Parallel()
	c := startRaw(t)
	ctx := context.Background()
	require.NoError(t, c.Send(ctx, &harness.Message{Text: "end"}))
	require.NoError(t, c.Stop(ctx, false))

	assert.Equal(t, []harness.EventKind{harness.TurnStarted, harness.TurnEnded}, turnKinds(t, c))
}

// A message Send queued but the harness never got (it died with the line
// still waiting for its stdin) is Undelivered: the caller has it marked
// delivered, and queues it again. One written whole is not.
func TestAMessageStillQueuedAtTheExitIsUndelivered(t *testing.T) {
	t.Parallel()
	sh, err := exec.LookPath("sh")
	require.NoError(t, err)
	c, err := Start(context.Background(), &Options{
		Harness: "test", Driver: "test", Codec: rawCodec{},
		// It reads one line, then stops reading.
		Spec:   &harness.LaunchSpec{Path: sh, Args: []string{"-c", `echo ready; read first; echo got; exec sleep 1000`}, Env: []string{"PATH=" + os.Getenv("PATH")}, Dir: t.TempDir()},
		Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}, KillGrace: time.Millisecond,
	})
	require.NoError(t, err)
	t.Cleanup(func() { c.proc.Kill() })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	read := &harness.Message{Text: "first", IDs: []int64{1}}
	require.NoError(t, c.Send(ctx, read))
	// Far past a pipe's buffer: it can't all be written to a harness that
	// has stopped reading.
	lost := &harness.Message{Text: strings.Repeat("x", 1<<20), IDs: []int64{2}}
	require.NoError(t, c.Send(ctx, lost))
	require.NoError(t, c.Stop(ctx, true))
	for range c.Events() {
	}

	var ids []int64
	for _, m := range c.Undelivered() {
		ids = append(ids, m.IDs...)
	}
	assert.Equal(t, []int64{2}, ids)
}
