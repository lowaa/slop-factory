package rpcdriver

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/conformance"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
)

// rawCodec reports what each line names, as a codec reports its
// harness's raw run starts and ends: "start", "end", or "end+start" (an
// interrupted turn's end with the next turn's start, from one line).
type rawCodec struct{ readyCodec }

func (rawCodec) Send(_ context.Context, w *Wire, msg *harness.Message, _ bool) error {
	return w.WriteMessage([]byte(msg.Text), msg)
}

// resendCodec writes held, a message it was holding, when the harness's
// "resend" line says it may, as pi resends what it refused at a settle.
type resendCodec struct {
	rawCodec
	held *harness.Message
	// resent closes once the resend is queued.
	resent chan struct{}
}

func (c *resendCodec) Decode(line []byte, w *Wire) ([]harness.Event, error) {
	if string(line) != "resend" {
		return nil, nil
	}
	defer close(c.resent)
	return nil, w.WriteMessage([]byte(c.held.Text), c.held)
}

// A message the codec writes of its own accord (a resend), still queued
// when the harness exits, is Undelivered too: the codec let go of it once
// queued, so only the Wire knows it never went.
func TestAMessageACodecResentIsUndeliveredUntilWritten(t *testing.T) {
	t.Parallel()
	sh, err := exec.LookPath("sh")
	require.NoError(t, err)
	held := &harness.Message{Text: strings.Repeat("x", 1<<20), IDs: []int64{7}}
	codec := &resendCodec{held: held, resent: make(chan struct{})}
	c, err := Start(context.Background(), &Options{
		Harness: "test", Driver: "test", Codec: codec,
		// It asks for the resend, then never reads.
		Spec:   &harness.LaunchSpec{Path: sh, Args: []string{"-c", `echo ready; echo resend; exec sleep 1000`}, Env: []string{"PATH=" + os.Getenv("PATH")}, Dir: t.TempDir()},
		Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}, KillGrace: time.Millisecond,
	})
	require.NoError(t, err)
	t.Cleanup(func() { c.proc.Kill() })
	ctx := testwait.Context(t, "the conversation's steps")
	select {
	case <-codec.resent:
	case <-ctx.Done():
		require.FailNow(t, "the harness never asked for the resend")
	}
	require.NoError(t, c.Stop(ctx, true))
	for range c.Events() {
	}

	var ids []int64
	for _, m := range c.Undelivered() {
		ids = append(ids, m.IDs...)
	}
	assert.Equal(t, []int64{7}, ids)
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
	return startRawWith(t, rawCodec{})
}

// startRawWith is startRaw with codec in rawCodec's place.
func startRawWith(t *testing.T, codec Codec) *Conversation {
	t.Helper()
	sh, err := exec.LookPath("sh")
	require.NoError(t, err)
	c, err := Start(context.Background(), &Options{
		Harness: "test", Driver: "test", Codec: codec,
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
	// end of that turn and a stray end with no turn to end.
	for _, line := range []string{"start", "start", "end+start", "end+end"} {
		require.NoError(t, c.Send(ctx, &harness.Message{Text: line}))
	}
	require.NoError(t, c.Stop(ctx, false))

	assert.Equal(t, []harness.EventKind{
		harness.TurnStarted, harness.TurnEnded, harness.TurnStarted, harness.TurnEnded,
	}, turnKinds(t, c))
}

// A graceful Stop waiting for a turn ends when the harness exits instead:
// the exit settles the turn, and there is nothing left to stop.
func TestAGracefulStopWaitingOnATurnEndsWithTheExit(t *testing.T) {
	t.Parallel()
	c := startRaw(t)
	ctx := testwait.Context(t, "the conversation's steps")
	require.NoError(t, c.Send(ctx, &harness.Message{Text: "start"}))
	for ev := range c.Events() {
		if ev.Kind == harness.TurnStarted {
			break
		}
	}
	stopped := conformance.StopWaiting(ctx, t, c)

	c.proc.Kill()

	select {
	case err := <-stopped:
		require.NoError(t, err)
	case <-ctx.Done():
		require.FailNow(t, "the Stop never ended")
	}
	assert.Empty(t, turnKinds(t, c), "the exit ends the turn, with no TurnEnded")
}

// A harness that never reads holds a Send only until its ctx ends: the
// wait for the write holds no lock (one that held Codex's codec lock
// across the write stopped Decode, filled stdout, and deadlocked both
// pipes), and the line stays queued. Here the message is far past a
// pipe's buffer, and ctx has already ended.
func TestASendWaitsForTheHarnessOnlyUntilItsCtxEnds(t *testing.T) {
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

	ctx := testwait.Context(t, "the conversation's steps")
	ended, end := context.WithCancel(ctx)
	end()
	sent := make(chan error, 1)
	go func() { sent <- c.Send(ended, &harness.Message{Text: strings.Repeat("x", 1<<20)}) }()
	select {
	case err := <-sent:
		require.NoError(t, err, "taken: if the harness exits first, Undelivered says so")
	case <-ctx.Done():
		require.FailNow(t, "Send waited past its ctx for the harness to read")
	}
	require.NoError(t, c.Stop(ctx, true))
}

// A Send returns once its message is in the harness's input, not merely
// queued: what a caller that then lets the turn move on (a test releasing
// a held tool, a person's tell mid-turn) relies on.
func TestASendReturnsOnceItsLinesAreWritten(t *testing.T) {
	t.Parallel()
	sh, err := exec.LookPath("sh")
	require.NoError(t, err)
	c, err := Start(context.Background(), &Options{
		Harness: "test", Driver: "test", Codec: rawCodec{},
		Spec:   &harness.LaunchSpec{Path: sh, Args: []string{"-c", `echo ready; cat >/dev/null`}, Env: []string{"PATH=" + os.Getenv("PATH")}, Dir: t.TempDir()},
		Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}, KillGrace: time.Millisecond,
	})
	require.NoError(t, err)
	t.Cleanup(func() { c.proc.Kill() })
	ctx := testwait.Context(t, "the conversation's steps")

	for range 3 {
		require.NoError(t, c.Send(ctx, &harness.Message{Text: strings.Repeat("x", 1<<20)}))
		c.wire.mu.Lock()
		written, queued := c.wire.written, c.wire.queued
		c.wire.mu.Unlock()
		assert.Equal(t, queued, written, "every line queued is written")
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
	ctx := testwait.Context(t, "the conversation's steps")

	read := &harness.Message{Text: "first", IDs: []int64{1}}
	require.NoError(t, c.Send(ctx, read))
	// Far past a pipe's buffer: it can't all be written to a harness that
	// has stopped reading.
	lost := &harness.Message{Text: strings.Repeat("x", 1<<20), IDs: []int64{2}}
	// Its ctx ends while it waits: the line stays queued.
	waitShort, stop := context.WithCancel(ctx)
	stop()
	require.NoError(t, c.Send(waitShort, lost))
	require.NoError(t, c.Stop(ctx, true))
	for range c.Events() {
	}

	var ids []int64
	for _, m := range c.Undelivered() {
		ids = append(ids, m.IDs...)
	}
	assert.Equal(t, []int64{2}, ids)
}

// A turn end that leaves messages to resend keeps a turn running in the
// same step under mu: a graceful Stop reading the turn state between the
// end and the resend would otherwise close stdin on them.
func TestATurnEndWithMessagesToResendKeepsATurnRunning(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		outcome harness.TurnOutcome
		late    bool
	}{
		"completed":                {outcome: harness.TurnCompleted},
		"failed":                   {outcome: harness.TurnFailed},
		"interrupted, then a Send": {outcome: harness.TurnInterrupted, late: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := startRaw(t)
			c.mu.Lock()
			c.turns.Open()
			c.turns.Announce()
			c.held = []*harness.Message{{Text: "held"}}
			c.late = tc.late
			c.mu.Unlock()

			resend := c.deliver([]harness.Event{{Kind: harness.TurnEnded, Outcome: tc.outcome}})

			assert.True(t, resend)
			c.mu.Lock()
			defer c.mu.Unlock()
			assert.True(t, c.turns.Running())
		})
	}
}

// refusingInterrupt is a codec whose interrupt can't be sent.
type refusingInterrupt struct{ rawCodec }

func (refusingInterrupt) Interrupt(context.Context, *Wire) error { return errors.New("broken pipe") }

// An interrupt that never reached the harness doesn't make a later Send
// "stop, do this instead".
func TestAFailedInterruptDoesntMarkTheTurnInterrupted(t *testing.T) {
	t.Parallel()
	c := startRawWith(t, refusingInterrupt{})
	c.mu.Lock()
	c.turns.Open()
	c.mu.Unlock()
	require.Error(t, c.Interrupt(context.Background()))
	c.mu.Lock()
	defer c.mu.Unlock()
	assert.False(t, c.interrupted)
}

// A Send can take the held messages between a turn's end and its resend:
// the resend then has nothing to do, and opens no turn.
func TestAResendWithNothingHeldOpensNoTurn(t *testing.T) {
	t.Parallel()
	c := startRaw(t)
	c.resend()
	c.mu.Lock()
	defer c.mu.Unlock()
	assert.False(t, c.turns.Running())
}

func TestAFailureThatWaitsKeepsHeldMessagesForTheNextSend(t *testing.T) {
	t.Parallel()
	for _, cause := range []harness.FailureCause{harness.FailureLimit, harness.FailureNetwork} {
		t.Run(string(cause), func(t *testing.T) {
			t.Parallel()
			c := startRaw(t)
			c.mu.Lock()
			c.turns.Open()
			c.turns.Announce()
			c.held = []*harness.Message{{Text: "held"}}
			c.mu.Unlock()
			resend := c.deliver([]harness.Event{{Kind: harness.TurnEnded, Outcome: harness.TurnFailed, Cause: cause}})
			assert.False(t, resend)
			c.retry()
			assert.False(t, c.deliver(nil), "a late steer refusal must wait for the scheduler too")
			c.mu.Lock()
			assert.False(t, c.turns.Running())
			assert.Len(t, c.held, 1)
			c.mu.Unlock()
			require.NoError(t, c.Send(context.Background(), &harness.Message{Text: "resume"}))
			c.mu.Lock()
			defer c.mu.Unlock()
			assert.Empty(t, c.held)
			assert.False(t, c.failureWait)
		})
	}
}

func TestCancelledTurnWaitLeavesTheSessionRunning(t *testing.T) {
	t.Parallel()
	c := startRaw(t)
	require.NoError(t, c.Send(t.Context(), &harness.Message{Text: "start"}))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.False(t, c.WaitForTurn(ctx))
	require.NoError(t, c.Send(t.Context(), &harness.Message{Text: "end+start"}))
	require.NoError(t, c.Stop(ctx, false))
	assert.ErrorIs(t, c.Send(t.Context(), &harness.Message{Text: "late"}), harness.ErrExited)
}
