// Package onnx runs ONNX models in an engine process, slop-voice-onnx, which
// is started again if it crashes. engines/onnx.sh installs it.
package onnx

import (
	"context"
	"errors"
	"path/filepath"
	"sync"

	"github.com/lowaa/slop-factory/slop-voice/internal/child"
	"github.com/lowaa/slop-factory/slop-voice/internal/onnxhost"
)

// Program is the engine's file name.
const Program = "slop-voice-onnx"

var (
	// ErrNotInstalled means the engine's program isn't there.
	ErrNotInstalled = child.ErrNotInstalled
	// ErrCrashed means the engine ended in the middle of a call. The next
	// call starts it again.
	ErrCrashed = errors.New("onnx: the engine crashed")
	// ErrFailed is any other failure. The engine's own words are left behind
	// in it, as they could quote what it worked on.
	ErrFailed = errors.New("onnx: the engine couldn't do it")
	// ErrClosed means the engine or the session was closed.
	ErrClosed = child.ErrClosed
)

// Tensor and Model are what the engine takes.
type (
	Tensor = onnxhost.Tensor
	Model  = onnxhost.Model
)

// Options are where the engine is.
type Options struct {
	// Dir has the program, and ONNX Runtime beside it.
	Dir string
	// Env is added to its environment, for tests.
	Env []string
}

// Engine is one engine process. It can hold several models. Separate engines
// don't share a crash.
type Engine struct {
	kept *child.Kept[*link]

	mu       sync.Mutex
	last     uint64
	sessions map[*Session]struct{}
}

// New starts nothing yet: the first Load does.
func New(o *Options) *Engine {
	run := &child.Options{
		Path: filepath.Join(o.Dir, Program), Pipes: true,
		// The pinned ONNX Runtime doesn't report to Microsoft. Later ones do,
		// unless this is set before they start.
		Env: append([]string{"ORT_DISABLE_TELEMETRY=1"}, o.Env...),
	}
	return &Engine{
		kept:     child.Keep(func() (*link, error) { return connect(run) }),
		sessions: map[*Session]struct{}{},
	}
}

// Session is a model that is loaded, or will be again when it is next used
// after a crash. It can be used from several goroutines.
type Session struct {
	e     *Engine
	id    uint64
	model *Model

	// turn is held to use the rest. It isn't a mutex, as a load can take long
	// and whoever waits for it may be cancelled.
	turn   chan struct{}
	in     *link // where it is loaded
	closed bool
}

// Load loads m. ctx is for the loading alone.
func (e *Engine) Load(ctx context.Context, m *Model) (*Session, error) {
	e.mu.Lock()
	e.last++
	s := &Session{e: e, id: e.last, model: m, turn: make(chan struct{}, 1)}
	e.mu.Unlock()
	if _, err := s.loaded(ctx); err != nil {
		return nil, err
	}
	e.mu.Lock()
	e.sessions[s] = struct{}{}
	e.mu.Unlock()
	return s, nil
}

// Ready checks that the engine runs with all its models, and starts and
// loads what a crash took.
func (e *Engine) Ready(ctx context.Context) error {
	e.mu.Lock()
	all := make([]*Session, 0, len(e.sessions))
	for s := range e.sessions {
		all = append(all, s)
	}
	e.mu.Unlock()
	for _, s := range all {
		if _, err := s.loaded(ctx); err != nil {
			return err
		}
	}
	return nil
}

// Close ends the engine and its sessions.
func (e *Engine) Close() error {
	e.kept.Close()
	return nil
}

func (s *Session) loaded(ctx context.Context) (*link, error) {
	// Before the select, which picks at random between a free turn and a done
	// ctx: one that is over starts no engine and sends it nothing.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case s.turn <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-s.turn }()
	if s.closed {
		return nil, ErrClosed
	}
	l, err := s.e.kept.Get()
	if err != nil || s.in == l {
		return l, err
	}
	if _, err := l.call(ctx, &onnxhost.Request{Op: onnxhost.Load, Session: s.id, Model: s.model}); err != nil {
		if ctx.Err() != nil {
			// A load can't be cancelled, and would leave the model behind.
			l.Stop()
		}
		return nil, err
	}
	s.in = l
	return l, nil
}

// Run gives the model its inputs and answers with its outputs, both in the
// order of the Model's names. Once ctx is over it returns at once, and the
// engine stops soon after.
func (s *Session) Run(ctx context.Context, inputs ...*Tensor) ([]*Tensor, error) {
	l, err := s.loaded(ctx)
	if err != nil {
		return nil, err
	}
	q := &onnxhost.Request{Op: onnxhost.Run, Session: s.id}
	for _, t := range inputs {
		q.Inputs = append(q.Inputs, onnxhost.Pack(t))
	}
	a, err := l.call(ctx, q)
	for _, p := range q.Inputs {
		clear(p.Data)
	}
	if err != nil {
		return nil, err
	}
	// An engine installed before it knew of Inner answers without.
	if n := len(a.Outputs) - len(s.model.Outputs); n != 0 && n != len(s.model.Inner) {
		return nil, ErrFailed
	}
	outputs := make([]*Tensor, len(a.Outputs))
	for i, p := range a.Outputs {
		outputs[i] = p.Unpack()
	}
	return outputs, nil
}

// Close unloads the model, once its runs are done.
func (s *Session) Close() error {
	s.turn <- struct{}{}
	defer func() { <-s.turn }()
	if s.closed {
		return nil
	}
	s.closed = true
	s.e.mu.Lock()
	delete(s.e.sessions, s)
	s.e.mu.Unlock()
	_, err := s.in.call(context.Background(), &onnxhost.Request{Op: onnxhost.Close, Session: s.id})
	if errors.Is(err, ErrCrashed) {
		return nil // it is unloaded all right
	}
	return err
}
