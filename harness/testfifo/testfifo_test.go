package testfifo_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/testfifo"
	"github.com/lowaa/slop-factory/harness/testwait"
)

func path(t *testing.T) string { return filepath.Join(t.TempDir(), "f") }

// sh runs script with the FIFO as $0 and returns its output.
func sh(ctx context.Context, t *testing.T, script, fifo string) string {
	t.Helper()
	out, err := exec.CommandContext(ctx, "sh", "-c", script, fifo).Output() // #nosec G204 -- the test's own script
	require.NoError(t, err)
	return string(out)
}

// Writers that come and go leave their lines behind in a held FIFO, in
// order, and the holder reads them one at a time.
func TestAHeldFIFOKeepsWhatWritersThatHaveGoneWrote(t *testing.T) {
	t.Parallel()
	f := testfifo.Held(t, path(t))
	ctx := testwait.Context(t, "the writers and the reads")
	sh(ctx, t, `echo one > "$0"; printf 'two\nthree\n' > "$0"`, f.Path())
	for _, want := range []string{"one", "two", "three"} {
		got, err := f.ReadLine(ctx)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
}

// A reader's open of a held FIFO returns at once, and it reads what the
// holder writes.
func TestAReaderOfAHeldFIFOGetsWhatIsWritten(t *testing.T) {
	t.Parallel()
	f := testfifo.Held(t, path(t))
	ctx := testwait.Context(t, "the reader")
	require.NoError(t, f.WriteLine("go"))
	assert.Equal(t, "go\n", sh(ctx, t, `read -r l < "$0"; echo "$l"`, f.Path()))
}

func TestAReadGivenUpLeavesNoMoreLines(t *testing.T) {
	t.Parallel()
	f := testfifo.Held(t, path(t))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := f.ReadLine(ctx)
	require.ErrorIs(t, err, context.Canceled)
	// Its read is still waiting: the line is that one's.
	require.NoError(t, f.WriteLine("late"))
	_, err = f.ReadLine(t.Context())
	assert.ErrorContains(t, err, "given up")
}

func TestOnlyAHeldFIFOReadsAndWritesLines(t *testing.T) {
	t.Parallel()
	f, err := testfifo.Make(path(t))
	require.NoError(t, err)
	_, err = f.ReadLine(t.Context())
	assert.ErrorContains(t, err, "not held")
	assert.ErrorContains(t, f.WriteLine("x"), "not held")
	assert.NoError(t, f.Close(), "nothing to close")
}

func TestMakeFailsWhereThereIsAFileAlready(t *testing.T) {
	t.Parallel()
	p := path(t)
	require.NoError(t, os.WriteFile(p, nil, 0o600))
	_, err := testfifo.Make(p)
	assert.ErrorIs(t, err, os.ErrExist)
}

// Send's line reaches a reader that reads one line, and the FIFO is
// unread once that reader has gone.
func TestSendReachesAReaderOfOneLine(t *testing.T) {
	t.Parallel()
	f, err := testfifo.Make(path(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	ctx := testwait.Context(t, "the reader and the send")
	head := startHead(ctx, t, f)
	sent := make(chan error, 1)
	go func() { sent <- f.Send(ctx, "released") }()
	// A head that left before the send found it is why the send would hang,
	// so it is looked at first.
	<-head.done
	require.NoError(t, head.err, "head gave %q", head.out)
	require.Equal(t, "released\n", head.out)
	require.NoError(t, <-sent)
	require.NoError(t, f.Unread(ctx))
	require.NoError(t, f.Close())
}

// head is a "head -n 1" of a FIFO: what it gave and how it ended, once done
// is closed.
type head struct {
	done chan struct{}
	out  string
	err  error
}

func startHead(ctx context.Context, t *testing.T, f *testfifo.FIFO) *head {
	t.Helper()
	h := &head{done: make(chan struct{})}
	cmd := exec.CommandContext(ctx, "head", "-n", "1", f.Path()) // #nosec G204 -- the test's own FIFO
	go func() {
		defer close(h.done)
		b, err := cmd.CombinedOutput()
		h.out, h.err = string(b), err
	}()
	return h
}

// A line longer than the FIFO holds waits for the reader to take it.
func TestSendWritesALineLongerThanTheFIFOHolds(t *testing.T) {
	t.Parallel()
	f, err := testfifo.Make(path(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	ctx := testwait.Context(t, "the reader and the send")
	long := strings.Repeat("x", 1<<20)
	head := startHead(ctx, t, f)
	require.NoError(t, f.Send(ctx, long))
	<-head.done
	require.NoError(t, head.err)
	assert.Equal(t, len(long)+1, len(head.out))
}

func TestSendGivesUpWhenNothingReads(t *testing.T) {
	t.Parallel()
	f, err := testfifo.Make(path(t))
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	assert.ErrorContains(t, f.Send(ctx, "x"), "nothing read")
	assert.NoError(t, f.Close(), "a send given up holds nothing")
}

func TestSendToAFIFOThereIsNotFails(t *testing.T) {
	t.Parallel()
	f, err := testfifo.Make(path(t))
	require.NoError(t, err)
	require.NoError(t, os.Remove(f.Path()))
	assert.ErrorIs(t, f.Send(t.Context(), "x"), os.ErrNotExist)
}

// A FIFO opened once is not opened again: its first end is what a reader
// asleep in its open counts on.
func TestAFIFOIsOpenedOnce(t *testing.T) {
	t.Parallel()
	f, err := testfifo.Make(path(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	r := reader(t, f)
	ok, err := f.Offer("one")
	require.NoError(t, err)
	require.True(t, ok)
	assert.ErrorIs(t, f.Send(t.Context(), "two"), testfifo.ErrOpen)
	_, err = f.Offer("two")
	assert.ErrorIs(t, err, testfifo.ErrOpen)
	assert.ErrorIs(t, f.Hold(), testfifo.ErrOpen)
	require.NoError(t, f.Close())
	_, err = f.Offer("two")
	assert.ErrorIs(t, err, testfifo.ErrOpen, "nor once closed")
	assert.Equal(t, "one\n", readAll(t, r))
}

// An offer no reader took leaves nothing to wait for, whoever opens the
// FIFO next.
func TestOfferWithNoReaderWritesNothing(t *testing.T) {
	t.Parallel()
	f, err := testfifo.Make(path(t))
	require.NoError(t, err)
	ok, err := f.Offer("x")
	require.NoError(t, err)
	assert.False(t, ok)
	reader(t, f)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	assert.NoError(t, f.Unread(ctx))
}

func TestOfferToAFIFOThereIsNotFails(t *testing.T) {
	t.Parallel()
	f, err := testfifo.Make(path(t))
	require.NoError(t, err)
	require.NoError(t, os.Remove(f.Path()))
	_, err = f.Offer("x")
	assert.ErrorIs(t, err, os.ErrNotExist)
}

// Unread waits for a reader that is still there, until its context ends.
func TestUnreadWaitsForTheReader(t *testing.T) {
	t.Parallel()
	f, err := testfifo.Make(path(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	r := reader(t, f)
	ok, err := f.Offer("cleanup")
	require.NoError(t, err)
	require.True(t, ok)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	assert.ErrorContains(t, f.Unread(ctx), "still read")
	assert.Equal(t, "cleanup\n", readAll(t, r))
	require.NoError(t, r.Close())
	assert.NoError(t, f.Unread(testwait.Context(t, "the reader's going")))
}

// reader is a reader of the test's own, open without waiting.
func reader(t *testing.T, f *testfifo.FIFO) *os.File {
	t.Helper()
	r, err := os.OpenFile(f.Path(), os.O_RDONLY|syscall.O_NONBLOCK, 0) // #nosec G304 -- the test's own FIFO
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	return r
}

// readAll is what is in r now.
func readAll(t *testing.T, r *os.File) string {
	t.Helper()
	b := make([]byte, 64)
	n, err := r.Read(b)
	require.NoError(t, err)
	return string(b[:n])
}

func TestHoldingAFIFOThereIsNotFails(t *testing.T) {
	t.Parallel()
	f, err := testfifo.Make(path(t))
	require.NoError(t, err)
	require.NoError(t, os.Remove(f.Path()))
	assert.ErrorIs(t, f.Hold(), os.ErrNotExist)
}

// Unread goes on looking while the reader stays, and returns once it has
// gone.
func TestUnreadReturnsOnceTheReaderHasGone(t *testing.T) {
	t.Parallel()
	f, err := testfifo.Make(path(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	r := reader(t, f)
	ok, err := f.Offer("cleanup")
	require.NoError(t, err)
	require.True(t, ok)
	unread := make(chan error, 1)
	go func() { unread <- f.Unread(testwait.Context(t, "the reader's going")) }()
	assert.Equal(t, "cleanup\n", readAll(t, r))
	require.NoError(t, r.Close())
	assert.NoError(t, <-unread)
}

func TestUnreadOfAFIFOThatWentFails(t *testing.T) {
	t.Parallel()
	f, err := testfifo.Make(path(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	reader(t, f)
	ok, err := f.Offer("x")
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, os.Remove(f.Path()))
	assert.ErrorIs(t, f.Unread(t.Context()), os.ErrNotExist)
}
