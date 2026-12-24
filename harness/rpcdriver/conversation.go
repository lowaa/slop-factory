package rpcdriver

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"syscall"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/driverkit"
)

// Conversation is a programmatic session.
type Conversation struct {
	opts   *Options
	proc   Process
	wire   *Wire
	id     string
	events *driverkit.Events

	mu sync.Mutex
	// turns is guarded by mu. A Send opens a turn before the harness
	// reports it, and the exit is marked in the step that queues Exited.
	turns *driverkit.Turns
	// lines carries every stdout line, in order. Open reads the handshake
	// from it; dispatch reads the rest, so no line can fall between them.
	lines chan stdoutLine
	// start is stdout's offset where reading began.
	start  int64
	exited chan struct{}
	// pos, detached and ending are guarded by permMu. pos is the end of
	// the last line dealt with: where a daemon adopting the session reads
	// on from. detached is a session let go of (Close): the lines read
	// after it are the next daemon's. ending is the exit being reported,
	// which leaves nothing to let go of.
	pos      int64
	detached bool
	ending   bool
	// fatal is the codec's ErrFatal, once it has reported one. Guarded by mu.
	fatal error

	// drift, guarded by mu, counts unknown and undecodable lines and checks
	// the version.
	drift *driverkit.Drift
	// held, bridge, retrying, failureWait, interrupted, late and carried are
	// guarded by mu (hold.go). held are the messages the codec handed back
	// (Wire.Hold). interrupted says Interrupt reached the codec in the running
	// turn, and late that a Send came after it. carried says Close handed the
	// session and its codec state to the next daemon, whose messages awaiting
	// the harness's answer it is already waiting on.
	held              []*harness.Message
	bridge            *bridge
	retrying          bool
	failureWait       bool
	interrupted, late bool
	carried           bool

	// sendMu keeps a Send and the exit apart: a Send holds it shared from
	// its check to its codec's return, and the exit takes it whole to mark
	// the session gone. A message is then either recorded (held, or carried
	// by the Wire) before Exited, or refused.
	sendMu sync.RWMutex
	// sendOrder runs the codec's Sends one at a time, a caller's and the
	// resends of what is held, so held messages keep their order.
	sendOrder sync.Mutex
	// permMu runs Decode and a Permissions codec's calls one at a time,
	// each with the delivery of its events (permissions.go).
	permMu sync.Mutex
	// perms is the codec as Permissions, or nil: fixed at Start.
	perms Permissions
}

// Start launches the process and runs the codec's handshake.
func Start(ctx context.Context, opts *Options) (*Conversation, error) {
	launch := opts.Launch
	if launch == nil {
		launch = launchChild
	}
	proc, err := launch(ctx, opts.Spec)
	if err != nil {
		return nil, err
	}
	c := newConversation(opts, proc)
	go c.read()
	id, err := opts.Codec.Open(ctx, c.wire, c.nextLine)
	if err != nil {
		proc.Kill()
		for range c.lines { // let read finish
		}
		c.wire.abort()
		c.events.Close()
		stderr := proc.Stderr()
		c.release()
		return nil, fmt.Errorf("rpcdriver: %s handshake: %w (stderr: %s)", opts.Harness, err, driverkit.LastLine(stderr))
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
		// Even a line that made nothing may have had the codec hold or
		// retry a message.
		c.permMu.Lock()
		if c.detached || c.failed() != nil {
			c.permMu.Unlock()
			continue
		}
		resend := c.deliver(c.decode(&line))
		resend = c.denyStopping() || resend
		c.pos = line.end
		c.permMu.Unlock()
		if cons, ok := c.proc.(consumer); ok {
			cons.Consumed(line.end)
		}
		if resend {
			c.resend()
		}
	}
	c.permMu.Lock()
	detached := c.detached
	c.ending = true
	c.permMu.Unlock()
	if detached {
		return // Close reported it, and the session runs on
	}
	c.denyAll(gone)
	c.wire.abort()
	code := c.proc.ExitCode()
	var exitErr error
	if code != 0 {
		exitErr = fmt.Errorf("%s exited with status %d: %s", c.opts.Harness, code, driverkit.LastLine(c.proc.Stderr()))
	}
	if fatal := c.failed(); fatal != nil {
		exitErr = fmt.Errorf("%s was stopped: %w", c.opts.Harness, fatal)
	}
	// Before the exit is reported: a resume then starts a session of the
	// same name, which must find this one gone.
	c.release()
	// An exit ends any turn without a TurnEnded: Exited says it. No Send is
	// between its check and its codec's return (sendMu), so whatever one
	// took is recorded by now, for Undelivered.
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	c.mu.Lock()
	c.turns.Exit()
	c.bridge = nil
	c.events.Push(harness.Event{Kind: harness.Exited, At: c.opts.Clock.Now(), ExitCode: code, Err: exitErr})
	c.mu.Unlock()
	c.events.Close()
	close(c.exited)
}

// release cleans up after a process that has gone.
func (c *Conversation) release() {
	if r, ok := c.proc.(releaser); ok {
		r.Release()
	}
}

// fatalStep runs action in the same step as a line: under permMu, so what
// the codec changes in its own state and the failure it reports commit
// together, or not at all once the session is detached, ending or failed (a
// handoff snapshots the state as it was, and the adopter carries it). A
// non-nil error ends the session for it, as Decode's ErrFatal does.
func (c *Conversation) fatalStep(action func() error) {
	c.permMu.Lock()
	defer c.permMu.Unlock()
	if c.detached || c.ending || c.failed() != nil {
		return
	}
	if err := action(); err != nil {
		if errors.Is(err, ErrFatal) {
			c.fail(err)
			return
		}
		c.opts.Logger.Warn("rpcdriver: a fatal step returned a non-fatal error", "harness", c.opts.Harness, "err", err)
	}
}

// deliver applies one line's events to the turn state and queues them for
// the consumer, as one step under mu. The kit owns the bracketing, whatever
// a codec reports: a TurnStarted inside a turn is dropped, a TurnEnded with
// no turn is dropped, and one for a turn a Send opened but the harness
// never announced gets its TurnStarted first. One step, so a line that
// ends a turn and starts the next never shows a Stop (which reads the turn
// state under mu) the session settled; a turn end that leaves messages
// held keeps a turn open for them in the same step (hold.go), and deliver
// says they are to be resent.
// It never waits for the consumer (driverkit.Events): Decode answers the
// harness's requests on this goroutine, and the exit it reports is what a
// Stop waits for.
func (c *Conversation) deliver(evs []harness.Event) (resend bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]harness.Event, 0, len(evs)+1)
	for _, ev := range evs {
		if ev.At.IsZero() {
			ev.At = c.opts.Clock.Now()
		}
		switch ev.Kind {
		case harness.TurnStarted:
			// A run the resent messages started carries the bridged turn on.
			c.bridge = nil
			if !c.turns.Announce() {
				continue
			}
		case harness.TurnEnded:
			if !c.turns.Running() {
				continue
			}
			evs, again := c.ended(&ev)
			out = append(out, evs...)
			resend = resend || again
			continue
		}
		out = append(out, ev)
	}
	c.events.Push(out...)
	if c.retrying {
		c.retrying = false
		resend = resend || len(c.held) > 0
	}
	return resend && !c.failureWait
}

// decode is one line's events, or none for a line the codec can't read.
func (c *Conversation) decode(line *stdoutLine) []harness.Event {
	if line.oversized {
		return c.oversized(line.b)
	}
	evs, err := c.opts.Codec.Decode(line.b, c.wire)
	if errors.Is(err, ErrFatal) {
		c.fail(err)
		return nil
	}
	if err != nil {
		c.opts.Logger.Warn("rpcdriver: undecodable line", "harness", c.opts.Harness, "err", err)
		c.drifted("an undecodable line: " + err.Error())
		return nil
	}
	return evs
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
	if errors.Is(err, ErrFatal) {
		c.fail(err)
		return nil
	}
	if err != nil {
		c.opts.Logger.Warn("rpcdriver: an oversized line", "harness", c.opts.Harness, "err", err)
		return nil
	}
	return evs
}

// failed is the codec's ErrFatal, once it has reported one.
func (c *Conversation) failed() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.fatal
}

// fail ends the session for err, the codec's ErrFatal.
func (c *Conversation) fail(err error) {
	c.opts.Logger.Error("rpcdriver: ending the session", "harness", c.opts.Harness, "err", err)
	c.mu.Lock()
	c.fatal = err
	c.turns.BeginStop()
	c.mu.Unlock()
	// Not waited for: Kill returns once stdout has drained, which takes
	// dispatch, whose goroutine this is.
	go c.proc.Kill()
}

func (c *Conversation) version(v string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events.Push(c.drift.Version(v)...)
}

func (c *Conversation) unknown(kind string) {
	c.opts.Logger.Debug("rpcdriver: an unknown line", "harness", c.opts.Harness, "kind", kind)
	c.drifted("a line of unknown kind " + kind)
}

// drifted counts one line the codec couldn't read.
func (c *Conversation) drifted(last string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events.Push(c.drift.Count(last)...)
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

// Serialize the check and the codec write with dispatch, including its
// turn-end handling. A transient request cannot open a turn, drain held
// prompts, or enter the retry queue. The codec also has to guard against
// the harness ending its turn before it consumes the write.
func (c *Conversation) steerOnly(ctx context.Context, msg *harness.Message) (uint64, error) {
	c.permMu.Lock()
	defer c.permMu.Unlock()
	c.mu.Lock()
	ok := c.turns.Refusal() == nil && c.turns.Announced() && !c.interrupted && c.bridge == nil
	c.mu.Unlock()
	if !ok {
		return 0, nil
	}
	if err := c.opts.Codec.Send(ctx, c.wire, msg, true); err != nil {
		return 0, err
	}
	c.mu.Lock()
	c.turns.Feed()
	c.mu.Unlock()
	return c.wire.mark(), nil
}

// take hands msg to the codec, after any messages held, and returns the
// Wire's mark once it has queued what it writes. If a held message can't
// be written, msg isn't sent: the error is the caller's.
func (c *Conversation) take(ctx context.Context, msg *harness.Message) (uint64, error) {
	// A codec's Send never waits on the harness (its writes are queued), so
	// holding these across it holds up the exit only as long as that takes.
	c.sendMu.RLock()
	defer c.sendMu.RUnlock()
	c.sendOrder.Lock()
	defer c.sendOrder.Unlock()
	if msg.MidTurnOnly {
		return c.steerOnly(ctx, msg)
	}
	c.mu.Lock()
	if err := c.turns.Refusal(); err != nil {
		c.mu.Unlock()
		return 0, err
	}
	mid := c.turns.Running()
	c.failureWait = false
	c.turns.Feed()
	if c.interrupted {
		c.late = true
	}
	held := c.takeHeld()
	c.track(msg)
	c.mu.Unlock()
	err := c.sendHeld(held, mid)
	if err == nil {
		err = c.opts.Codec.Send(ctx, c.wire, msg, mid)
	}
	if err != nil {
		c.mu.Lock()
		c.settleResent(msg)
		if !mid && c.turns.Running() && !c.turns.Announced() {
			c.turns.End()
		}
		c.mu.Unlock()
		return 0, err
	}
	return c.wire.mark(), nil
}

// Interrupt implements harness.Conversation. Idle, there is nothing to
// interrupt, and the harness isn't asked.
func (c *Conversation) Interrupt(ctx context.Context) error {
	// Shared, as a Send's: a Close lets go of the session between them.
	c.sendMu.RLock()
	defer c.sendMu.RUnlock()
	c.mu.Lock()
	err := c.turns.Refusal()
	idle := !c.turns.Running()
	if err == nil && !idle {
		c.interrupted = true
	}
	c.mu.Unlock()
	if err != nil || idle {
		return err
	}
	if err := c.opts.Codec.Interrupt(ctx, c.wire); err != nil {
		c.mu.Lock()
		c.interrupted = false
		c.mu.Unlock()
		return err
	}
	return nil
}

// ForgetTurn implements harness.TurnForgetter. It runs as a step between
// lines, as Decode does, so the codec's own turn state (TurnForgetter) is
// reset with the kit's. A turn with a permission request pending is one:
// the harness waits on the answer.
func (c *Conversation) ForgetTurn() bool {
	c.permMu.Lock()
	defer c.permMu.Unlock()
	if c.detached || c.failed() != nil || (c.perms != nil && len(c.perms.Pending()) > 0) {
		return false
	}
	c.mu.Lock()
	forgot := c.turns.Forget()
	if forgot {
		c.interrupted, c.late = false, false
		c.events.Push(harness.Event{Kind: harness.TurnEnded, Outcome: harness.TurnForgotten, At: c.opts.Clock.Now()})
	}
	c.mu.Unlock()
	if f, ok := c.opts.Codec.(TurnForgetter); ok && forgot {
		f.ForgetTurn()
	}
	return forgot
}

// Events implements harness.Conversation.
func (c *Conversation) Events() <-chan harness.Event { return c.events.C() }

// WaitForTurn keeps pending and future permission requests answerable
// while a browser waits for a handover. Stop itself denies them.
func (c *Conversation) WaitForTurn(ctx context.Context) bool {
	// A turn can follow the one waited for without a Send (the
	// messages held, resent), so the turn state is read again.
	for {
		c.mu.Lock()
		running, settled := c.turns.Running(), c.turns.Settled()
		c.mu.Unlock()
		if !running {
			return true
		}
		select {
		case <-settled: // Exit settles the turn too.
		case <-ctx.Done():
			return false
		}
	}
}

// Stop implements harness.Conversation. It denies any permission request
// pending first (permissions.go). Without force it waits for the turn
// to settle, then closes stdin, which every supported harness takes as "end
// the session"; with force, or when ctx ends first, it kills the group.
// From its start, Send and Interrupt return harness.ErrStopping.
func (c *Conversation) Stop(ctx context.Context, force bool) error {
	if c.letGo() {
		return nil // the session is the next daemon's
	}
	c.mu.Lock()
	c.turns.BeginStop()
	c.mu.Unlock()
	c.denyAll(stopping)
	if !force {
		if !c.WaitForTurn(ctx) {
			return c.kill(ctx)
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

// letGo says Close let go of the session.
func (c *Conversation) letGo() bool {
	c.permMu.Lock()
	defer c.permMu.Unlock()
	return c.detached
}
