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

	"github.com/lowaa/slop-factory/slop-voice/internal/child"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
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

// Options are where things are.
type Options struct {
	// Dir has the engine's programs.
	Dir string
	// Proc is /proc if blank.
	Proc string
	// Env is added to the engine's environment, for tests.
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
	kept    *child.Kept[*server]
	dir     socketdir.Dir
	card    string
}

func load(ctx context.Context, o *Options, l *provider.Local) (provider.Provider, error) {
	dir, err := socketdir.New()
	if err != nil {
		return nil, provider.NewError(l.Profile, provider.ReasonInternal)
	}
	t := &transcriber{profile: l.Profile, dir: dir, card: l.Card}
	start := &starter{Options: *o, dir: string(dir), model: filepath.Join(l.Dir, File), card: l.Card}
	t.kept = child.Keep(start.start)
	if _, err := t.server(ctx); err != nil {
		return nil, errors.Join(err, t.Close())
	}
	return t, nil
}

// server is the engine with its model loaded.
func (t *transcriber) server(ctx context.Context) (*server, error) {
	s, err := t.kept.Get()
	if err == nil {
		err = s.ready(ctx)
	}
	return s, t.failure(ctx, err)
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

// Card implements provider.Placed. A server that runs elsewhere is refused.
func (t *transcriber) Card() string { return t.card }

// Ready implements provider.Provider.
func (t *transcriber) Ready(ctx context.Context) error {
	_, err := t.server(ctx)
	return err
}

// Close implements provider.Provider.
func (t *transcriber) Close() error {
	t.kept.Close()
	return t.dir.Close()
}

// Transcribe implements provider.Transcriber.
func (t *transcriber) Transcribe(ctx context.Context, r *provider.Recording) (*provider.Transcription, error) {
	ctx, cancel := context.WithTimeout(ctx, t.profile.Timeout)
	defer cancel()
	s, err := t.server(ctx)
	if err != nil {
		return nil, err
	}
	form := speechform.New(r, [2]string{"response_format", "verbose_json"}, [2]string{"temperature", "0"})
	said, err := s.transcribe(ctx, form)
	return said, t.failure(ctx, err)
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
