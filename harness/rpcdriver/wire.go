package rpcdriver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/lowaa/slop-factory/harness"
)

// maxQueued bounds the lines waiting for the harness to read its stdin. A
// harness that leaves this many unread has stopped reading: a write past it
// fails rather than grow without end.
const maxQueued = 1024

var (
	errWireClosed = errors.New("rpcdriver: the harness's input is closed")
	errWireFull   = errors.New("rpcdriver: the harness isn't reading its input")
)

// notes are what a codec observes about the protocol and the messages it
// was given, for the conversation to act on.
type notes interface {
	version(v string)
	unknown(kind string)
	hold(msg *harness.Message)
	retry()
	emit(evs []harness.Event)
	emitStep(action func() []harness.Event)
}

// Wire is the codec's handle on the process: writes are serialised, so a
// steer and a protocol reply can't interleave mid-line. A conversation's
// Wire queues each line for a writer goroutine of its own, so a write never
// waits on the harness reading: codecs write under their own locks, which
// Decode also takes, and a write blocked on a full stdin there would stop
// stdout being read, and a harness blocked writing stdout never reads
// stdin again.
type Wire struct {
	mu   sync.Mutex
	cond *sync.Cond
	w    io.Writer
	// c is closed once the queue is written, for a queued Wire; nil for
	// NewWire's, which writes in WriteLine.
	c      io.Closer
	queue  [][]byte
	closed bool
	err    error
	// queued counts the lines taken, and written those written to the
	// pipe whole. carrying are the messages lines carry (WriteMessage),
	// each with its line's count, until that line is written.
	queued, written uint64
	carrying        []carried
	// progress is closed and replaced whenever a line is written or the
	// Wire stops writing, for await.
	progress chan struct{}
	// notes is the conversation's; nil for NewWire's.
	notes notes
	// detached stops the writer without closing stdin: the session is let
	// go of, and its input is the next daemon's (detach).
	detached bool
	// stopped is closed once the writer has returned.
	stopped chan struct{}
}

// HarnessVersion reports the harness's version, as its handshake or first
// record gives it, to be checked against the tested range. Nil-safe, as
// codec tests may pass no Wire.
func (w *Wire) HarnessVersion(v string) {
	if w != nil && w.notes != nil {
		w.notes.version(v)
	}
}

// Unknown reports a line of a kind the codec has never heard of: as a sign
// that the protocol changed, it is counted with the undecodable ones.
func (w *Wire) Unknown(kind string) {
	if w != nil && w.notes != nil {
		w.notes.unknown(kind)
	}
}

// Hold reports a message Send took that the harness can't take yet: it is
// busy, or the turn the message would steer is ending or not yet named.
// The conversation keeps it, and sends it again through Codec.Send when
// the harness can take it: on Retry, at the turn's end, or ahead of the
// next Send. Until then it is Undelivered. A codec calls it from Send, or
// from Decode once the harness refuses a message it was sent.
func (w *Wire) Hold(msg *harness.Message) {
	if w != nil && w.notes != nil && !msg.MidTurnOnly {
		w.notes.hold(msg)
	}
}

// Retry reports that the harness can take the messages held now (a
// compaction ended, a turn was named): the conversation sends them again
// once the line being decoded is applied, opening a turn if none runs.
func (w *Wire) Retry() {
	if w != nil && w.notes != nil {
		w.notes.retry()
	}
}

// Emit hands the conversation events a codec makes on its own, between
// lines: a prompt's answer timed out with no record from the harness to
// decode. It is applied as a step of its own, in order with the lines.
func (w *Wire) Emit(evs ...harness.Event) {
	if w != nil && w.notes != nil && len(evs) > 0 {
		w.notes.emit(evs)
	}
}

// EmitStep hands the conversation action to run in the same step as the
// events it returns: action runs under the conversation's permission lock
// with the session's state, so a codec's state change (a timed-out prompt
// deleted from its pending map) cannot be separated from its events, and it
// is not run at all once the session is detached, ending or failed (the
// handoff snapshots the state as it was, and the adopter carries it).
func (w *Wire) EmitStep(action func() []harness.Event) {
	if w != nil && w.notes != nil && action != nil {
		w.notes.emitStep(action)
	}
}

// NewWire wraps w, writing in WriteLine itself. Codec tests use it to
// capture what a codec writes.
func NewWire(w io.Writer) *Wire { return &Wire{w: w} }

// Done is closed once a queued Wire has stopped writing (closed, aborted or
// detached); nil for NewWire's, whose writes are immediate.
func (w *Wire) Done() <-chan struct{} {
	if w == nil {
		return nil
	}
	return w.stopped
}

// Observer hears what a codec reports, for a codec test to check. A nil
// func ignores its report.
type Observer struct {
	Version, Unknown func(string)
	Hold             func(*harness.Message)
	Retry            func()
	Emit             func([]harness.Event)
	EmitStep         func(func() []harness.Event)
}

func (o *Observer) version(v string) {
	if o.Version != nil {
		o.Version(v)
	}
}

func (o *Observer) unknown(kind string) {
	if o.Unknown != nil {
		o.Unknown(kind)
	}
}

func (o *Observer) hold(msg *harness.Message) {
	if o.Hold != nil {
		o.Hold(msg)
	}
}

func (o *Observer) retry() {
	if o.Retry != nil {
		o.Retry()
	}
}

func (o *Observer) emit(evs []harness.Event) {
	if o.Emit != nil {
		o.Emit(evs)
	}
}

func (o *Observer) emitStep(action func() []harness.Event) {
	switch {
	case o.EmitStep != nil:
		o.EmitStep(action)
	case o.Emit != nil:
		if evs := action(); len(evs) > 0 {
			o.Emit(evs)
		}
	}
}

// Observe has w hand what a codec reports to o.
func (w *Wire) Observe(o *Observer) *Wire {
	w.notes = o
	return w
}

// newQueuedWire writes to wc from a goroutine of its own, until close or
// abort.
func newQueuedWire(wc io.WriteCloser) *Wire {
	w := &Wire{w: wc, c: wc, progress: make(chan struct{}), stopped: make(chan struct{})}
	w.cond = sync.NewCond(&w.mu)
	go w.write()
	return w
}

// carried is a message a line carries, and that line's count.
type carried struct {
	msg *harness.Message
	n   uint64
}

// WriteLine queues b and a newline as one message, or for NewWire's,
// writes it.
func (w *Wire) WriteLine(b []byte) error { return w.WriteMessage(b, nil) }

// WriteMessage is WriteLine for a line carrying msg, a message Send took:
// until the line is written whole, msg is Undelivered. It is recorded with
// the line, in one step, so no exit can fall between them.
func (w *Wire) WriteMessage(b []byte, msg *harness.Message) error {
	// A copy, as the queue keeps the line past the call. append sizes it, so
	// no length arithmetic can overflow.
	line := append(append([]byte(nil), b...), '\n')
	w.mu.Lock()
	defer w.mu.Unlock()
	switch {
	case w.c == nil:
		if _, err := w.w.Write(line); err != nil {
			return fmt.Errorf("rpcdriver: writing to the harness: %w", err)
		}
		w.queued++
		w.written++
		return nil
	case w.err != nil:
		return w.err
	case w.closed:
		return errWireClosed
	case len(w.queue) >= maxQueued:
		return errWireFull
	}
	w.queue = append(w.queue, line)
	w.queued++
	if msg != nil {
		w.carrying = append(w.carrying, carried{msg: msg, n: w.queued})
	}
	w.cond.Signal()
	return nil
}

// WriteJSON writes v as one JSON line carrying msg (nil for none): until it
// is written, msg is Undelivered (WriteMessage). Every codec speaks JSON
// lines, so this is their one way to write.
func WriteJSON(w *Wire, v any, msg *harness.Message) error {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("rpcdriver: encoding a line: %w", err)
	}
	return w.WriteMessage(b, msg)
}

// progressed wakes await; w.mu is held.
func (w *Wire) progressed() {
	close(w.progress)
	w.progress = make(chan struct{})
}

// mark is how many lines have been queued so far.
func (w *Wire) mark() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.queued
}

// await returns once the lines queued up to mark are written, the Wire
// has stopped writing (what it dropped is unwritten), or ctx ends. It
// holds no lock while it waits.
func (w *Wire) await(ctx context.Context, mark uint64) {
	for {
		w.mu.Lock()
		if w.c == nil || w.written >= mark || w.err != nil || (w.closed && len(w.queue) == 0) {
			w.mu.Unlock()
			return
		}
		progress := w.progress
		w.mu.Unlock()
		select {
		case <-progress:
		case <-ctx.Done():
			return
		}
	}
}

// unwritten are the messages whose lines aren't yet written whole.
func (w *Wire) unwritten() []*harness.Message {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]*harness.Message, 0, len(w.carrying))
	for _, c := range w.carrying {
		out = append(out, c.msg)
	}
	return out
}

func (w *Wire) write() {
	defer close(w.stopped)
	for {
		w.mu.Lock()
		for len(w.queue) == 0 && !w.closed {
			w.cond.Wait()
		}
		if len(w.queue) == 0 {
			detached := w.detached
			w.mu.Unlock()
			if !detached {
				_ = w.c.Close()
			}
			return
		}
		line := w.queue[0]
		w.queue = w.queue[1:]
		w.mu.Unlock()
		if _, err := w.w.Write(line); err != nil {
			w.mu.Lock()
			w.err = fmt.Errorf("rpcdriver: writing to the harness: %w", err)
			w.queue, w.closed = nil, true
			w.cond.Broadcast()
			w.progressed()
			w.mu.Unlock()
			_ = w.c.Close()
			return
		}
		w.mu.Lock()
		w.written++
		w.progressed()
		// Lines are written in order, so the written ones lead.
		for len(w.carrying) > 0 && w.carrying[0].n <= w.written {
			w.carrying = w.carrying[1:]
		}
		w.mu.Unlock()
	}
}

// close closes stdin once what is queued has been written: how a graceful
// Stop ends the session.
func (w *Wire) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	w.cond.Signal()
}

// abort drops what is queued and closes stdin now, ending a write blocked
// on it: once the harness has exited nothing will read it, and a child it
// left holding the pipe might never.
func (w *Wire) abort() {
	w.mu.Lock()
	w.queue, w.closed = nil, true
	w.cond.Signal()
	w.progressed()
	w.mu.Unlock()
	_ = w.c.Close()
}

// detach stops writing once every line queued is written, leaving stdin
// open for the session's next owner, and reports whether it did: not if
// ctx ends first, or the Wire has stopped writing already.
func (w *Wire) detach(ctx context.Context) bool {
	w.await(ctx, w.mark())
	w.mu.Lock()
	if w.c == nil || w.err != nil || w.closed || w.written < w.queued {
		w.mu.Unlock()
		return false
	}
	w.closed, w.detached = true, true
	w.cond.Signal()
	w.mu.Unlock()
	// Gone before the session is let go of, so nothing of this daemon's
	// touches stdin after.
	<-w.stopped
	return true
}
