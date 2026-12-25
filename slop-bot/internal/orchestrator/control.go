package orchestrator

import (
	"context"
	"errors"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/conversation"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const (
	QueueLimit = 8
	Send       = "send"
	Continue   = "continue"
	Steer      = "steer"
	Queue      = "queue"
	// Join is more of the request that a turn is working on or waits to
	// begin.
	Join = "join"
)

type Status struct {
	TurnID   int64
	CanSteer bool
	Queued   []int64
}

func (r *Runtime) activeTurn(id int64) *Turn {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active[id]
}

func (r *Runtime) Status(id int64) Status {
	t := r.activeTurn(id)
	if t == nil {
		return Status{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s := Status{TurnID: t.current, CanSteer: t.canSteer}
	for i := range t.joins.waiting { // no copy, as the event loop marks them sent
		s.Queued = append(s.Queued, t.joins.waiting[i].row.ID)
	}
	for _, q := range t.queue {
		for _, m := range q {
			s.Queued = append(s.Queued, m.ID)
		}
	}
	return s
}

func (r *Runtime) StopTurn(by ident.Principal, id, turnID int64) error {
	if by != ident.UserPrincipal() {
		return tickets.ErrNotPermitted
	}
	t := r.activeTurn(id)
	if t == nil {
		return conversation.ErrUnavailable
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if turnID <= 0 || turnID != t.current {
		return conversation.ErrUnavailable
	}
	t.cancel()
	return nil
}

func (r *Runtime) Direct(ctx context.Context, by ident.Principal, id int64, m *conversation.Send) error {
	if by != ident.UserPrincipal() {
		return tickets.ErrNotPermitted
	}
	if m.TurnID <= 0 || m.Role != "user" || (m.Action != Queue && m.Action != Steer && m.Action != Join) {
		return conversation.ErrInvalid
	}
	t := r.activeTurn(id)
	if t == nil {
		return conversation.ErrUnavailable
	}
	return t.direct(ctx, m)
}

// Only the event loop accepts follow-ups and advances the queue. A request
// racing a turn boundary must never land on the next prompt.
func (t *Turn) accept(c harness.Conversation, m *conversation.Send) error {
	if m.Action == Join {
		return t.join(m)
	}
	if m.TurnID != t.current {
		return conversation.ErrUnavailable
	}
	if m.Action == Steer && !t.canSteer {
		return ErrSteer
	}
	if m.Action == Queue && len(t.queue) >= QueueLimit {
		return ErrCapacity
	}
	refs, err := t.files.Plan(t.ctx, m.Artifacts)
	if err != nil {
		return err
	}
	request := *m
	request.Artifacts = refs
	row, inserted, err := t.history.Append(t.ctx, t.id, &request)
	if err != nil {
		return err
	}
	if !inserted {
		return ErrReplay
	}
	if m.Action == Steer {
		if err := t.send(c, row, nil); err != nil {
			return errors.Join(err, t.history.RecordSteerFailure(context.Background(), t.id, m))
		}
		return nil
	}
	t.mu.Lock()
	t.queue = append(t.queue, queued{row})
	t.mu.Unlock()
	t.history.Changes.Notify()
	return nil
}

func (t *Turn) advance() *conversation.Message {
	t.mu.Lock()
	defer t.mu.Unlock()
	var next *conversation.Message
	switch {
	case len(t.joins.waiting) > 0:
		// Nobody has them, and they come before what was asked separately.
		next = t.joins.take().prompt()
	case len(t.queue) > 0:
		next = t.queue[0].prompt()
		t.queue = t.queue[1:]
	default:
		return nil
	}
	t.current = next.ID
	t.canSteer = false
	t.history.Changes.Notify()
	return next
}

func (t *Turn) running(canSteer bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.canSteer = canSteer
	select {
	case <-t.started:
	default:
		close(t.started)
	}
	t.history.Changes.Notify()
}
