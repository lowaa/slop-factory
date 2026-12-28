// Package transcribecpp transcribes with transcribe.cpp, which runs models of many
// makers, in a child that only this process can reach. engines/transcribe.sh installs it.
package transcribecpp

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/lowaa/slop-factory/slop-voice/internal/child"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

const (
	// Name is what a profile calls the adapter.
	Name = "transcribe.cpp"
	// File is the model's.
	File = "model.gguf"
	// Program is the engine's.
	Program = "transcribe-host"
)

// Options are where things are.
type Options struct {
	// Dir has the engine's program.
	Dir string
	// Proc is /proc if blank.
	Proc string
	// Env is the engine's environment, for tests.
	Env []string
}

// Adapter runs the models with the engine in o.Dir.
func Adapter(o *Options) *provider.Adapter {
	return &provider.Adapter{
		Info: config.AdapterInfo{Kinds: []config.Kind{config.Transcription}, Local: true},
		Load: func(ctx context.Context, l *provider.Local) (provider.Provider, error) { return load(ctx, o, l) },
	}
}

type transcriber struct {
	profile *config.Profile
	kept    *child.Kept[*host]
	card    string
}

func load(ctx context.Context, o *Options, l *provider.Local) (provider.Provider, error) {
	start := &starter{Options: *o, model: filepath.Join(l.Dir, File), card: l.Card}
	t := &transcriber{profile: l.Profile, card: l.Card, kept: child.Keep(start.start)}
	if _, err := t.host(ctx); err != nil {
		return nil, errors.Join(err, t.Close())
	}
	return t, nil
}

// host is the engine with its model loaded.
func (t *transcriber) host(ctx context.Context) (*host, error) {
	h, err := t.kept.Get()
	if err == nil {
		err = h.ready(ctx)
	}
	return h, t.failure(ctx, err)
}

func (t *transcriber) failure(ctx context.Context, err error) error {
	switch {
	case err != nil && ctx.Err() != nil:
		err = ctx.Err() // whatever it broke
	case errors.Is(err, errNoCard):
		err = provider.NewError(t.profile, provider.ReasonDeviceUnavailable)
	}
	return provider.EngineFailure(t.profile, err)
}

// Card implements provider.Placed. A host that runs elsewhere is refused.
func (t *transcriber) Card() string { return t.card }

// Ready implements provider.Provider.
func (t *transcriber) Ready(ctx context.Context) error {
	_, err := t.host(ctx)
	return err
}

// Close implements provider.Provider.
func (t *transcriber) Close() error {
	t.kept.Close()
	return nil
}

// Transcribe implements provider.Transcriber.
func (t *transcriber) Transcribe(ctx context.Context, r *provider.Recording) (*provider.Transcription, error) {
	ctx, cancel := context.WithTimeout(ctx, t.profile.Timeout)
	defer cancel()
	h, err := t.host(ctx)
	if err != nil {
		return nil, err
	}
	said, err := h.transcribe(ctx, r)
	return said, t.failure(ctx, err)
}
