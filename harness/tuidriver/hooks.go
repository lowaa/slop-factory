package tuidriver

import (
	"context"
	"fmt"

	"github.com/lowaa/slop-factory/harness"
)

// hook handles one hook invocation, routed from the HookHub.
func (c *Conversation) hook(ctx context.Context, event string, payload []byte) ([]byte, error) {
	call, err := c.p.ParseHook(event, payload)
	if err != nil {
		// Still answer: a harness may read no answer as a refusal.
		c.opts.Logger.Warn("tuidriver: unreadable hook payload", "event", event, "err", err)
		c.apply(func() []harness.Event { return c.drift.Count(fmt.Sprintf("hook %s (%v)", event, err)) })
		call = &HookCall{}
	}
	call.Event = event
	if !c.enterHook() {
		return c.answer(ctx, call, nil)
	}
	defer c.hooks.Done()
	inj := c.takeHook(call)
	// Also retries a tag that failed before.
	c.recordID(ctx)
	reply, err := c.answer(ctx, call, inj.msgs())
	c.settleInjection(inj, err)
	return reply, err
}

// injection is the held messages one hook's reply carries, from when the
// hook takes them until it has answered: an exit meanwhile (finish) puts
// them back in pending, for Undelivered, as the reply may never reach the
// harness. Nil for a hook that took none.
type injection struct{ taken []*harness.Message }

func (i *injection) msgs() []*harness.Message {
	if i == nil {
		return nil
	}
	return i.taken
}

// settleInjection ends inj's time in flight: a reply that failed to encode
// holds its messages again, unless the exit already has.
func (c *Conversation) settleInjection(inj *injection, err error) {
	if inj == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.injecting[inj] {
		return // finish took them back
	}
	delete(c.injecting, inj)
	if err != nil {
		// Not delivered: hold them again. A turn end this hook would have
		// continued is then left to the screen to report.
		c.pending = append(inj.taken, c.pending...)
	}
}

// enterHook counts a hook in flight, which Close waits for, unless Close
// has begun: then the hook is only answered (the guard still decides a
// tool call), as Close lets go of the session, so nothing may change or
// write to it after, a tag write's retry included. On true, the caller
// calls c.hooks.Done.
func (c *Conversation) enterHook() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closing {
		return false
	}
	c.hooks.Add(1)
	return true
}

// takeHook applies a hook's news to the state, and returns the held
// messages its reply is to inject, in flight until settleInjection.
func (c *Conversation) takeHook(call *HookCall) *injection {
	var inj *injection
	c.apply(func() []harness.Event {
		c.hookGen++
		c.lastHook = c.opts.Clock.Now()
		if call.ConversationID != "" {
			c.id = call.ConversationID
		}
		if call.Submitted {
			c.signalSubmitted()
		}
		// Not into a turn being cancelled: kept going, it would carry the
		// message past the cancel, which then cancels it too.
		if call.Inject == InjectTurnEnd {
			c.dropExpired()
		}
		cancelling := call.Inject == InjectTurnEnd && c.interrupting
		if c.p.Injects && call.Inject != InjectNone && !c.quitting && !cancelling && len(c.pending) > 0 {
			inj = &injection{taken: c.pending}
			c.pending = nil
			if c.injecting == nil {
				c.injecting = map[*injection]bool{}
			}
			c.injecting[inj] = true
		}
		evs := c.hookEvents(call, inj != nil)
		if inj != nil && c.turns.Running() {
			c.turns.Feed()
		}
		return evs
	})
	return inj
}

// answer is a hook's reply: the guard's refusal of a tool call, or the
// profile's reply carrying inject.
func (c *Conversation) answer(ctx context.Context, call *HookCall, inject []*harness.Message) ([]byte, error) {
	if refusal, refused := c.guard(ctx, call); refused {
		return refusal, nil // a pre-tool hook carries no messages
	}
	return c.p.Reply(call, inject)
}

// guard puts a pre-tool hook's tool call to the Gate, and returns the
// profile's refusal if it says no.
func (c *Conversation) guard(ctx context.Context, call *HookCall) ([]byte, bool) {
	if call.Tool == nil || c.p.Deny == nil || c.opts.Gate == nil {
		return nil, false
	}
	v := c.opts.Gate.Check(ctx, harness.CallerFrom(ctx), call.Tool)
	if v.Allow {
		return nil, false
	}
	return c.p.Deny(v.Reason), true
}

// hookEvents applies a hook's events to the turn state; c.mu is held.
func (c *Conversation) hookEvents(call *HookCall, injected bool) []harness.Event {
	var evs []harness.Event
	for _, ev := range call.Events {
		if !c.ready && ev.Kind != harness.Ready {
			continue // start-up work (see HookCall.Events)
		}
		switch ev.Kind {
		case harness.Ready:
			if c.id == "" {
				c.opts.Logger.Warn("tuidriver: ready without a conversation id", "event", call.Event)
				continue
			}
			if !c.ready {
				evs = append(evs, c.markReady())
			}
		case harness.TurnStarted:
			evs = append(evs, c.turnStarted()...)
		case harness.TurnEnded:
			if call.Inject == InjectTurnEnd && injected {
				continue // the reply keeps the turn going
			}
			evs = append(evs, c.turnEnded(ev.Outcome)...)
		default:
			switch ev.Kind {
			case harness.ToolStarted:
				c.toolOpen = true
				c.endUnknownStretch()
			case harness.ToolEnded:
				c.toolOpen = false
				c.endUnknownStretch()
			}
			evs = append(evs, ev)
		}
	}
	return evs
}
