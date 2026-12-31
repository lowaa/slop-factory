// Package whisper transcribes with whisper.cpp's server, run as a child that
// only this process can reach. engines/whisper.sh installs it.
package whisper

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/placed"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/socketdir"
	"github.com/lowaa/slop-factory/slop-voice/internal/speechform"
)

const (
	// Name is what a profile calls the adapter.
	Name = "whisper.cpp"
	// File is the model's.
	File = "model.bin"
	// Program and cards are the engine's files.
	Program = "whisper-server"
	cards   = "vulkan_cards"

	maxAnswer = 4 << 20
)

// Adapter runs the models with the engine in o.Dir.
func Adapter(o *placed.Options) *provider.Adapter {
	return placed.Transcription(func(ctx context.Context, l *provider.Local) (provider.Provider, error) { return load(ctx, o, l) })
}

type transcriber struct {
	*placed.Model[*server]
	dir socketdir.Dir
}

func load(ctx context.Context, o *placed.Options, l *provider.Local) (provider.Provider, error) {
	dir, err := socketdir.New()
	if err != nil {
		return nil, provider.NewError(l.Profile, provider.ReasonInternal)
	}
	start := &starter{Options: *o, dir: string(dir), model: filepath.Join(l.Dir, File), card: l.Card}
	t := &transcriber{Model: placed.New(l, start.start), dir: dir}
	if err := t.Ready(ctx); err != nil {
		return nil, errors.Join(err, t.Close())
	}
	return t, nil
}

// Close implements provider.Provider.
func (t *transcriber) Close() error { return errors.Join(t.Model.Close(), t.dir.Close()) }

// Transcribe implements provider.Transcriber.
func (t *transcriber) Transcribe(ctx context.Context, r *provider.Recording) (said *provider.Transcription, err error) {
	form := speechform.New(r, [2]string{"response_format", "verbose_json"}, [2]string{"temperature", "0"},
		// Which nobody reads, and which cost encoding the audio a second time.
		[2]string{"no_language_probabilities", "true"})
	err = t.Use(ctx, func(ctx context.Context, s *server) error {
		said, err = s.transcribe(ctx, form)
		return err
	})
	return said, err
}

func (s *server) transcribe(ctx context.Context, form *speechform.Form) (*provider.Transcription, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://whisper/inference", form.Body)
	if err != nil {
		return nil, err
	}
	req.ContentLength = form.Length
	req.Header.Set("Content-Type", form.ContentType)
	res, err := s.client.Do(req)
	if err != nil {
		return nil, s.broken(ctx, err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, errFailed
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer+1))
	if err != nil {
		return nil, s.broken(ctx, err)
	}
	defer clear(raw)
	var a answer
	if len(raw) > maxAnswer || json.Unmarshal(raw, &a) != nil || a.Text == nil {
		return nil, errFailed
	}
	return a.transcription(), nil
}

// broken is for a connection that failed. If that wasn't our doing the engine
// is crashing, and is seen off here so that the next call doesn't meet it.
func (s *server) broken(ctx context.Context, err error) error {
	if ctx.Err() == nil && !errors.Is(err, content.ErrDiscarded) {
		s.Kill()
	}
	return err
}
