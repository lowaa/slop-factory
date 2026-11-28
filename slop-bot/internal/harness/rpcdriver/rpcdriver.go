// Package rpcdriver is the shared kit behind every programmatic harness
// driver (claude-code/stream-json, codex/app-server, pi/rpc): it runs the
// process through agentproc, reads its stdout as newline-delimited messages,
// and maps the harness's own protocol, through a per-harness Codec, onto
// harness.Conversation.
//
// The kit owns the Conversation contract, so a codec needn't: it brackets
// the turns a codec reports, queues the events and the writes so nothing
// waits on the consumer or on the harness reading, refuses Send and
// Interrupt once a Stop has begun, and checks the protocol for drift.
package rpcdriver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"syscall"
	"time"

	"github.com/lowaa/slop-factory/go-clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/agentproc"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/driverkit"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/versions"
)

// maxLine bounds one protocol message. Harnesses put whole tool outputs in a
// line, so the default 64KiB scanner buffer is far too small.
const maxLine = 32 << 20

// oversizedPrefix is how much of an oversized line is kept for the codec
// (Oversizer): enough for a record's type and the small fields JSON
// encoders put before a long one.
const oversizedPrefix = 64 << 10

// maxQueued bounds the lines waiting for the harness to read its stdin. A
// harness that leaves this many unread has stopped reading: a write past it
// fails rather than grow without end.
const maxQueued = 1024

var (
	errWireClosed = errors.New("rpcdriver: the harness's input is closed")
	errWireFull   = errors.New("rpcdriver: the harness isn't reading its input")
)

// driftWarnAt is how many unknown or undecodable lines a conversation sees
// before it warns that the protocol may have changed, and again at ten
// times as many: a renamed turn end would leave every turn running, and
// nothing else would say why.
const driftWarnAt = 20

// notes are what a codec observes about the protocol, for the conversation
// to judge.
type notes interface {
	version(v string)
	unknown(kind string)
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

// NewWire wraps w, writing in WriteLine itself. Codec tests use it to
// capture what a codec writes.
func NewWire(w io.Writer) *Wire { return &Wire{w: w} }

// observed is notes for a codec test: what a codec reported.
type observed struct{ onVersion, onUnknown func(string) }

func (o *observed) version(v string)    { o.onVersion(v) }
func (o *observed) unknown(kind string) { o.onUnknown(kind) }

// Observe has w hand what a codec reports to version and unknown, for a
// codec test to check.
func (w *Wire) Observe(version, unknown func(string)) *Wire {
	w.notes = &observed{onVersion: version, onUnknown: unknown}
	return w
}

// newQueuedWire writes to wc from a goroutine of its own, until close or
// abort.
func newQueuedWire(wc io.WriteCloser) *Wire {
	w := &Wire{w: wc, c: wc, progress: make(chan struct{})}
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
	for {
		w.mu.Lock()
		for len(w.queue) == 0 && !w.closed {
			w.cond.Wait()
		}
		if len(w.queue) == 0 {
			w.mu.Unlock()
			_ = w.c.Close()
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

// Codec is one harness's protocol.
type Codec interface {
	// Open runs the handshake, after the process starts and before anything
	// is sent. It returns the conversation's id. Lines the handshake waits
	// for arrive through Decode; Open may block on them via the next channel.
	Open(ctx context.Context, w *Wire, next func(context.Context) ([]byte, error)) (string, error)
	// Send encodes a user message. midTurn says a turn is running, for
	// protocols that steer differently from starting a turn.
	Send(ctx context.Context, w *Wire, msg *harness.Message, midTurn bool) error
	// Interrupt asks the harness to stop the running turn.
	Interrupt(ctx context.Context, w *Wire) error
	// Decode turns one stdout line into events. It may write replies (an
	// approval, a ping) through w, and report the harness's version and
	// lines it doesn't know (Wire.HarnessVersion, Wire.Unknown). It reports
	// the harness's turn starts and ends as they come: the kit drops a
	// start inside a turn and an end outside one. A line's events are
	// applied as one step, so an end and the next turn's start from one
	// line never show the session settled.
	Decode(line []byte, w *Wire) ([]harness.Event, error)
}

// Holder is a codec that holds messages Send took until the harness can
// take them (a turn to steer into, a busy harness), for the conversation's
// Undelivered.
type Holder interface {
	Undelivered() []*harness.Message
}

// Oversizer is a codec that can make something of a line too long to read
// whole: it is given the line's first bytes, which PrefixObject reads, so
// that a turn end carrying a huge result still ends the turn.
type Oversizer interface {
	Oversized(prefix []byte, w *Wire) ([]harness.Event, error)
}

// DecodeKnown decodes a JSON line into rec, and reports a record kind its
// codec has never heard of (Wire.Unknown): kind reads rec's once decoded.
func DecodeKnown(line []byte, w *Wire, rec any, kind func() string, known map[string]bool) error {
	if err := json.Unmarshal(line, rec); err != nil {
		return err
	}
	if k := kind(); !known[k] {
		w.Unknown(k)
	}
	return nil
}

// DecodePrefix is an Oversizer for a codec whose records are JSON objects:
// decode, the codec's Decode, gets the fields whole in prefix as a record
// of their own (PrefixObject), or nothing happens when there are none.
func DecodePrefix(prefix []byte, w *Wire, decode func([]byte, *Wire) ([]harness.Event, error)) ([]harness.Event, error) {
	b := PrefixObject(prefix)
	if b == nil {
		return nil, nil
	}
	return decode(b, w)
}

// PrefixObject is the JSON object of the top-level fields that are whole in
// prefix, the start of a longer line (those before the one it cuts), or nil
// when there are none.
func PrefixObject(prefix []byte) []byte {
	fields := prefixFields(prefix)
	if len(fields) == 0 {
		return nil
	}
	b, err := json.Marshal(fields)
	if err != nil {
		return nil
	}
	return b
}

func prefixFields(prefix []byte) map[string]json.RawMessage {
	dec := json.NewDecoder(bytes.NewReader(prefix))
	fields := map[string]json.RawMessage{}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return fields
	}
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok {
			break
		}
		var v json.RawMessage
		if dec.Decode(&v) != nil {
			break
		}
		fields[key] = v
	}
	return fields
}

// DefaultKillGrace is Options.KillGrace's default.
const DefaultKillGrace = 5 * time.Second

// Options configure one conversation.
type Options struct {
	Harness, Driver string
	Codec           Codec
	Spec            *harness.LaunchSpec
	Logger          *slog.Logger
	Clock           clock.Clock
	// KillGrace is how long a SIGTERM gets before SIGKILL; zero means
	// DefaultKillGrace.
	KillGrace time.Duration
	// Attach is the hand-over plan's TUI command, given the conversation id.
	Attach func(id string) *harness.LaunchSpec
	// Tested is the harness's tested range, which the version its codec
	// reports is checked against; the zero Range checks nothing.
	Tested versions.Range
	// MaxLine bounds one stdout line; zero is 32MiB.
	MaxLine int
}

// Conversation is a programmatic session.
type Conversation struct {
	opts   *Options
	proc   *agentproc.Process
	wire   *Wire
	id     string
	events *driverkit.Events

	mu sync.Mutex
	// inTurn is a turn running: one the harness announced, or one a Send
	// opened before the harness reports it.
	inTurn bool
	// announced says TurnStarted went out for the running turn.
	announced bool
	// settled is closed and replaced whenever a turn ends, so Stop can wait
	// for "not in a turn" without polling.
	settled chan struct{}
	// stopping is set once Stop has begun: Send and Interrupt are refused
	// from then on, so nothing reaches a session about to lose it.
	stopping bool
	// gone is set with Exited's queueing, in the same step: a consumer
	// that reads Exited and calls Send at once gets ErrExited, not a write
	// to a closed pipe (exited closes a moment later).
	gone bool
	// lines carries every stdout line, in order. Open reads the handshake
	// from it; dispatch reads the rest, so no line can fall between them.
	lines  chan stdoutLine
	exited chan struct{}

	// drift counts unknown and undecodable lines, and warnAt is the next
	// count to warn at; versioned says a version was checked.
	drift     int
	warnAt    int
	versioned bool
	// sendMu keeps a Send and the exit apart: a Send holds it shared from
	// its check to its codec's return, and the exit takes it whole to mark
	// the session gone. A message is then either recorded (the codec holds
	// it, or the Wire carries it) before Exited, or refused.
	sendMu sync.RWMutex
}

// Start launches the process and runs the codec's handshake.
func Start(ctx context.Context, opts *Options) (*Conversation, error) {
	proc, err := agentproc.Start(ctx, opts.Spec)
	if err != nil {
		return nil, err
	}
	c := &Conversation{
		opts:    opts,
		proc:    proc,
		wire:    newQueuedWire(proc.Stdin),
		events:  driverkit.NewEvents(opts.Logger),
		settled: make(chan struct{}),
		lines:   make(chan stdoutLine, 64),
		exited:  make(chan struct{}),
		warnAt:  driftWarnAt,
	}
	c.wire.notes = c
	close(c.settled) // not in a turn yet
	go c.read()
	id, err := opts.Codec.Open(ctx, c.wire, c.nextLine)
	if err != nil {
		proc.Kill()
		for range c.lines { // let read finish
		}
		c.wire.abort()
		c.events.Close()
		return nil, fmt.Errorf("rpcdriver: %s handshake: %w (stderr: %s)", opts.Harness, err, lastLine(proc.Stderr()))
	}
	c.mu.Lock()
	c.id = id
	c.mu.Unlock()
	c.deliver([]harness.Event{{Kind: harness.Ready}})
	go c.dispatch()
	return c, nil
}

// stdoutLine is one line of stdout, or, oversized, the start of one.
type stdoutLine struct {
	b         []byte
	oversized bool
}

func (c *Conversation) nextLine(ctx context.Context) ([]byte, error) {
	for {
		select {
		case line, ok := <-c.lines:
			if !ok {
				return nil, errors.New("the harness exited during the handshake")
			}
			if line.oversized {
				c.opts.Logger.Warn("rpcdriver: dropped an oversized line in the handshake", "harness", c.opts.Harness)
				continue
			}
			return line.b, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// read owns stdout, passing each line on, until EOF. A line over MaxLine is
// passed on as its first bytes, for the codec to make what it can of
// (Oversizer), and reading goes on: stopping would leave the harness
// running with nobody reading its turn end or its exit.
func (c *Conversation) read() {
	defer func() { _ = c.proc.Stdout.Close() }()
	r := bufio.NewReaderSize(c.proc.Stdout, 64<<10)
	limit := c.opts.MaxLine
	if limit <= 0 {
		limit = maxLine
	}
	for {
		line, err := readLine(r, limit, min(oversizedPrefix, limit))
		if errors.Is(err, errLineTooLong) {
			c.lines <- stdoutLine{b: line, oversized: true}
			continue
		}
		if len(line) > 0 {
			c.lines <- stdoutLine{b: line}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				c.opts.Logger.Warn("rpcdriver: reading the harness", "harness", c.opts.Harness, "err", err)
			}
			break
		}
	}
	close(c.lines)
}

var errLineTooLong = errors.New("rpcdriver: line too long")

// readLine returns the next line without its LF, split on LF only (a JSON
// string may hold U+2028, which some line readers split on). A line longer
// than max is consumed, its first keep bytes returned with errLineTooLong,
// so the next call starts at the following line. At the end it returns any
// last unterminated line with io.EOF.
func readLine(r *bufio.Reader, max, keep int) ([]byte, error) {
	var line []byte
	tooLong := false
	for {
		chunk, err := r.ReadSlice('\n')
		if !tooLong {
			line = append(line, chunk...)
			if len(line) > max+1 { // +1: the LF isn't part of the line
				tooLong, line = true, line[:min(keep, len(line))]
			}
		}
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case err != nil:
			if tooLong {
				return line, errLineTooLong
			}
			return line, err
		case tooLong:
			return line, errLineTooLong
		default:
			return line[:len(line)-1], nil
		}
	}
}

// dispatch decodes every line after the handshake, then reports the exit and
// closes Events.
func (c *Conversation) dispatch() {
	for line := range c.lines {
		if line.oversized {
			c.deliver(c.oversized(line.b))
			continue
		}
		evs, err := c.opts.Codec.Decode(line.b, c.wire)
		if err != nil {
			c.opts.Logger.Warn("rpcdriver: undecodable line", "harness", c.opts.Harness, "err", err)
			c.drifted("an undecodable line: " + err.Error())
			continue
		}
		c.deliver(evs)
	}
	c.wire.abort()
	code := c.proc.ExitCode()
	var exitErr error
	if code != 0 {
		exitErr = fmt.Errorf("%s exited with status %d: %s", c.opts.Harness, code, lastLine(c.proc.Stderr()))
	}
	// An exit ends any turn without a TurnEnded: Exited says it. No Send is
	// between its check and its codec's return (sendMu), so whatever one
	// took is recorded by now, for Undelivered.
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	c.mu.Lock()
	c.closeTurn()
	c.gone = true
	c.events.Push(harness.Event{Kind: harness.Exited, At: c.opts.Clock.Now(), ExitCode: code, Err: exitErr})
	c.mu.Unlock()
	c.events.Close()
	close(c.exited)
}

// deliver applies one line's events to the turn state and queues them for
// the consumer, as one step under mu. The kit owns the bracketing, whatever
// a codec reports: a TurnStarted inside a turn is dropped, a TurnEnded with
// no turn is dropped, and one for a turn a Send opened but the harness
// never announced gets its TurnStarted first. One step, so a line that
// ends a turn and starts the next never shows a Stop the session settled.
// It never waits for the consumer (driverkit.Events): Decode answers the
// harness's requests on this goroutine, and the exit it reports is what a
// Stop waits for.
func (c *Conversation) deliver(evs []harness.Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	was := c.inTurn
	out := make([]harness.Event, 0, len(evs)+1)
	for _, ev := range evs {
		if ev.At.IsZero() {
			ev.At = c.opts.Clock.Now()
		}
		switch ev.Kind {
		case harness.TurnStarted:
			if c.announced {
				continue
			}
			c.inTurn, c.announced = true, true
		case harness.TurnEnded:
			if !c.inTurn {
				continue
			}
			if !c.announced {
				out = append(out, harness.Event{Kind: harness.TurnStarted, At: ev.At})
			}
			c.inTurn, c.announced = false, false
		}
		out = append(out, ev)
	}
	switch {
	case was && !c.inTurn:
		close(c.settled)
	case !was && c.inTurn:
		c.settled = make(chan struct{})
	}
	c.events.Push(out...)
}

// oversized hands the start of a line too long to read whole to a codec
// that can use it.
func (c *Conversation) oversized(prefix []byte) []harness.Event {
	o, ok := c.opts.Codec.(Oversizer)
	if !ok {
		c.opts.Logger.Warn("rpcdriver: dropped an oversized line", "harness", c.opts.Harness)
		return nil
	}
	evs, err := o.Oversized(prefix, c.wire)
	if err != nil {
		c.opts.Logger.Warn("rpcdriver: an oversized line", "harness", c.opts.Harness, "err", err)
		return nil
	}
	return evs
}

func (c *Conversation) version(v string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.versioned {
		return
	}
	c.versioned = true
	tested := c.opts.Tested
	if tested == (versions.Range{}) || tested.Contains(v) {
		c.opts.Logger.Info("rpcdriver: harness version", "harness", c.opts.Harness, "version", v)
		return
	}
	text := fmt.Sprintf("%s %s is outside the tested range (%s): its protocol may have changed", c.opts.Harness, v, tested)
	c.opts.Logger.Warn("rpcdriver: "+text, "harness", c.opts.Harness)
	c.events.Push(harness.Event{Kind: harness.Warning, At: c.opts.Clock.Now(), Text: text})
}

func (c *Conversation) unknown(kind string) {
	c.opts.Logger.Debug("rpcdriver: an unknown line", "harness", c.opts.Harness, "kind", kind)
	c.drifted("a line of unknown kind " + kind)
}

// drifted counts one line the codec couldn't read, and warns at each
// threshold.
func (c *Conversation) drifted(last string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.drift++
	if c.drift < c.warnAt {
		return
	}
	c.warnAt *= 10
	text := fmt.Sprintf("%d lines from %s this session were unknown or undecodable, the last %s: its protocol may have changed",
		c.drift, c.opts.Harness, last)
	c.opts.Logger.Warn("rpcdriver: "+text, "harness", c.opts.Harness)
	c.events.Push(harness.Event{Kind: harness.Warning, At: c.opts.Clock.Now(), Text: text})
}

// openTurn marks a turn running before the harness reports it; mu is held.
func (c *Conversation) openTurn() {
	if !c.inTurn {
		c.settled = make(chan struct{})
	}
	c.inTurn = true
}

// closeTurn ends the running turn without reporting it; mu is held.
func (c *Conversation) closeTurn() {
	if c.inTurn {
		close(c.settled)
	}
	c.inTurn, c.announced = false, false
}

// Ref implements harness.Conversation.
func (c *Conversation) Ref() harness.ConversationRef {
	c.mu.Lock()
	defer c.mu.Unlock()
	return harness.ConversationRef{Harness: c.opts.Harness, Driver: c.opts.Driver, ID: c.id}
}

// Send implements harness.Conversation.
//
// A message sent while idle opens the turn here, before the harness reports
// it: otherwise a graceful Stop landing between the write and the harness's
// turn-start would see no turn, close stdin, and cut the turn off.
//
// The check against a Stop and the opening of the turn are one step under
// mu, which Stop takes to begin: either the turn is open when Stop looks,
// and Stop waits for it, or Stop has begun and the message is refused.
//
// It returns once the message's lines are in the harness's input: what a
// caller that goes on to let the turn move (a test releasing a held tool,
// a person's tell) can count on. It waits outside every lock, so a
// harness slow to read holds up only this Send, and only until ctx ends;
// then the lines stay queued, and are Undelivered if the harness exits
// before they are written.
func (c *Conversation) Send(ctx context.Context, msg *harness.Message) error {
	mark, err := c.take(ctx, msg)
	if err != nil {
		return err
	}
	c.wire.await(ctx, mark)
	return nil
}

// take hands msg to the codec, and returns the Wire's mark once it has
// queued what it writes.
func (c *Conversation) take(ctx context.Context, msg *harness.Message) (uint64, error) {
	// A codec's Send never waits on the harness (its writes are queued), so
	// holding this across it holds up the exit only as long as that takes.
	c.sendMu.RLock()
	defer c.sendMu.RUnlock()
	c.mu.Lock()
	if err := c.refusal(); err != nil {
		c.mu.Unlock()
		return 0, err
	}
	mid := c.inTurn
	if !mid {
		c.openTurn()
	}
	c.mu.Unlock()
	if err := c.opts.Codec.Send(ctx, c.wire, msg, mid); err != nil {
		c.mu.Lock()
		if !mid && !c.announced {
			c.closeTurn()
		}
		c.mu.Unlock()
		return 0, err
	}
	return c.wire.mark(), nil
}

// refusal is why nothing more may be sent: the session has exited, or a
// Stop has begun. mu is held.
func (c *Conversation) refusal() error {
	if c.gone {
		return harness.ErrExited
	}
	if c.stopping {
		return harness.ErrStopping
	}
	return nil
}

// Interrupt implements harness.Conversation. Idle, there is nothing to
// interrupt, and the harness isn't asked.
func (c *Conversation) Interrupt(ctx context.Context) error {
	c.mu.Lock()
	err := c.refusal()
	idle := !c.inTurn
	c.mu.Unlock()
	if err != nil || idle {
		return err
	}
	return c.opts.Codec.Interrupt(ctx, c.wire)
}

// Events implements harness.Conversation.
func (c *Conversation) Events() <-chan harness.Event { return c.events.C() }

// Stop implements harness.Conversation. Without force it waits for the turn
// to settle, then closes stdin, which every supported harness takes as "end
// the session"; with force, or when ctx ends first, it kills the group.
// From its start, Send and Interrupt return harness.ErrStopping.
func (c *Conversation) Stop(ctx context.Context, force bool) error {
	c.mu.Lock()
	c.stopping = true
	c.mu.Unlock()
	if !force {
		// A turn can follow the one waited for without a Send (a codec
		// starting what it queued), so the turn state is read again.
		for {
			c.mu.Lock()
			running, settled := c.inTurn, c.settled
			c.mu.Unlock()
			if !running {
				break
			}
			select {
			case <-settled:
			case <-c.exited:
				return nil
			case <-ctx.Done():
				return c.kill(ctx)
			}
		}
		c.wire.close()
		select {
		case <-c.exited:
			return nil
		case <-ctx.Done():
			return c.kill(ctx)
		}
	}
	return c.kill(ctx)
}

// kill asks the group to stop, and only after KillGrace has passed with no
// exit, or ctx has ended, does it force it, so the harness can flush its
// session state. The wait after SIGKILL is bounded by agentproc, which
// reports the exit once stdout is drained or its drain bound passes; and
// by nothing else, since the events are queued whether or not anyone reads
// them.
func (c *Conversation) kill(ctx context.Context) error {
	_ = c.proc.Signal(syscall.SIGTERM)
	grace := c.opts.KillGrace
	if grace == 0 {
		grace = DefaultKillGrace
	}
	select {
	case <-c.exited:
		return nil
	case <-ctx.Done():
	case <-clock.Or(c.opts.Clock).After(grace):
	}
	c.proc.Kill()
	<-c.exited
	return nil
}

// Undelivered implements harness.Conversation: what the codec still holds,
// and the messages whose lines never reached the harness's stdin whole.
func (c *Conversation) Undelivered() []*harness.Message {
	var out []*harness.Message
	if h, ok := c.opts.Codec.(Holder); ok {
		out = h.Undelivered()
	}
	held := map[*harness.Message]bool{}
	for _, m := range out {
		held[m] = true
	}
	for _, m := range c.wire.unwritten() {
		if !held[m] {
			out = append(out, m)
		}
	}
	return out
}

// Exited is closed once the process has gone and Events has closed.
func (c *Conversation) Exited() <-chan struct{} { return c.exited }

// AttachPlan implements harness.Conversation: programmatic sessions are
// handed over, by stopping them and resuming the same id in the TUI.
func (c *Conversation) AttachPlan(context.Context) (*harness.AttachPlan, error) {
	if c.opts.Attach == nil {
		return nil, fmt.Errorf("rpcdriver: %s has no TUI to hand over to", c.opts.Harness)
	}
	return &harness.AttachPlan{Kind: harness.HandOver, Command: c.opts.Attach(c.Ref().ID)}, nil
}

func lastLine(s string) string {
	for len(s) > 0 && s[len(s)-1] == '\n' {
		s = s[:len(s)-1]
	}
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '\n' {
			return s[i+1:]
		}
	}
	return s
}
