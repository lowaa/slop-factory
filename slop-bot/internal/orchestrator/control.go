package orchestrator

import (
	"context"
	"errors"

	"github.com/lowaa/slop-factory/slop-bot/internal/conversation"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const (
	QueueLimit = 8
	Send       = "send"
	Continue   = "continue"
	Steer      = "steer"
	Queue      = "queue"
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
	for _, m := range t.queue {
		s.Queued = append(s.Queued, m.ID)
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
	if m.TurnID <= 0 || m.Role != "user" || (m.Action != Queue && m.Action != Steer) {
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
	t.queue = append(t.queue, row)
	t.mu.Unlock()
	t.history.Changes.Notify()
	return nil
}

func (t *Turn) advance() *conversation.Message {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.queue) == 0 {
		return nil
	}
	next := t.queue[0]
	t.queue = t.queue[1:]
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
