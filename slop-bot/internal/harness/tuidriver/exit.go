package tuidriver

import (
	"errors"
	"fmt"
	"syscall"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/driverkit"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/sessionhost"
)

// watchExit reports the session's end: its process's death, or the session
// going away.
func (c *Conversation) watchExit() {
	for {
		st, err := c.host.Status(c.bg, c.opts.Session)
		switch {
		case c.bg.Err() != nil:
			return // closed: the session lives on without us
		case errors.Is(err, sessionhost.ErrNoSession) || errors.Is(err, sessionhost.ErrNoServer):
			c.finish(c.goneStatus(err))
			return
		case err != nil:
			// Not evidence the session is gone (tmux failed to run, say):
			// reporting an exit would have the core resume a conversation
			// that is still running.
			c.opts.Logger.Warn("tuidriver: reading the session's status", "err", err)
			c.backOff()
			continue
		case st.Dead:
			c.reportDeath(st)
			return
		}
		// It may return early (a signal kept from an earlier session of the
		// same name); the loop checks again.
		if err := c.host.WaitExit(c.bg, c.opts.Session); err != nil && c.bg.Err() == nil {
			c.opts.Logger.Warn("tuidriver: waiting for the session's exit", "err", err)
			c.backOff()
		}
	}
}

// backOff waits a poll interval, or until closed, before the exit watcher
// tries a failing call again.
func (c *Conversation) backOff() {
	select {
	case <-c.bg.Done():
	case <-c.opts.Clock.After(c.opts.PollInterval):
	}
}

func (c *Conversation) reportDeath(st *sessionhost.Status) {
	screen, _ := c.host.Capture(c.bg, c.opts.Session)
	var exitErr error
	if st.ExitStatus != 0 {
		exitErr = fmt.Errorf("%s exited with status %d: %s", c.p.Harness, st.ExitStatus, driverkit.LastLine(screen))
	}
	// Said before the dead pane goes: removing it ends a joined person's
	// tmux client, whose hand-back must find the session gone. The exit
	// itself is reported after, so a resume can't start a session of the
	// same name while the dead one is still there.
	c.markGone()
	// The dead pane was kept only for its status.
	if err := c.host.Kill(c.bg, c.opts.Session); err != nil && !errors.Is(err, sessionhost.ErrNoSession) {
		c.opts.Logger.Warn("tuidriver: removing the dead session", "err", err)
	}
	c.finish(st.ExitStatus, exitErr)
}

func (c *Conversation) goneStatus(err error) (int, error) {
	c.mu.Lock()
	killed := c.killed
	c.mu.Unlock()
	// kill-session hangs the pane up.
	code := 128 + int(syscall.SIGHUP)
	if killed {
		return code, fmt.Errorf("%s session killed", c.p.Harness)
	}
	return code, fmt.Errorf("%s session went away: %w", c.p.Harness, err)
}

// finish reports the exit, last, and closes Events.
func (c *Conversation) finish(code int, exitErr error) {
	c.finishOnce.Do(func() {
		// Before the exit is published: a joined person's client can end,
		// and their hand-back arrive, as soon as it is.
		c.markGone()
		c.unroute()
		c.emitMu.Lock()
		c.mu.Lock()
		if c.inTurn {
			c.inTurn = false
			close(c.settled)
		}
		c.announced = false
		c.exitErr = exitErr
		c.gone = true
		// A hook still answering may carry messages to a harness that has
		// gone: they are pending again, for Undelivered.
		for inj := range c.injecting {
			c.pending = append(inj.taken, c.pending...)
			delete(c.injecting, inj)
		}
		c.mu.Unlock()
		if !c.eventsClosed {
			c.events.Push(harness.Event{Kind: harness.Exited, At: c.opts.Clock.Now(), ExitCode: code, Err: exitErr})
			c.eventsClosed = true
			c.events.Close()
		}
		c.emitMu.Unlock()
		close(c.exited)
		c.cancel()
	})
}

// Exited is closed once the session has gone and Events has closed.
func (c *Conversation) Exited() <-chan struct{} { return c.exited }

// Gone is closed once the session is known to have gone, before its Exited
// event is pushed: a person's tmux client can end, and their hand-back
// arrive, in between.
func (c *Conversation) Gone() <-chan struct{} { return c.goneCh }

func (c *Conversation) markGone() { c.goneOnce.Do(func() { close(c.goneCh) }) }
