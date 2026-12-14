package rpcdriver

import (
	"context"
	"fmt"
	"sync"
	"syscall"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/agentproc"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/driverkit"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/versions"
)

// driftWarnAt is how many unknown or undecodable lines a conversation sees
// before it warns that the protocol may have changed, and again at ten
// times as many: a renamed turn end would leave every turn running, and
// nothing else would say why.
const driftWarnAt = 20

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
		return nil, fmt.Errorf("rpcdriver: %s handshake: %w (stderr: %s)", opts.Harness, err, driverkit.LastLine(proc.Stderr()))
	}
	c.mu.Lock()
	c.id = id
	c.mu.Unlock()
	c.deliver([]harness.Event{{Kind: harness.Ready}})
	go c.dispatch()
	return c, nil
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
		exitErr = fmt.Errorf("%s exited with status %d: %s", c.opts.Harness, code, driverkit.LastLine(c.proc.Stderr()))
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
