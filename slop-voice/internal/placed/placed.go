// Package placed keeps an engine process that has one model loaded, on the graphics card
// it was given or on the CPU, and nowhere else.
package placed

import (
	"context"
	"errors"

	"github.com/lowaa/slop-factory/slop-voice/internal/child"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/devices"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// Options are where an engine is.
type Options struct {
	// Dir has its programs.
	Dir string
	// Proc is /proc if blank.
	Proc string
	// Env is added to its environment, for tests.
	Env []string
}

// Transcription is an adapter whose models run here and transcribe.
func Transcription(load func(context.Context, *provider.Local) (provider.Provider, error)) *provider.Adapter {
	return &provider.Adapter{Info: config.AdapterInfo{Kinds: []config.Kind{config.Transcription}, Local: true}, Load: load}
}

// ErrNoCard means that the model isn't on the card it was to be on.
var ErrNoCard = errors.New("placed: not on the card it was given")

// Loading is a model being loaded by an engine process.
type Loading struct {
	done chan struct{}
	err  error
}

// Place is where a process is to have its model.
type Place struct {
	Pid int
	// Card is a PCI address, or "" for the CPU.
	Card string
	// Proc is /proc if blank.
	Proc string
}

// NewLoading is one that Run is still to be called on, once whatever stop needs is there.
func NewLoading() *Loading { return &Loading{done: make(chan struct{})} }

// Run runs load, which waits until the model is loaded, and then looks where it is. If
// either fails it calls stop, so that the next call starts another engine.
func (l *Loading) Run(at *Place, load func() error, stop func()) {
	err := load()
	if err == nil && devices.Holding(at.Proc, at.Pid) != at.Card {
		err = ErrNoCard
	}
	l.err = err
	close(l.done)
	if err != nil {
		stop()
	}
}

// Done is closed once the model is loaded, or failed to be.
func (l *Loading) Done() <-chan struct{} { return l.done }

// Loaded waits for that, and is nil if it is.
func (l *Loading) Loaded(ctx context.Context) error {
	select {
	case <-l.done:
		return l.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Engine is a process with a model.
type Engine interface {
	child.Instance
	Loaded(ctx context.Context) error
}

// Model is a profile's, in an engine that is started again after a crash. It is all of a
// provider but the work.
type Model[T Engine] struct {
	profile *config.Profile
	card    string
	kept    *child.Kept[T]
}

// New starts nothing yet: Ready does.
func New[T Engine](l *provider.Local, open func() (T, error)) *Model[T] {
	return &Model[T]{profile: l.Profile, card: l.Card, kept: child.Keep(open)}
}

// engine is the one that runs, with its model loaded.
func (m *Model[T]) engine(ctx context.Context) (T, error) {
	e, err := m.kept.Get()
	if err == nil {
		err = e.Loaded(ctx)
	}
	return e, m.failure(ctx, err)
}

// Use has the engine do work within the profile's timeout.
func (m *Model[T]) Use(ctx context.Context, work func(context.Context, T) error) error {
	ctx, cancel := context.WithTimeout(ctx, m.profile.Timeout)
	defer cancel()
	e, err := m.engine(ctx)
	if err != nil {
		return err
	}
	return m.failure(ctx, work(ctx, e))
}

func (m *Model[T]) failure(ctx context.Context, err error) error {
	switch {
	case err != nil && ctx.Err() != nil:
		err = ctx.Err() // whatever it broke
	case errors.Is(err, ErrNoCard):
		err = provider.NewError(m.profile, provider.ReasonDeviceUnavailable)
	}
	return provider.EngineFailure(m.profile, err)
}

// Card implements provider.Placed. An engine that runs elsewhere is refused.
func (m *Model[T]) Card() string { return m.card }

// Ready implements provider.Provider.
func (m *Model[T]) Ready(ctx context.Context) error {
	_, err := m.engine(ctx)
	return err
}

// Close implements provider.Provider.
func (m *Model[T]) Close() error {
	m.kept.Close()
	return nil
}
