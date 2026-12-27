// Package testfifo shares a FIFO between a test and a process it runs, so
// that neither side can be left asleep in open(2).
//
// On macOS a blocking open of a FIFO sleeps until the other end is open,
// and looks again when it wakes: a peer that opened, wrote and closed in
// between is missed, and the open sleeps on for good. Linux counts the opens
// and can't miss one. So the side that doesn't wait keeps its end open until
// the side that does is done with it: Hold for a test that reads or writes
// lines without ever waiting itself, Send for one that waits for its reader.
package testfifo

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// pollEvery is how often AwaitReader and Unread look again: no event tells
// of a reader's coming or going.
const pollEvery = 5 * time.Millisecond

// ErrOpen is a FIFO this side has opened before: its end is opened once,
// as that first end is what a peer asleep in its open counts on.
var ErrOpen = errors.New("testfifo: the FIFO was opened already")

// errBroken is a FIFO whose read was given up mid-line: what is left of
// the line is the abandoned read's.
var errBroken = errors.New("testfifo: an earlier read was given up")

// FIFO is a named pipe, and this side's end of it once opened.
type FIFO struct {
	path string

	mu     sync.Mutex
	opened bool
	end    *os.File
	lines  *bufio.Reader
	broken bool
}

// Make makes a FIFO at path.
func Make(path string) (*FIFO, error) {
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		return nil, fmt.Errorf("testfifo: %w", err)
	}
	return &FIFO{path: path}, nil
}

// Held is a FIFO made at path and held for the test's life (Hold).
func Held(t testing.TB, path string) *FIFO {
	t.Helper()
	f, err := Make(path)
	require.NoError(t, err)
	require.NoError(t, f.Hold())
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// Path is where the FIFO is.
func (f *FIFO) Path() string { return f.path }

// Hold opens the FIFO both ways, which on Linux and macOS never waits, and
// keeps it open until Close. A peer's open then returns at once whichever
// way it opens, and a writer that comes and goes leaves its lines behind
// for ReadLine. Only one side may read a held FIFO: ReadLine on a FIFO a
// peer reads would take its lines.
func (f *FIFO) Hold() error {
	if err := f.claim(); err != nil {
		return err
	}
	end, err := os.OpenFile(f.path, os.O_RDWR, 0) // #nosec G304 -- the caller's own FIFO
	if err != nil {
		return fmt.Errorf("testfifo: %w", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.end, f.lines = end, bufio.NewReader(end)
	return nil
}

// ReadLine is the next line a peer wrote to a held FIFO, without its
// newline. A peer that never writes one holds it until ctx ends, which
// leaves the FIFO with no more lines to give: on macOS a FIFO's read can't
// be cut short.
func (f *FIFO) ReadLine(ctx context.Context) (string, error) {
	f.mu.Lock()
	if f.broken {
		f.mu.Unlock()
		return "", errBroken
	}
	lines := f.lines
	f.mu.Unlock()
	if lines == nil {
		return "", errors.New("testfifo: ReadLine on a FIFO not held")
	}
	type read struct {
		line string
		err  error
	}
	got := make(chan read, 1)
	go func() {
		line, err := lines.ReadString('\n')
		got <- read{strings.TrimSuffix(line, "\n"), err}
	}()
	select {
	case r := <-got:
		return r.line, r.err
	case <-ctx.Done():
		f.mu.Lock()
		f.broken = true
		f.mu.Unlock()
		return "", fmt.Errorf("testfifo: reading %s: %w", f.path, ctx.Err())
	}
}

// WriteLine writes line to a held FIFO, for its peer to read.
func (f *FIFO) WriteLine(line string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.end == nil {
		return errors.New("testfifo: WriteLine on a FIFO not held")
	}
	_, err := f.end.WriteString(line + "\n")
	return err
}

// Send waits until a reader has the FIFO open or is asleep opening it, so
// its return says the reader has got that far. It writes line, and keeps
// the FIFO open until Close, so a reader still asleep in its open finds it
// there when it wakes: read one line, not to the end.
func (f *FIFO) Send(ctx context.Context, line string) error {
	if err := f.claim(); err != nil {
		return err
	}
	w, err := AwaitReader(ctx, f.path)
	if err != nil {
		return err
	}
	return f.write(w, line)
}

// AwaitReader opens the FIFO at path to write once a reader has it open, or
// is asleep opening it. The caller closes it, once the reader is done.
//
// It looks again and again rather than sleep in a blocking open: a signal
// (the Go runtime sends itself many) can interrupt that one, and Go then
// opens again. A reader that came just before has seen a writer and lost
// it: it reads end of file and leaves, and the second open waits for good.
func AwaitReader(ctx context.Context, path string) (*os.File, error) {
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	for {
		w, err := openIfRead(path)
		if err == nil {
			// Only the open mustn't wait. Go's poller doesn't take a FIFO on
			// macOS, where a write to a full one would fail with EAGAIN.
			// Clearing the flag of a file just opened doesn't fail.
			_ = syscall.SetNonblock(int(w.Fd()), false)
			return w, nil
		}
		if !errors.Is(err, syscall.ENXIO) {
			return nil, err
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return nil, fmt.Errorf("testfifo: nothing read %s: %w", path, ctx.Err())
		}
	}
}

// openIfRead opens the FIFO at path to write if it has a reader, one asleep
// in its open included, and fails with ENXIO if not. It never waits.
func openIfRead(path string) (*os.File, error) {
	w, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0) // #nosec G304 -- the caller's own FIFO
	if err != nil {
		return nil, fmt.Errorf("testfifo: %w", err)
	}
	return w, nil
}

// Offer is Send to a reader that is already there, if there is one: it
// doesn't wait. It reports whether there was.
func (f *FIFO) Offer(line string) (bool, error) {
	if err := f.claim(); err != nil {
		return false, err
	}
	w, err := openIfRead(f.path)
	if errors.Is(err, syscall.ENXIO) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, f.write(w, line)
}

// claim makes this the FIFO's one open.
func (f *FIFO) claim() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.opened {
		return ErrOpen
	}
	f.opened = true
	return nil
}

func (f *FIFO) write(w *os.File, line string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.end = w
	if _, err := w.WriteString(line + "\n"); err != nil {
		return fmt.Errorf("testfifo: writing %s: %w", f.path, err)
	}
	return nil
}

// Unread waits until no reader has the FIFO open, after Send or Offer: the
// point at which Close can no longer be missed by one. With nothing of this
// side's open, there is nothing to miss.
func (f *FIFO) Unread(ctx context.Context) error {
	f.mu.Lock()
	open := f.end != nil
	f.mu.Unlock()
	if !open {
		return nil
	}
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	for {
		w, err := openIfRead(f.path)
		if errors.Is(err, syscall.ENXIO) {
			return nil
		}
		if err != nil {
			return err
		}
		_ = w.Close()
		select {
		case <-tick.C:
		case <-ctx.Done():
			return fmt.Errorf("testfifo: %s is still read: %w", f.path, ctx.Err())
		}
	}
}

// Close closes this side's end, if it was opened.
func (f *FIFO) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.end == nil {
		return nil
	}
	err := f.end.Close()
	f.end, f.lines = nil, nil
	return err
}
