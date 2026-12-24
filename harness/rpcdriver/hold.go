package rpcdriver

import (
	"context"

	"github.com/lowaa/slop-factory/harness"
)

// The messages a codec holds (Wire.Hold) are the conversation's: Send took
// them, so the core has them marked delivered, and they must reach the
// harness, or be Undelivered when it exits. The conversation sends them
// again, through Codec.Send and in the order they were held:
//   - when the codec says the harness can take them (Wire.Retry);
//   - when a turn ends, keeping a turn open for them, so a graceful Stop
//     waits for what they start. A completed turn's end is held back, and
//     the turn they start continues it: the core would otherwise settle the
//     agent (a nudge, say) between the two. A failed turn's end goes out,
//     as the core acts on it. After a plan rejection only the next Send
//     may resume work. An interrupted turn takes them on only if a
//     Send came after the interrupt ("stop, do this instead"): otherwise
//     they wait, as an interrupt never restarts the agent;
//   - ahead of the next Send's own message.

// bridge is a turn kept open, or opened, for resent messages.
type bridge struct {
	// end is the held-back end of the turn kept open, or nil for a turn
	// opened unannounced, which ends quietly.
	end *harness.Event
	// resent are the messages sent into it whose fate isn't known. One the
	// codec holds again leaves; once none is left, no run will end the
	// turn, so the conversation does.
	resent map[*harness.Message]bool
}

// hold implements notes.
func (c *Conversation) hold(msg *harness.Message) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.held = append(c.held, msg)
	c.settleResent(msg)
}

// retry implements notes: the resend is made once the line is applied
// (dispatch), as the codec is mid-Decode.
func (c *Conversation) retry() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.retrying = true
}

// settleResent takes msgs out of the bridge's resent, ending the bridged
// turn once none is left. mu is held.
func (c *Conversation) settleResent(msgs ...*harness.Message) {
	b := c.bridge
	if b == nil {
		return
	}
	for _, m := range msgs {
		delete(b.resent, m)
	}
	if len(b.resent) > 0 {
		return
	}
	c.bridge = nil
	if _, announced := c.turns.End(); announced && b.end != nil {
		c.events.Push(*b.end)
	}
}

// ended applies a turn end the codec reported, returning the events it
// makes and whether held messages are to be resent. mu is held.
func (c *Conversation) ended(ev *harness.Event) (out []harness.Event, resend bool) {
	c.failureWait = ev.Outcome == harness.TurnFailed && ev.Cause.Waits()
	held := len(c.held) > 0 && !c.failureWait
	late := c.late
	c.bridge, c.interrupted, c.late = nil, false, false
	if held && ev.Outcome == harness.TurnCompleted && c.turns.Announced() {
		end := *ev
		c.bridge = &bridge{end: &end, resent: map[*harness.Message]bool{}}
		return nil, true
	}
	if _, announced := c.turns.End(); !announced {
		out = append(out, harness.Event{Kind: harness.TurnStarted, At: ev.At})
	}
	out = append(out, *ev)
	if held && (ev.Outcome != harness.TurnInterrupted || late) {
		c.turns.Feed()
		c.bridge = &bridge{resent: map[*harness.Message]bool{}}
		resend = true
	}
	return out, resend
}

// takeHeld takes the held messages to send, recording them as the bridge's
// if one is open. mu is held.
func (c *Conversation) takeHeld() []*harness.Message {
	held := c.held
	c.held = nil
	c.track(held...)
	return held
}

// track records msgs, about to be sent, as the open bridge's. mu is held.
func (c *Conversation) track(msgs ...*harness.Message) {
	if c.bridge == nil {
		return
	}
	for _, m := range msgs {
		c.bridge.resent[m] = true
	}
}

// resend sends the held messages again, opening a turn for them if none
// runs, as a Send would. It runs on dispatch, between lines.
func (c *Conversation) resend() {
	c.sendOrder.Lock()
	defer c.sendOrder.Unlock()
	c.mu.Lock()
	if len(c.held) == 0 {
		c.mu.Unlock()
		return
	}
	mid := c.turns.Running()
	if !mid {
		c.bridge = &bridge{resent: map[*harness.Message]bool{}}
	}
	c.turns.Feed()
	held := c.takeHeld()
	c.mu.Unlock()
	if err := c.sendHeld(held, mid); err != nil {
		// Only a harness that has gone fails a write, and its exit will be
		// reported; the messages stay held, Undelivered.
		c.opts.Logger.Warn("rpcdriver: resending a held message", "harness", c.opts.Harness, "err", err)
	}
}

// sendHeld hands msgs to the codec in order. On a failure the rest are held
// again, ahead of anything held since. sendOrder is held.
func (c *Conversation) sendHeld(msgs []*harness.Message, mid bool) error {
	for i, m := range msgs {
		if err := c.opts.Codec.Send(context.Background(), c.wire, m, mid); err != nil {
			c.mu.Lock()
			c.held = append(append([]*harness.Message(nil), msgs[i:]...), c.held...)
			c.settleResent(msgs[i:]...)
			c.mu.Unlock()
			return err
		}
	}
	return nil
}

// Undelivered implements harness.Conversation: the messages held, and those
// whose lines never reached the harness's stdin whole.
func (c *Conversation) Undelivered() []*harness.Message {
	c.mu.Lock()
	out := append([]*harness.Message(nil), c.held...)
	carried := c.carried
	c.mu.Unlock()
	seen := map[*harness.Message]bool{}
	for _, m := range out {
		seen[m] = true
	}
	for _, m := range c.wire.unwritten() {
		if !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	// A successful handoff carries the codec's unanswered prompts to the
	// adopter, which re-arms their timers; only a session that ends here
	// needs them sent again.
	if !carried {
		if u, ok := c.opts.Codec.(Unanswered); ok {
			for _, m := range u.Unanswered() {
				if !seen[m] {
					seen[m] = true
					out = append(out, m)
				}
			}
		}
	}
	return out
}
