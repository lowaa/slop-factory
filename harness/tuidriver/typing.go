package tuidriver

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/driverkit"
)

// spawnFlush types the pointer for pending messages, once idle.
func (c *Conversation) spawnFlush() {
	if c.closing || c.quitting || c.flushing {
		return
	}
	c.flushing = true
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.flush(c.bg)
	}()
}

// Send implements harness.Conversation. Mid-turn, the message waits for a
// hook that can inject it, or else for the turn to end, and Send returns at
// once. Idle, Send types the pointer and returns once the harness took it,
// or ErrAttached while a person is attached (nothing typed: send it later),
// or ErrUnsubmitted if one attached mid-delivery (the pointer is in their
// prompt: don't send it again).
func (c *Conversation) Send(ctx context.Context, msg *harness.Message) error {
	if err := c.usable(); err != nil {
		return err
	}
	c.keys.Lock()
	defer c.keys.Unlock()
	c.mu.Lock()
	if c.turns.Running() {
		c.pending = append(c.pending, msg)
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()
	if msg.MidTurnOnly {
		return nil
	}
	_, err := c.typePointer(ctx, []*harness.Message{msg})
	return err
}

func (c *Conversation) dropExpired() {
	c.pending = slices.DeleteFunc(c.pending, func(msg *harness.Message) bool { return msg.MidTurnOnly })
}

// flush types the pointer for the pending messages, if the harness is idle.
func (c *Conversation) flush(ctx context.Context) {
	c.keys.Lock()
	defer c.keys.Unlock()
	c.mu.Lock()
	if !c.turns.Running() {
		c.dropExpired()
	}
	msgs := c.pending
	if c.turns.Running() || c.quitting || len(msgs) == 0 {
		c.flushing = false
		c.mu.Unlock()
		return
	}
	c.pending = nil
	c.mu.Unlock()
	pasted, err := c.typePointer(ctx, msgs)
	c.mu.Lock()
	// Before the messages are back, so the next poll can flush them again.
	c.flushing = false
	if err != nil && !pasted {
		// Nothing was typed, so trying again later can't double anything.
		c.pending = append(msgs, c.pending...)
	}
	c.mu.Unlock()
	switch {
	case err == nil:
	case !pasted:
		c.opts.Logger.Info("tuidriver: holding messages", "count", len(msgs), "err", err)
	default:
		// Not retried: the pointer is in the prompt, and a second paste
		// would double it. The messages stay in the inbox it names.
		c.opts.Logger.Warn("tuidriver: dropped held messages", "count", len(msgs), "err", err)
	}
}

// typePointer pastes the pointer for msgs, waits for it to show, then
// submits it, retrying the submit once. pasted says the pointer reached the
// prompt. c.keys is held.
func (c *Conversation) typePointer(ctx context.Context, msgs []*harness.Message) (pasted bool, err error) {
	if err := c.notAttached(ctx); err != nil {
		return false, err
	}
	text := c.opts.Pointer(msgs)
	before, err := c.host.Capture(ctx, c.opts.Session)
	if err != nil {
		return false, err
	}
	c.mu.Lock()
	submitted, started := c.submitted, c.turns.Started()
	c.mu.Unlock()
	if err := c.host.Paste(ctx, c.opts.Session, text); err != nil {
		return false, err
	}
	err = c.awaitRendered(ctx, before, text)
	if err == nil {
		err = c.submit(ctx, submitted)
	}
	switch {
	case errors.Is(err, errPreempted):
		// The submit was pressed, so a turn may be starting: the
		// Interrupt's cancel is for it, and the pointer counts as typed.
	case errors.Is(err, ErrAttached):
		// Not ErrAttached alone, which promises nothing was typed: wrapped,
		// it says why the submit stopped (a person is at the prompt).
		return true, fmt.Errorf("%w: %w", ErrUnsubmitted, ErrAttached)
	case err != nil:
		// Whatever failed, the pointer may be in the prompt.
		return true, fmt.Errorf("%w: %w", ErrUnsubmitted, err)
	}
	c.mu.Lock()
	// The harness took the prompt, and its turn start may still be on the
	// way: a graceful Stop landing in between would otherwise see no turn
	// and quit over it. Unless that turn already started (and maybe ended)
	// meanwhile. Either way the turn has the message (ForgetTurn).
	if c.turns.Started() == started || c.turns.Running() {
		c.turns.Feed()
	}
	c.mu.Unlock()
	return true, nil
}

// submit presses the submit key until the harness takes the prompt, as
// confirmed does. Once the key is pressed, an Interrupt can cut the wait
// short (errPreempted): it would otherwise wait for the keys as long as
// the confirmation takes, with a turn perhaps already running.
func (c *Conversation) submit(ctx context.Context, submitted <-chan struct{}) error {
	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	err := c.confirmed(pctx, c.p.SubmitKey, submitted, func() {
		c.mu.Lock()
		c.preempt = cancel
		c.mu.Unlock()
	})
	c.mu.Lock()
	preempted := c.preempted
	c.preempt, c.preempted = nil, false
	c.mu.Unlock()
	if preempted && ctx.Err() == nil {
		return errPreempted
	}
	return err
}

// confirmed presses key until done closes: twice at most, because the
// first press can be swallowed (the Enter race: a TUI still handling the
// paste drops it). pressed, if set, runs after each press.
func (c *Conversation) confirmed(ctx context.Context, key string, done <-chan struct{}, pressed func()) error {
	for attempt := 1; ; attempt++ {
		if err := c.notAttached(ctx); err != nil {
			return err
		}
		if err := c.host.SendKeys(ctx, c.opts.Session, key); err != nil {
			return err
		}
		if pressed != nil {
			pressed()
		}
		select {
		case <-done:
			return nil
		case <-c.exited:
			return errExited
		case <-c.bg.Done():
			return c.ended()
		case <-ctx.Done():
			return ctx.Err()
		case <-c.opts.Clock.After(c.opts.ConfirmTimeout):
		}
		if attempt == 2 {
			return fmt.Errorf("%w: %s", ErrUnconfirmed, key)
		}
		c.opts.Logger.Info("tuidriver: unconfirmed, pressing again", "key", key)
	}
}

func (c *Conversation) notAttached(ctx context.Context) error {
	st, err := c.host.Status(ctx, c.opts.Session)
	if err != nil {
		return err
	}
	if st.Attached > 0 {
		return ErrAttached
	}
	return nil
}

// awaitRendered waits for text to show on screen, so the submit doesn't
// overtake the paste. Nothing signals a redraw, so this polls; it runs on
// the wall clock, not the injected one, because it is a sub-second wait on
// tmux's redraw that no test needs to move.
func (c *Conversation) awaitRendered(ctx context.Context, before, text string) error {
	ctx, cancel := context.WithTimeout(ctx, c.opts.RenderTimeout)
	defer cancel()
	tick := time.NewTicker(renderPoll)
	defer tick.Stop()
	for {
		screen, err := c.host.Capture(ctx, c.opts.Session)
		if err == nil && c.p.rendered(before, screen, text) {
			return nil
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return fmt.Errorf("tuidriver: the paste never showed: %w (screen: %s)", ctx.Err(), driverkit.LastLine(screen))
		}
	}
}
