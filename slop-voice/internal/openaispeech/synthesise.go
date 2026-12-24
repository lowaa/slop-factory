package openaispeech

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/openaiapi"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// speechRate is what the API's "pcm" format is defined as.
const speechRate = 24000

const chunkSize = 4 << 10

type synthesiser struct {
	*openaiapi.Client
	clock clock.Clock
}

// Encoding implements provider.Synthesiser.
func (*synthesiser) Encoding() content.Format { return content.Format{SampleRate: speechRate} }

// Synthesise implements provider.Synthesiser.
func (s *synthesiser) Synthesise(ctx context.Context, speech *provider.Speech, out provider.Sink) error {
	ask := map[string]any{
		"model": s.Profile.Model, "input": speech.Text.Reveal(), "voice": speech.Voice, "response_format": "pcm",
	}
	if speech.Rate != 0 && speech.Rate != 1 { // not every server knows the setting
		ask["speed"] = speech.Rate
	}
	body, err := json.Marshal(ask)
	if err != nil {
		return provider.NewError(s.Profile, provider.ReasonInternal)
	}
	// The timeout is on the provider's silences, not on the whole reply: a
	// listener takes as long as the speech lasts.
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	quiet := &silence{clock: s.clock, profile: s.Profile, giveUp: cancel}
	quiet.begin(ctx)
	defer func() { quiet.end() }()
	res, err := s.Do(ctx, &openaiapi.Call{
		Method: http.MethodPost, Path: []string{"audio", "speech"}, ContentType: "application/json",
		Body: bytes.NewReader(body), Length: int64(len(body)),
	})
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if !isAudio(res.Header.Get("Content-Type")) {
		return provider.NewError(s.Profile, provider.ReasonBadResponse)
	}
	return s.copyAudio(ctx, res.Body, out, quiet)
}

func (s *synthesiser) copyAudio(ctx context.Context, from io.Reader, out provider.Sink, quiet *silence) error {
	chunk := make([]byte, chunkSize)
	defer clear(chunk)
	total, odd := 0, 0
	for {
		n, err := from.Read(chunk[odd:])
		quiet.end() // not while the listener catches up
		n += odd
		whole := n - n%content.BytesPerSample
		if whole > 0 {
			if werr := out.Write(ctx, chunk[:whole]); werr != nil {
				return s.Failure(ctx, werr)
			}
		}
		total += whole
		odd = copy(chunk, chunk[whole:n])
		switch {
		case errors.Is(err, io.EOF):
			if total == 0 || odd != 0 {
				return provider.NewError(s.Profile, provider.ReasonBadResponse)
			}
			return nil
		case err != nil:
			return s.Failure(ctx, err)
		}
		quiet.begin(ctx)
	}
}

// silence is a wait for the provider, which ends the call if it lasts too
// long.
type silence struct {
	clock   clock.Clock
	profile *config.Profile
	giveUp  context.CancelCauseFunc
	end     func()
}

func (q *silence) begin(ctx context.Context) {
	waiting, cancel := provider.WithTimeout(ctx, q.clock, q.profile)
	unhook := context.AfterFunc(waiting, func() {
		if errors.Is(waiting.Err(), context.DeadlineExceeded) {
			q.giveUp(context.DeadlineExceeded)
		}
	})
	q.end = func() { unhook(); cancel() }
}

// isAudio refuses what is plainly an error page or message sent with a 200,
// which would be played as noise.
func isAudio(contentType string) bool {
	kind, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return contentType == ""
	}
	return strings.HasPrefix(kind, "audio/") || kind == "application/octet-stream"
}
