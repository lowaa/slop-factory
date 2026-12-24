package rpcdriver

import (
	"io"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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

func TestAWireWithNoNotesIgnoresFatalAndDone(t *testing.T) {
	t.Parallel()
	var nilWire *Wire
	assert.Nil(t, nilWire.Done())
	nilWire.FatalStep(func() error { t.Fatal("nil wire must ignore its step"); return nil })
	w := NewWire(io.Discard)
	assert.Nil(t, w.Done(), "an immediate wire writes at once, so it has no stop to wait on")
	w.FatalStep(func() error { t.Fatal("no observer must ignore its step"); return nil })
	(&Wire{}).FatalStep(func() error { t.Fatal("no observer must ignore its step"); return nil })
	(&Wire{notes: &Observer{}}).FatalStep(nil)
	(&Wire{notes: &Observer{}}).FatalStep(func() error { t.Fatal("no observer hook must ignore its step"); return nil })
}
