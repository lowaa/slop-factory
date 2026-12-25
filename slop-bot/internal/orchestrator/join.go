package orchestrator

import (
	"slices"
	"strings"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/conversation"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// queued is a prompt that waits for its turn, with what has joined it since.
type queued []*conversation.Message

// prompt is all of it as one message, under the first one's ID.
func (q queued) prompt() *conversation.Message {
	whole := *q[0]
	texts := make([]string, len(q))
	for i, m := range q {
		texts[i] = m.Body
	}
	whole.Body = strings.Join(texts, " ")
	return &whole
}

type joined struct {
	row *conversation.Message
	// sent is nil until the harness has it.
	sent *harness.Message
}

// joins are the messages that joined the running turn and that its model
// isn't known to have read. Only then is one forgotten: a harness may drop a
// message, or keep it for a turn of its own, if the turn ends first.
type joins struct {
	// Status reads it under the Turn's lock. The rest is the event loop's.
	waiting []joined
	// tells is that this session has said when a message was read. An older
	// harness doesn't, and then a message is safe only as a turn of its own.
	tells bool
	// live is that the turn has started and not ended.
	live bool
	// scoped is Capabilities.TurnScopedSteer: what the turn didn't read is
	// dropped. Otherwise the harness begins a turn with it.
	scoped bool
}

func (j *joins) take() queued {
	rows := make(queued, len(j.waiting))
	for i, w := range j.waiting {
		rows[i] = w.row
	}
	j.waiting = nil
	return rows
}

// join stores m with the prompt it adds to.
func (t *Turn) join(m *conversation.Send) error {
	at := slices.IndexFunc(t.queue, func(q queued) bool { return q[0].ID == m.TurnID })
	count := len(t.joins.waiting)
	switch {
	case m.TurnID == t.current:
	case at < 0:
		return conversation.ErrUnavailable
	default:
		count = len(t.queue[at])
	}
	if count >= QueueLimit {
		return ErrCapacity
	}
	row, inserted, err := t.history.Append(t.ctx, t.id, m)
	if err != nil {
		return err
	}
	if !inserted {
		return ErrReplay
	}
	t.mu.Lock()
	if m.TurnID == t.current {
		t.joins.waiting = append(t.joins.waiting, joined{row: row})
	} else {
		t.queue[at] = append(t.queue[at], row)
	}
	t.mu.Unlock()
	t.history.Changes.Notify()
	return nil
}

// pass gives the running turn what has joined it, once it is certain that the
// harness will say so when the model reads it.
func (t *Turn) pass(c harness.Conversation) error {
	if !t.joins.live || !t.joins.tells {
		return nil
	}
	for i := range t.joins.waiting {
		j := &t.joins.waiting[i]
		if j.sent != nil {
			continue
		}
		j.sent = &harness.Message{From: ident.UserPrincipal(), Text: j.row.Body, MidTurnOnly: t.joins.scoped}
		if err := c.Send(t.ctx, j.sent); err != nil {
			return err
		}
	}
	return nil
}

func (t *Turn) read(m *harness.Message) {
	t.joins.tells = true
	t.mu.Lock()
	defer t.mu.Unlock()
	t.joins.waiting = slices.DeleteFunc(t.joins.waiting, func(j joined) bool { return j.sent == m })
	t.history.Changes.Notify()
}

// carriesOn is asked at a turn's end, and reports whether the harness begins
// another by itself, with a message that came too late for this one. That is
// then the current turn, under the message's ID.
func (t *Turn) carriesOn() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.joins.scoped || len(t.joins.waiting) == 0 || t.joins.waiting[0].sent == nil {
		return false
	}
	t.current = t.joins.waiting[0].row.ID
	t.canSteer = false
	t.history.Changes.Notify()
	return true
}
