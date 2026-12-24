package rpcdriver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/driverkit"
)

// A conversation whose process can be let go of (a Detacher's: one rpchost
// keeps in tmux) and whose codec can carry its state (a Snapshotter) is
// harness.Lasting: at a daemon stop it is let go of between two lines of
// stdout, and the next daemon takes it up from the line after (Adopt),
// with the codec's state and the kit's as they were then. Nothing is
// decoded twice or skipped: what the old daemon had dealt with is behind
// the handoff's offset, and the rest is read by the new one.

// Snapshotter is a codec whose state can be carried to the next daemon.
type Snapshotter interface {
	// Snapshot is the codec's state between two lines, with the
	// configuration it was given that it needs again (the session's cwd,
	// say): the adopting harness makes the codec bare, and Restores it.
	Snapshot() (json.RawMessage, error)
	// Restore sets the codec's state from Snapshot, in place of Open. Its
	// events say what the codec has pending: a PermissionAsked for each
	// request awaiting an answer, which the agent then knows is still
	// open.
	Restore(state json.RawMessage) ([]harness.Event, error)
}

// WireRestorer is a Snapshotter whose restored state needs the new
// conversation's Wire: carried pending work, such as a prompt's response
// timer, reports on the wire. Adopt calls it after Restore, once Ready (and
// a running turn) has been delivered, and before reading starts: an event it
// emits then is ordered after what was pending.
type WireRestorer interface {
	Restored(w *Wire)
}

// Handoff is what a daemon letting go of a session leaves the next one:
// how far into stdout it had dealt with, and the driver's state at that
// point.
type Handoff struct {
	Offset int64           `json:"offset"`
	State  json.RawMessage `json:"state"`
}

// Detacher is a Process that can be let go of without ending it, leaving h
// for the process adopted next.
type Detacher interface {
	Detach(h *Handoff) error
}

// handoffFlush bounds the wait at Close for the lines queued for the
// harness to be written: a line not written can't be carried (a
// permission's answer, say, which the codec counts as given), so a harness
// not reading its stdin is stopped instead.
const handoffFlush = 5 * time.Second

// errNotLasting is a conversation that can't be let go of: its harness
// isn't hosted, or its codec keeps no state across daemons.
var errNotLasting = errors.New("rpcdriver: this session can't outlive the daemon")

// kitState is the conversation's own state in a handoff.
type kitState struct {
	ID string `json:"id"`
	// Running is a turn running, announced or not: the adopter announces
	// it, so the agent knows it is mid-turn.
	Running     bool `json:"running,omitempty"`
	Interrupted bool `json:"interrupted,omitempty"`
	Late        bool `json:"late,omitempty"`
	// FailureWait keeps the name sessions already running saved it under.
	FailureWait bool `json:"limit_wait,omitempty"`
	// Attach is the hand-over command, which the adopting harness can't
	// make: it has no workspace.
	Attach *harness.LaunchSpec `json:"attach,omitempty"`
	Codec  json.RawMessage     `json:"codec"`
}

// Close implements harness.Lasting: it lets go of the session between two
// lines, leaving the next daemon a handoff to Adopt from, and closes Events
// with no Exited. Undelivered then holds the messages the adopter does not
// carry: messages held for a turn's end, and unanswered prompts only when the
// handoff did not happen. A session that can't be carried (a turn kept open
// for resent messages, input the harness isn't reading, a Stop begun, or a
// session that has already failed) is left as it was, and the error says why:
// the caller stops it instead. After a failed session the error wraps
// ErrFatal and its unanswered prompts stay Undelivered for the caller to
// queue again.
func (c *Conversation) Close() error {
	d, ok := c.proc.(Detacher)
	snap, ok2 := c.opts.Codec.(Snapshotter)
	if !ok || !ok2 {
		return errNotLasting
	}
	c.mu.Lock()
	if c.fatal != nil {
		fatal := c.fatal
		c.mu.Unlock()
		return fmt.Errorf("rpcdriver: the session failed, so it can't be carried over: %w", fatal)
	}
	if err := c.turns.Refusal(); err != nil {
		c.mu.Unlock()
		return err
	}
	// Refused from here, so nothing new reaches the harness; a Send or
	// Interrupt under way finishes first (sendMu).
	c.turns.BeginStop()
	c.mu.Unlock()
	undo := func(err error) error {
		c.mu.Lock()
		if c.fatal == nil {
			c.turns.CancelStop()
		}
		c.mu.Unlock()
		return err
	}
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	c.sendOrder.Lock()
	defer c.sendOrder.Unlock()
	// Between lines from here: dispatch decodes and delivers under permMu.
	c.permMu.Lock()
	defer c.permMu.Unlock()
	if c.ending {
		return undo(harness.ErrExited)
	}
	if fatal := c.failed(); fatal != nil {
		return undo(fmt.Errorf("rpcdriver: the session failed, so it can't be carried over: %w", fatal))
	}
	h, err := c.handoff(snap)
	if err != nil {
		return undo(err)
	}
	flush, cancel := clock.WithDeadline(context.Background(), c.opts.Clock, clock.Or(c.opts.Clock).Now().Add(handoffFlush))
	defer cancel()
	if !c.wire.detach(flush) {
		return undo(errors.New("rpcdriver: the harness isn't reading its input, so the session can't be carried over"))
	}
	// From here the session is let go of, carried over or not: a Detach
	// that fails leaves no handoff, and the next daemon resumes by id.
	c.detached = true
	c.mu.Lock()
	c.turns.Exit()
	c.mu.Unlock()
	err = d.Detach(h)
	c.mu.Lock()
	c.carried = err == nil
	c.mu.Unlock()
	c.events.Close()
	close(c.exited)
	return err
}

// handoff is the state to carry. mu and permMu are taken; nothing decodes
// or sends meanwhile.
func (c *Conversation) handoff(snap Snapshotter) (*Handoff, error) {
	c.mu.Lock()
	st := &kitState{ID: c.id, Running: c.turns.Running(), Interrupted: c.interrupted, Late: c.late, FailureWait: c.failureWait}
	bridged := c.bridge != nil
	c.mu.Unlock()
	if bridged {
		// Its turn's end is held back for messages resent into it, whose
		// fate isn't known yet.
		return nil, errors.New("rpcdriver: a turn is held open for resent messages, so the session can't be carried over")
	}
	if c.opts.Attach != nil {
		st.Attach = c.opts.Attach(st.ID)
	}
	codec, err := snap.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("rpcdriver: %s's state: %w", c.opts.Harness, err)
	}
	st.Codec = codec
	b, err := json.Marshal(st)
	if err != nil {
		return nil, fmt.Errorf("rpcdriver: encoding the handoff: %w", err)
	}
	return &Handoff{Offset: c.pos, State: b}, nil
}

// Adopt takes up a session another daemon let go of (Close): proc is its
// process, attached at h's offset, and opts.Codec a bare codec, which h
// restores. Events start with Ready, then TurnStarted for a turn running,
// and what the codec has pending.
func Adopt(ctx context.Context, opts *Options, proc Process, h *Handoff) (*Conversation, error) {
	snap, ok := opts.Codec.(Snapshotter)
	if !ok {
		return nil, errNotLasting
	}
	var st kitState
	if err := json.Unmarshal(h.State, &st); err != nil {
		return nil, fmt.Errorf("rpcdriver: reading the handoff: %w", err)
	}
	pending, err := snap.Restore(st.Codec)
	if err != nil {
		return nil, fmt.Errorf("rpcdriver: restoring %s's state: %w", opts.Harness, err)
	}
	if opts.Attach == nil && st.Attach != nil {
		o := *opts
		spec := st.Attach
		o.Attach = func(string) *harness.LaunchSpec { return spec }
		opts = &o
	}
	c := newConversation(opts, proc)
	c.start, c.pos = h.Offset, h.Offset
	c.id, c.interrupted, c.late = st.ID, st.Interrupted, st.Late
	c.failureWait = st.FailureWait
	evs := []harness.Event{{Kind: harness.Ready}}
	if st.Running {
		evs = append(evs, harness.Event{Kind: harness.TurnStarted})
	}
	c.deliver(append(evs, pending...))
	// After the pending events, so a restored timer that fires at once
	// reports after them, and before reading starts, so no line races it.
	if wr, ok := opts.Codec.(WireRestorer); ok {
		wr.Restored(c.wire)
	}
	go c.read()
	go c.dispatch()
	return c, nil
}

// InTurn implements harness.TurnTeller.
func (c *Conversation) InTurn() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.turns.Running()
}

// PendingPermissions implements harness.Permitter.
func (c *Conversation) PendingPermissions() []string {
	if c.perms == nil {
		return nil
	}
	c.permMu.Lock()
	defer c.permMu.Unlock()
	return c.perms.Pending()
}

// newConversation is a conversation on proc, not yet reading.
func newConversation(opts *Options, proc Process) *Conversation {
	c := &Conversation{
		opts:   opts,
		proc:   proc,
		wire:   newQueuedWire(proc.Stdin()),
		events: driverkit.NewEvents(opts.Logger),
		turns:  driverkit.NewTurns(),
		lines:  make(chan stdoutLine, 64),
		exited: make(chan struct{}),
		drift: driverkit.NewDrift(&driverkit.DriftOptions{
			Harness: opts.Harness, Unit: "lines", Tested: opts.Tested, Logger: opts.Logger, Clock: opts.Clock,
		}),
	}
	c.wire.notes = c
	c.perms, _ = opts.Codec.(Permissions)
	return c
}
