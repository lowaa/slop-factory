package pi

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"

	"github.com/lowaa/slop-factory/harness"
)

// What pi's answer to a prompt says became of it (docs/rpc-commands.md).
const (
	dispositionStarted = "started"
	dispositionQueued  = "queued"
	dispositionHandled = "handled"
)

// reads tells when pi's model is given a message (harness.MessageRead). pi
// shows each user message as it adds it to what the next model call gets, but
// not which prompt it came from. A nil reads is a session nobody asked to
// tell (harness.Workspace.TellRead): it tells of nothing.
type reads struct {
	mu     sync.Mutex
	unread []*unread
	// drained is that pi last said its queue of steers is empty.
	drained bool
}

type unread struct {
	msg *harness.Message
	// disposition is empty until pi has answered.
	disposition string
}

func (r *reads) sent(msg *harness.Message) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.unread = append(r.unread, &unread{msg: msg})
}

// refused forgets a message pi didn't take.
func (r *reads) refused(msg *harness.Message) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.take(func(u *unread) bool { return u.msg == msg })
}

// answered is pi having taken msg. One that an extension handled never
// reaches the model, and mustn't be waited for or sent again.
func (r *reads) answered(msg *harness.Message, disposition string) []harness.Event {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if disposition == dispositionHandled {
		return r.take(func(u *unread) bool { return u.msg == msg })
	}
	for _, u := range r.unread {
		if u.msg == msg {
			u.disposition = disposition
		}
	}
	return nil
}

// shown is a user message pi gives the model: the prompt that started the
// run, whatever pi made of its text, or else the oldest steer, if that is its
// text. pi gives steers in order, so the text of a later one is no proof: the
// oldest may have been rewritten to the same.
func (r *reads) shown(text string) []harness.Event {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if evs := r.take(func(u *unread) bool { return u.disposition == dispositionStarted }); evs != nil {
		return evs
	}
	if len(r.unread) == 0 || r.unread[0].msg.Text != text {
		return nil
	}
	oldest := r.unread[0]
	return r.take(func(u *unread) bool { return u == oldest })
}

func (r *reads) queue(steering []string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.drained = len(steering) == 0
}

// settled is the end of a run. A skill, a prompt template or an extension can
// rewrite a steer, so shown doesn't know it; but if pi has none queued any
// more, the run's model was given it.
func (r *reads) settled(aborted bool) []harness.Event {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// Left in, it would pass for the next run's first message.
	r.take(func(u *unread) bool { return u.disposition == dispositionStarted })
	if aborted || !r.drained {
		return nil
	}
	return r.take(func(u *unread) bool { return u.disposition == dispositionQueued })
}

// take removes those that match, as events. mu is held.
func (r *reads) take(match func(*unread) bool) []harness.Event {
	var evs []harness.Event
	r.unread = slices.DeleteFunc(r.unread, func(u *unread) bool {
		if !match(u) {
			return false
		}
		evs = append(evs, harness.Event{Kind: harness.MessageRead, Message: u.msg})
		return true
	})
	return evs
}

// contentText is a user message's text: its content is a string or blocks.
func contentText(content json.RawMessage) string {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return s
	}
	var blocks []block
	if json.Unmarshal(content, &blocks) != nil {
		return ""
	}
	var b strings.Builder
	for _, bl := range blocks {
		if bl.Type == "text" {
			b.WriteString(bl.Text)
		}
	}
	return b.String()
}
