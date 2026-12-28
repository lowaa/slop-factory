// Package transcribecpp transcribes with transcribe.cpp, which runs models of many
// makers, in a child that only this process can reach. engines/transcribe.sh installs it.
package transcribecpp

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/lowaa/slop-factory/slop-voice/internal/placed"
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

// Adapter runs the models with the engine in o.Dir.
func Adapter(o *placed.Options) *provider.Adapter {
	return placed.Transcription(func(ctx context.Context, l *provider.Local) (provider.Provider, error) { return load(ctx, o, l) })
}

type transcriber struct {
	*placed.Model[*host]
}

func load(ctx context.Context, o *placed.Options, l *provider.Local) (provider.Provider, error) {
	start := &starter{Options: *o, model: filepath.Join(l.Dir, File), card: l.Card, patience: patience}
	t := &transcriber{Model: placed.New(l, start.start)}
	if err := t.Ready(ctx); err != nil {
		return nil, errors.Join(err, t.Close())
	}
	return t, nil
}

// Transcribe implements provider.Transcriber.
func (t *transcriber) Transcribe(ctx context.Context, r *provider.Recording) (said *provider.Transcription, err error) {
	err = t.Use(ctx, func(ctx context.Context, h *host) error {
		said, err = h.transcribe(ctx, r)
		return err
	})
	return said, err
}
