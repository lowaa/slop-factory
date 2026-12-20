package orchestrator

import (
	"context"
	"errors"
	"sync"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/conversation"
	"github.com/lowaa/slop-factory/slop-bot/internal/fileinput"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const Capacity = 2

var (
	ErrCapacity     = errors.New("orchestrator: all slots occupied")
	ErrStopped      = errors.New("orchestrator: shutting down")
	ErrReplay       = errors.New("orchestrator: prompt already recorded")
	ErrContinuation = errors.New("orchestrator: explicitly continue from saved history")
)

type Options struct {
	Files     fileinput.Target
	History   *conversation.Service
	Current   func() *config.Config
	Driver    func(string, *config.HarnessConfig) harness.AIHarness
	Ticket    func(context.Context, ident.TicketID) (*tickets.Ticket, error)
	Worktrees *worktree.Manager
	Git       worktree.Runner
	CLI       string
}

type Runtime struct {
	opts    *Options
	mu      sync.Mutex
	active  map[int64]*Turn
	stopped bool
	exited  chan struct{}
}

func New(opts *Options) *Runtime {
	return &Runtime{opts: opts, active: make(map[int64]*Turn), exited: make(chan struct{})}
}

type Prompt struct {
	Artifacts       []conversation.ArtifactRef
	ConversationID  int64
	RequestID, Text string
	Continue        bool
}

// Submit uses ctx only through admission. A disconnected reader must
// never interrupt accepted work. Keep the returned handle for control
// of this particular turn, even if another starts in the same chat.
func (r *Runtime) Submit(ctx context.Context, by ident.Principal, p Prompt) (*Turn, error) {
	if by != ident.UserPrincipal() {
		return nil, tickets.ErrNotPermitted
	}
	t, err := r.reserve(p.ConversationID)
	if err != nil {
		return nil, err
	}
	admit, cancel := context.WithCancel(ctx)
	defer cancel()
	unlink := context.AfterFunc(t.ctx, cancel)
	defer unlink()
	l, err := r.admit(admit, t, p)
	if err != nil {
		r.release(t, err)
		return nil, err
	}
	go func() {
		err := t.run(l)
		r.release(t, t.finish(err))
	}()
	return t, nil
}

func (r *Runtime) admit(ctx context.Context, t *Turn, p Prompt) (*launch, error) {
	c, err := r.opts.History.Get(ctx, t.id)
	if err != nil {
		return nil, err
	}
	l, err := r.prepare(ctx, c)
	if err != nil {
		return nil, err
	}
	t.files = r.fileTarget(c, l)
	refs, err := t.files.Plan(ctx, p.Artifacts)
	if err != nil {
		return nil, err
	}
	text := p.Text
	if c.NativeID != "" && !p.Continue {
		t.Kind = Resumed
		l.resume = &harness.ConversationRef{ID: c.NativeID, Harness: l.h.Name(), Driver: l.h.Driver()}
	} else {
		prior, err := r.opts.History.Excerpt(ctx, t.id)
		if err != nil {
			return nil, err
		}
		switch {
		case p.Continue && len(prior) > 0:
			t.Kind = Continued
			text = continuation(prior, p.Text)
		case p.Continue:
			return nil, conversation.ErrInvalid
		case len(prior) > 0:
			return nil, ErrContinuation
		default:
			t.Kind = Fresh
		}
	}
	action := Send
	if p.Continue {
		action = Continue
	}
	row, inserted, err := r.opts.History.BeginTurn(ctx, c, &conversation.Send{Role: "user", Action: action, RequestID: p.RequestID, Body: p.Text, Artifacts: refs})
	if err != nil {
		return nil, err
	}
	if !inserted {
		return nil, ErrReplay
	}
	t.mu.Lock()
	t.current = row.ID
	l.first = row
	l.first.Body = text
	t.mu.Unlock()
	t.history.Changes.Notify()
	return l, nil
}

func (r *Runtime) fileTarget(c *conversation.Conversation, l *launch) fileinput.Target {
	target := r.opts.Files
	target.Caps = l.h.Capabilities().Files
	target.Owner = string(l.ws.Agent)
	switch c.Scope {
	case conversation.Ticket:
		target.Ticket = c.Target
	case conversation.Repository:
		target.Repo = c.Target
	}
	return target
}

func (r *Runtime) reserve(id int64) (*Turn, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.stopped:
		return nil, ErrStopped
	case r.active[id] != nil:
		return nil, conversation.ErrUnavailable
	case len(r.active) >= Capacity:
		return nil, ErrCapacity
	}
	ctx, cancel := context.WithCancel(context.Background())
	t := &Turn{id: id, ctx: ctx, cancel: cancel, history: r.opts.History, done: make(chan struct{}), started: make(chan struct{}), commands: make(chan command)}
	r.active[id] = t
	return t, nil
}

func (r *Runtime) release(t *Turn, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t.cancel()
	t.err = err
	delete(r.active, t.id)
	t.history.Changes.Notify()
	close(t.done)
	if r.stopped && len(r.active) == 0 {
		close(r.exited)
	}
}

func (r *Runtime) Stop(ctx context.Context) error {
	r.mu.Lock()
	if !r.stopped {
		r.stopped = true
		for _, t := range r.active {
			t.cancel()
		}
		if len(r.active) == 0 {
			close(r.exited)
		}
	}
	r.mu.Unlock()
	select {
	case <-r.exited:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Runtime) Exited() <-chan struct{} { return r.exited }

func (r *Runtime) Name() string                    { return "orchestrators" }
func (r *Runtime) Start(ctx context.Context) error { return r.opts.History.RecoverTurns(ctx) }
