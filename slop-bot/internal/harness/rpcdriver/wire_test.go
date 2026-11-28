package rpcdriver

import (
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/go-clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

// lineCodec sends each message's text as a line.
type lineCodec struct{ readyCodec }

func (lineCodec) Send(_ context.Context, w *Wire, msg *harness.Message, _ bool) error {
	return w.WriteMessage([]byte(msg.Text), msg)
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
		Harness: "test", Driver: "test", Codec: lineCodec{},
		Spec:   &harness.LaunchSpec{Path: sh, Args: []string{"-c", `echo ready; exec sleep 1000`}, Env: []string{"PATH=" + os.Getenv("PATH")}, Dir: t.TempDir()},
		Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}, KillGrace: time.Millisecond,
	})
	require.NoError(t, err)
	t.Cleanup(func() { c.proc.Kill() })

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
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
		Harness: "test", Driver: "test", Codec: lineCodec{},
		Spec:   &harness.LaunchSpec{Path: sh, Args: []string{"-c", `echo ready; cat >/dev/null`}, Env: []string{"PATH=" + os.Getenv("PATH")}, Dir: t.TempDir()},
		Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}, KillGrace: time.Millisecond,
	})
	require.NoError(t, err)
	t.Cleanup(func() { c.proc.Kill() })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	for range 3 {
		require.NoError(t, c.Send(ctx, &harness.Message{Text: strings.Repeat("x", 1<<20)}))
		c.wire.mu.Lock()
		written, queued := c.wire.written, c.wire.queued
		c.wire.mu.Unlock()
		assert.Equal(t, queued, written, "every line queued is written")
	}
	require.NoError(t, c.Stop(ctx, true))
}

// A message Send queued but the harness never got (it died with the line
// still waiting for its stdin) is Undelivered: the caller has it marked
// delivered, and queues it again. One written whole is not.
func TestAMessageStillQueuedAtTheExitIsUndelivered(t *testing.T) {
	t.Parallel()
	sh, err := exec.LookPath("sh")
	require.NoError(t, err)
	c, err := Start(context.Background(), &Options{
		Harness: "test", Driver: "test", Codec: lineCodec{},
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

func TestAQueuedWireWritesInOrderThenClosesOnClose(t *testing.T) {
	t.Parallel()
	r, wc := io.Pipe()
	w := newQueuedWire(wc)
	for i := range 3 {
		require.NoError(t, w.WriteLine([]byte(strconv.Itoa(i))))
	}
	w.close()
	assert.ErrorIs(t, w.WriteLine([]byte("late")), errWireClosed)

	got, err := io.ReadAll(r)
	require.NoError(t, err, "the pipe closes once the queue is written")
	assert.Equal(t, "0\n1\n2\n", string(got))
}

func TestAWireNobodyReadsFillsThenRefuses(t *testing.T) {
	t.Parallel()
	r, wc := io.Pipe()
	w := newQueuedWire(wc)
	t.Cleanup(w.abort)
	// The writer holds one line, blocked on the pipe; the queue fills
	// behind it.
	var err error
	for i := 0; i <= maxQueued+1 && err == nil; i++ {
		err = w.WriteLine([]byte("x"))
	}
	assert.ErrorIs(t, err, errWireFull)
	_ = r.Close()
}

func TestABrokenWireReportsTheWriteError(t *testing.T) {
	t.Parallel()
	r, wc := io.Pipe()
	_ = r.CloseWithError(io.ErrClosedPipe)
	w := newQueuedWire(wc)
	require.NoError(t, w.WriteLine([]byte("lost")), "queued before the writer finds the pipe broken")
	w.mu.Lock()
	for w.err == nil {
		w.cond.Wait()
	}
	w.mu.Unlock()
	assert.ErrorIs(t, w.WriteLine([]byte("next")), io.ErrClosedPipe)
}
