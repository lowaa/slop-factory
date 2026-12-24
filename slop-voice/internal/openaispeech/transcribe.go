package openaispeech

import (
	"context"
	"net/http"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/openaiapi"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/speechform"
)

type transcriber struct {
	*openaiapi.Client
	clock clock.Clock
}

// Transcribe implements provider.Transcriber.
func (t *transcriber) Transcribe(ctx context.Context, r *provider.Recording) (*provider.Transcription, error) {
	ctx, cancel := provider.WithTimeout(ctx, t.clock, t.Profile)
	defer cancel()
	form := speechform.New(r, [2]string{"model", t.Profile.Model}, [2]string{"response_format", "json"})
	res, err := t.Do(ctx, &openaiapi.Call{
		Method: http.MethodPost, Path: []string{"audio", "transcriptions"},
		ContentType: form.ContentType, Body: form.Body, Length: form.Length,
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	var answer struct {
		Text *string `json:"text"`
	}
	if err := t.Decode(ctx, res, &answer); err != nil {
		return nil, err
	}
	if answer.Text == nil {
		return nil, provider.NewError(t.Profile, provider.ReasonBadResponse)
	}
	return &provider.Transcription{Text: content.NewText(*answer.Text)}, nil
}
