package rpchost

import (
	"bytes"
	"errors"
	"io"
	"os"
	"sync"
	"time"
)

// defaultSegmentSize is how large a stdout segment grows before the next
// line starts a new one. The daemon deletes each segment it has read past,
// so this, not the session's length, bounds the disk a session holds: one
// segment, plus the line that straddles its limit.
const defaultSegmentSize = 8 << 20

// segWriter is the wrapper's side: it appends the harness's stdout to the
// current segment and, once that has reached its size, starts the next at
// the next line boundary. A segment is complete once the next exists:
// the reader relies on that.
type segWriter struct {
	l    layout
	max  int64
	f    *os.File
	off  int64 // the current segment's first byte
	size int64
}

func newSegWriter(l layout, max int64) (*segWriter, error) {
	w := &segWriter{l: l, max: max}
	return w, w.open()
}

func (w *segWriter) open() error {
	f, err := os.OpenFile(w.l.path(segment(w.off)), os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	w.f, w.size = f, 0
	return nil
}

// Write implements io.Writer.
func (w *segWriter) Write(b []byte) (int, error) {
	n := 0
	for len(b) > 0 {
		chunk, cut := b, false
		// The line that reaches the limit ends the segment.
		from := max(w.max-w.size-1, 0)
		if from < int64(len(b)) {
			if i := bytes.IndexByte(b[from:], '\n'); i >= 0 {
				chunk, cut = b[:from+int64(i)+1], true
			}
		}
		m, err := w.f.Write(chunk)
		n += m
		w.size += int64(m)
		if err != nil {
			return n, err
		}
		b = b[m:]
		if cut {
			if err := w.rotate(); err != nil {
				return n, err
			}
		}
	}
	return n, nil
}

func (w *segWriter) rotate() error {
	if err := w.f.Close(); err != nil {
		return err
	}
	w.off += w.size
	return w.open()
}

// Close implements io.Closer.
func (w *segWriter) Close() error { return w.f.Close() }

// Tail polling: right after data, the next read is soon; idle, it backs
// off to the slowest. A turn's events come in bursts, so the first of a
// burst waits at most tailPollMax, and the rest hardly at all.
const (
	tailPollMin = 2 * time.Millisecond
	tailPollMax = 50 * time.Millisecond
)

// errTailClosed is a read of a closed tail.
var errTailClosed = errors.New("rpchost: the output was closed")

// tail is the daemon's side: one stream over the segments from an offset,
// which waits at the end for more until final says the wrapper has written
// its last, and then returns io.EOF.
type tail struct {
	l     layout
	final func() bool
	poll  time.Duration

	// mu guards opened, which Consumed trims from another goroutine, and
	// f, which Close closes.
	mu     sync.Mutex
	f      *os.File
	opened []int64 // the segments read from, oldest first
	pos    int64   // the stream offset of the next byte; the reader's own
	closed chan struct{}
	once   sync.Once
}

// newTail reads l's stream from off, which must be in a segment there is
// (or 0, before the first is made).
func newTail(l layout, off int64, final func() bool, poll time.Duration) *tail {
	if poll <= 0 {
		poll = tailPollMax
	}
	return &tail{l: l, final: final, poll: poll, pos: off, closed: make(chan struct{})}
}

// Read implements io.Reader.
func (t *tail) Read(p []byte) (int, error) {
	wait := tailPollMin
	for {
		// Read before the last look: the wrapper writes all of its output
		// before saying it is done, so an end of data seen after final
		// said so is the stream's end.
		done := t.final()
		f, err := t.current()
		if err != nil {
			return 0, err
		}
		if f != nil {
			n, err := f.Read(p)
			if n > 0 {
				t.pos += int64(n)
				return n, nil
			}
			switch {
			case errors.Is(err, os.ErrClosed):
				return 0, errTailClosed
			case err != nil && !errors.Is(err, io.EOF):
				return 0, err
			}
			// The segment's end: the next, if there is one, starts here.
			if t.l.exists(segment(t.pos)) {
				t.mu.Lock()
				_ = t.f.Close()
				t.f = nil
				t.mu.Unlock()
				continue
			}
		}
		if done {
			return 0, io.EOF
		}
		select {
		case <-t.closed:
			return 0, errTailClosed
		case <-time.After(wait):
		}
		wait = min(wait*2, t.poll)
	}
}

// current is the open segment, opening the one holding pos if none is;
// nil while it doesn't exist yet.
func (t *tail) current() (*os.File, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	select {
	case <-t.closed:
		return nil, errTailClosed
	default:
	}
	if t.f != nil {
		return t.f, nil
	}
	start, err := t.segmentOf(t.pos)
	if err != nil || start < 0 {
		return nil, err
	}
	f, err := os.Open(t.l.path(segment(start)))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err := f.Seek(t.pos-start, io.SeekStart); err != nil {
		_ = f.Close()
		return nil, err
	}
	t.f = f
	if len(t.opened) == 0 {
		// Reading from start on: what came before was read by an earlier
		// tail, and is never wanted again.
		t.removeBefore(start)
	}
	if n := len(t.opened); n == 0 || t.opened[n-1] != start {
		t.opened = append(t.opened, start)
	}
	return f, nil
}

// segmentOf is the start of the segment holding off: the last that starts
// at or before it; -1 while there is none.
func (t *tail) segmentOf(off int64) (int64, error) {
	offs, err := t.l.segments()
	if err != nil {
		return -1, err
	}
	start := int64(-1)
	for _, o := range offs {
		if o <= off {
			start = o
		}
	}
	return start, nil
}

// removeBefore removes the segments that start before start. mu is held.
func (t *tail) removeBefore(start int64) {
	offs, _ := t.l.segments()
	for _, o := range offs {
		if o < start {
			_ = os.Remove(t.l.path(segment(o)))
		}
	}
}

// Consumed says the stream up to off has been dealt with: the segments
// wholly before it are deleted, as no reader will want them again.
func (t *tail) Consumed(off int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for len(t.opened) > 1 && t.opened[1] <= off {
		_ = os.Remove(t.l.path(segment(t.opened[0])))
		t.opened = t.opened[1:]
	}
}

// Close implements io.Closer: a Read waiting for data returns.
func (t *tail) Close() error {
	t.once.Do(func() { close(t.closed) })
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.f != nil {
		err := t.f.Close()
		t.f = nil
		return err
	}
	return nil
}
