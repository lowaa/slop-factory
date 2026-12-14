package tuidriver

import (
	"context"
	"errors"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness/driverkit"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/sessionhost"
)

// Interrupt implements harness.Conversation: the cancel key, confirmed by
// the turn ending, from a hook or the screen. Idle, there is nothing to
// interrupt.
func (c *Conversation) Interrupt(ctx context.Context) error {
	if err := c.usable(); err != nil {
		return err
	}
	c.mu.Lock()
	if c.preempt != nil {
		c.preempted = true
		c.preempt()
	}
	c.mu.Unlock()
	c.keys.Lock()
	defer c.keys.Unlock()
	c.mu.Lock()
	if !c.turns.Running() {
		c.mu.Unlock()
		return nil
	}
	settled := c.turns.Settled()
	c.interrupting = true
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.interrupting = false
		c.mu.Unlock()
	}()
	err := c.confirmed(ctx, c.p.CancelKey, settled, nil)
	if errors.Is(err, errExited) {
		return nil
	}
	return err
}

// Stop implements harness.Conversation: after the turn settles, the
// profile's quit sequence, confirmed by the pane dying; with force, or when
// that fails, the session is killed. Without force it won't type while a
// person is attached: it returns ErrAttached, and the session runs on.
func (c *Conversation) Stop(ctx context.Context, force bool) error {
	if err := c.live(); err != nil {
		if errors.Is(err, errExited) {
			return nil
		}
		return err
	}
	c.mu.Lock()
	c.turns.BeginStop()
	c.mu.Unlock()
	if force {
		return c.kill(ctx)
	}
	for quitting := false; !quitting; {
		c.mu.Lock()
		settled := c.turns.Settled()
		c.mu.Unlock()
		select {
		case <-settled:
		case <-c.exited:
			return nil
		case <-c.bg.Done():
			return stopped(c.ended())
		case <-ctx.Done():
			return c.kill(c.boundedContext())
		}
		quitting = c.beginQuit()
	}
	err := c.quit(ctx)
	c.keys.Unlock()
	if errors.Is(err, ErrAttached) {
		// The session runs on, and takes messages again.
		c.mu.Lock()
		c.quitting = false
		c.turns.CancelStop()
		c.mu.Unlock()
		return err
	}
	if err != nil {
		c.opts.Logger.Warn("tuidriver: quitting", "err", err)
		return c.kill(c.boundedContext())
	}
	select {
	case <-c.exited:
		return nil
	case <-c.bg.Done():
		return stopped(c.ended())
	case <-ctx.Done():
	case <-c.opts.Clock.After(c.opts.ConfirmTimeout):
		c.opts.Logger.Warn("tuidriver: the harness didn't quit; killing it")
	}
	return c.kill(c.boundedContext())
}

// ended is why a wait ended with bg: the session exited, or Close let go of
// it.
func (c *Conversation) ended() error {
	select {
	case <-c.exited:
		return errExited
	default:
		return ErrClosed
	}
}

// stopped is Stop's result for ended's: an exit is what Stop wanted.
func stopped(err error) error {
	if errors.Is(err, errExited) {
		return nil
	}
	return err
}

// beginQuit takes the keys for the quit sequence, unless a turn started
// meanwhile (a held message's pointer, typed as the last turn ended): then
// Stop waits for that one too. On true, the caller holds c.keys.
func (c *Conversation) beginQuit() bool {
	c.keys.Lock()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.turns.Running() {
		c.keys.Unlock()
		return false
	}
	c.quitting = true
	if len(c.pending) > 0 {
		c.opts.Logger.Warn("tuidriver: stopping with undelivered messages", "count", len(c.pending))
	}
	return true
}

// quit types the quit sequence; c.keys is held.
func (c *Conversation) quit(ctx context.Context) error {
	if err := c.notAttached(ctx); err != nil {
		return err // not delayed: a person's typing can keep the screen busy
	}
	c.awaitIdleScreen(ctx)
	if err := c.live(); err != nil {
		return err // closed or exited during the wait: type nothing
	}
	for _, in := range c.p.Quit {
		if err := c.notAttached(ctx); err != nil {
			return err
		}
		if in.Text != "" {
			if err := c.host.SendText(ctx, c.opts.Session, in.Text); err != nil {
				return err
			}
		}
		if len(in.Keys) > 0 {
			if err := c.host.SendKeys(ctx, c.opts.Session, in.Keys...); err != nil {
				return err
			}
		}
	}
	return nil
}

// awaitIdleScreen waits, up to RenderTimeout, for the screen to show the
// idle prompt. A hook's turn end can come before the TUI has finished the
// turn (agy runs Stop with its turn still on screen), and the quit sequence
// is meant for the idle prompt: mid-turn, a TUI can read the same keys
// otherwise. Past the timeout the quit is typed anyway, and Stop's confirm
// or kill takes over. Like awaitRendered, it polls on the wall clock: a
// sub-second wait on the TUI's redraw.
func (c *Conversation) awaitIdleScreen(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, c.opts.RenderTimeout)
	defer cancel()
	tick := time.NewTicker(renderPoll)
	defer tick.Stop()
	for {
		screen, err := c.host.Capture(ctx, c.opts.Session)
		if err == nil && c.p.Markers.classify(screen) == screenIdle {
			return
		}
		select {
		case <-tick.C:
		case <-c.bg.Done():
			return // closed or exited
		case <-ctx.Done():
			c.opts.Logger.Info("tuidriver: quitting without an idle screen", "screen", driverkit.LastLine(screen))
			return
		}
	}
}

// kill ends the session and waits for the exit to be reported.
func (c *Conversation) kill(ctx context.Context) error {
	c.mu.Lock()
	if c.closing {
		// Close promised the session lives on, for Adopt.
		c.mu.Unlock()
		return ErrClosed
	}
	c.killed = true
	c.mu.Unlock()
	if err := c.host.Kill(ctx, c.opts.Session); err != nil && !errors.Is(err, sessionhost.ErrNoSession) {
		select {
		case <-c.exited:
			return nil
		default:
		}
		return err
	}
	select {
	case <-c.exited:
		return nil
	case <-c.bg.Done():
		return stopped(c.ended())
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close lets go of the session without ending it, as a daemon shutting down
// does: the session lives on for Adopt. Events closes with no Exited.
func (c *Conversation) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closing = true
		c.mu.Unlock()
		c.unroute()
		c.cancel()
		// Nothing waits on the consumer, so the watchers finish without
		// anyone reading, and what they emitted, an Exited among it, is
		// left to the consumer.
		c.wg.Wait()
		c.hooks.Wait()
		c.emitMu.Lock()
		if !c.eventsClosed {
			c.eventsClosed = true
			c.events.Close()
		}
		c.emitMu.Unlock()
	})
	return nil
}
