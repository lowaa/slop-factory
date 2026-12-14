package tuidriver

import (
	"context"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

// watchScreen polls the screen markers: the fallback for state the hooks
// don't report, such as a cancel on agy.
func (c *Conversation) watchScreen() {
	tick := c.opts.Clock.NewTicker(c.opts.PollInterval)
	defer tick.Stop()
	for {
		select {
		case <-c.bg.Done():
			return
		case <-tick.C():
			c.readScreen(c.bg)
		}
	}
}

func (c *Conversation) readScreen(ctx context.Context) {
	c.mu.Lock()
	gen := c.hookGen
	c.mu.Unlock()
	screen, err := c.host.Capture(ctx, c.opts.Session)
	if err != nil {
		return // the exit watcher reports a gone session
	}
	st := c.p.Markers.classify(screen)
	cancelled := c.p.Markers.interrupted(screen)
	if st == screenUnknown && cancelled {
		// A cancel can hide the idle footer (agy moves a queued message
		// into the prompt): the cancel itself says the turn is over.
		st = screenIdle
	}
	c.apply(func() []harness.Event {
		evs := c.unknownScreen(st, screen)
		// A hook during the read, or just before it, may not have reached
		// the screen yet: the hook is the better witness.
		if st == screenUnknown || c.hookGen != gen || c.opts.Clock.Now().Sub(c.lastHook) < c.opts.HookTrust {
			return evs
		}
		return append(evs, c.screenEvents(st, cancelled)...)
	})
	c.retryHeld()
}

// screenEvents applies what the screen shows to the turn state; c.mu is
// held.
func (c *Conversation) screenEvents(st screenState, cancelled bool) []harness.Event {
	switch st {
	case screenBusy:
		if !c.ready {
			return nil // start-up work (see HookCall.Events)
		}
		return c.turnStarted()
	case screenIdle:
		var evs []harness.Event
		if !c.ready && c.id != "" {
			evs = append(evs, c.markReady())
		}
		outcome := harness.TurnCompleted
		if c.interrupting || cancelled {
			outcome = harness.TurnInterrupted
		}
		return append(evs, c.turnEnded(outcome)...)
	}
	return nil
}

// retryHeld retries held messages once idle, on every screen poll: a
// flush that typed nothing (a person attached, tmux failed) leaves them for
// it, and an idle agent has no turn end to trigger another.
func (c *Conversation) retryHeld() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.turns.Running() && len(c.pending) > 0 {
		c.spawnFlush()
	}
}
