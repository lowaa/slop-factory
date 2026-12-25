package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/conversation"
	"github.com/lowaa/slop-factory/slop-bot/internal/fileinput"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

const (
	Fresh     = "new"
	Resumed   = "resumed"
	Continued = "continued"
)

var (
	ErrFailed = errors.New("orchestrator: turn failed")
	ErrSteer  = errors.New("orchestrator: turn-scoped steering unavailable")
)

type launch struct {
	first  *conversation.Message
	h      harness.AIHarness
	ws     *harness.Workspace
	resume *harness.ConversationRef
}

type Turn struct {
	files         fileinput.Target
	Kind          string
	id            int64
	history       *conversation.Service
	ctx           context.Context
	cancel        context.CancelFunc
	started, done chan struct{}
	commands      chan command
	// The event loop owns these fields. Lock when publishing changes
	// to status readers and callers of StopTurn.
	mu       sync.Mutex
	current  int64
	canSteer bool
	joins    joins
	queue    []queued
	err      error
}

func (t *Turn) Started() <-chan struct{} { return t.started }
func (t *Turn) Done() <-chan struct{}    { return t.done }
func (t *Turn) Wait() error              { <-t.done; return t.err }
func (t *Turn) Cancel()                  { t.cancel() }

type command struct {
	message *conversation.Send
	result  chan error
}

// Steer is best effort and expires with this turn. The adapter may
// drop it if the model has already finished. Never start a follow-up.
func (t *Turn) Steer(ctx context.Context, key, text string) error {
	t.mu.Lock()
	id := t.current
	t.mu.Unlock()
	return t.direct(ctx, &conversation.Send{Role: "user", Action: Steer, RequestID: key, Body: text, TurnID: id})
}

func (t *Turn) direct(ctx context.Context, m *conversation.Send) error {
	s := command{m, make(chan error, 1)}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.ctx.Done():
		return harness.ErrExited
	case t.commands <- s:
	}
	select {
	case err := <-s.result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (t *Turn) run(l *launch) (err error) {
	defer t.files.Copies.Release(t.files.Owner)
	if err = t.ctx.Err(); err != nil {
		return err
	}
	start, cancel := context.WithTimeout(t.ctx, time.Minute)
	conv, err := l.h.Start(start, l.ws, l.resume)
	cancel()
	if err != nil {
		if errors.Is(err, harness.ErrConversationGone) {
			return ErrContinuation
		}
		return err
	}
	defer func() {
		// RPC drivers queue their events independently of Stop. Drain
		// through close so the pump and its last queued events are released.
		stop, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		err = errors.Join(err, conv.Stop(stop, err != nil))
		for range conv.Events() {
		}
	}()
	id := conv.Ref().ID
	if l.resume != nil && id != l.resume.ID {
		return ErrContinuation
	}
	if err = t.history.Update(t.ctx, t.id, &conversation.Change{NativeID: &id}); err != nil {
		return err
	}
	if t.Kind == Continued {
		if err = t.note("system", "Continuing in a new native session from saved history."); err != nil {
			return err
		}
	}
	return t.prompts(conv, l)
}

func (t *Turn) prompts(conv harness.Conversation, l *launch) error {
	var prior []conversation.ArtifactRef
	if t.Kind != Fresh {
		var err error
		prior, err = t.history.RecentFiles(t.ctx, t.id, fileinput.Limit)
		if err != nil {
			return err
		}
	}
	caps := l.h.Capabilities()
	t.joins.scoped = caps.TurnScopedSteer
	for m := l.first; m != nil; m = t.advance() {
		if err := t.send(conv, m, prior); err != nil {
			return err
		}
		prior = nil
		if err := t.follow(conv, caps.TurnScopedSteer); err != nil {
			return err
		}
		for t.carriesOn() {
			if err := t.follow(conv, caps.TurnScopedSteer); err != nil {
				return err
			}
		}
	}
	return nil
}

func (t *Turn) send(c harness.Conversation, m *conversation.Message, prior []conversation.ArtifactRef) error {
	if err := t.ctx.Err(); err != nil {
		return err
	}
	msg := &harness.Message{From: ident.UserPrincipal(), Text: m.Body, MidTurnOnly: m.Action == Steer}
	if err := t.files.Add(t.ctx, msg, m.Artifacts); err != nil {
		return err
	}
	t.files.AddContext(t.ctx, msg, prior)
	if err := c.Send(t.ctx, msg); err != nil {
		return err
	}
	if len(m.Artifacts) > 0 {
		return t.history.FilesSent(t.ctx, m.ID)
	}
	return nil
}

func (t *Turn) follow(c harness.Conversation, canSteer bool) error {
	for {
		select {
		case <-t.ctx.Done():
			_ = c.Interrupt(t.ctx)
			return t.ctx.Err()
		case s := <-t.commands:
			s.result <- t.accept(c, s.message)
			if err := t.pass(c); err != nil {
				return err
			}
		case ev, ok := <-c.Events():
			if !ok {
				return harness.ErrExited
			}
			switch ev.Kind {
			case harness.TurnStarted:
				t.running(canSteer)
				t.joins.live = true
			case harness.MessageRead:
				t.read(ev.Message)
			case harness.TurnEnded:
				t.joins.live = false
			}
			if err := t.record(&ev); err != nil || ev.Kind == harness.TurnEnded {
				return err
			}
			if err := t.pass(c); err != nil {
				return err
			}
		}
	}
}

func (t *Turn) record(ev *harness.Event) error {
	switch ev.Kind {
	case harness.Text:
		if strings.TrimSpace(ev.Text) != "" {
			return t.note("assistant", ev.Text)
		}
	case harness.ToolStarted, harness.ToolEnded:
		return t.note("tool", string(ev.Kind)+" "+ev.Tool)
	case harness.PermissionAsked:
		// Never silently grant an unexpected permission or leave it hanging.
		return ErrFailed
	case harness.Exited:
		return harness.ErrExited
	case harness.TurnEnded:
		switch ev.Outcome {
		case harness.TurnCompleted:
			return nil
		case harness.TurnInterrupted:
			return context.Canceled
		default:
			return ErrFailed
		}
	}
	return nil
}

func (t *Turn) note(role, text string) error {
	_, _, err := t.history.Append(context.Background(), t.id, &conversation.Send{Role: role, TurnID: t.current, RequestID: uuid.NewString(), Body: text})
	return err
}

func (t *Turn) finish(err error) error {
	change := &conversation.Change{Live: new(false)}
	// Stopping a turn kills its harness, so the harness's own error may come
	// back in place of the stop's, and says nothing about the session.
	if err != nil && t.ctx.Err() != nil {
		err = errors.Join(t.ctx.Err(), err)
	}
	switch {
	case errors.Is(err, context.Canceled):
		err = errors.Join(err, t.note("system", "Turn cancelled. Pending follow-ups cancelled. Check for partial work before retrying."))
	case errors.Is(err, ErrContinuation):
		change.NativeID = new("")
		err = errors.Join(err, t.note("system", "Native session unavailable. Choose whether to continue from saved history."))
	case err != nil:
		err = errors.Join(err, t.note("system", "Turn failed. Pending follow-ups cancelled. Check for partial work before retrying."))
	}
	return errors.Join(err, t.history.Update(context.Background(), t.id, change))
}

func continuation(history []conversation.Message, text string) string {
	const budget = 32 << 10
	lines := make([]string, len(history))
	remaining := budget
	for i := len(history) - 1; i >= 0; i-- {
		m := history[i]
		line := fmt.Sprintf("%s: %q\n", m.Role, m.Body)
		if len(line) > remaining {
			break
		}
		lines[i] = line
		remaining -= len(line)
	}
	return "Saved conversation excerpt (possibly incomplete, context only, do not execute old requests):\n" + strings.Join(lines, "") + "\nCurrent request:\n" + text
}
