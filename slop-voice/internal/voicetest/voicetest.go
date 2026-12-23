// Package voicetest is a speech engine that needs no model: what it hears it
// describes by its length, and what it says is a tone. It is for tests and
// for the build that a phone is tried against, never for the real one.
package voicetest

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/speakable"
	"github.com/lowaa/slop-factory/slop-voice/internal/summary"
)

// Adapter is the engine's name in a profile.
const Adapter = "scripted"

// Fail in a reply makes the engine fail on it, half-way.
const Fail = "[fail]"

// Config uses the engine for both directions.
const Config = `
selected: {transcription: scripted, synthesis: scripted}
transcription: {scripted: {adapter: scripted, model: none}}
synthesis: {scripted: {adapter: scripted, model: none, voices: [low, high]}}
`

const (
	rate = 24000
	// perWord is how long each word's note lasts.
	perWord = 200 * time.Millisecond
)

// Registry has the engine alone.
func Registry() provider.Registry {
	return provider.Registry{Adapter: {
		Info: config.AdapterInfo{Kinds: []config.Kind{config.Transcription, config.Synthesis}, Local: true},
		New:  func(context.Context, *config.Profile) (provider.Provider, error) { return engine{}, nil },
	}}
}

type engine struct{}

func (engine) Ready(context.Context) error { return nil }
func (engine) Close() error                { return nil }
func (engine) Encoding() content.Format    { return content.Format{SampleRate: rate} }

// Transcribe implements provider.Transcriber.
func (engine) Transcribe(_ context.Context, audio *content.Buffer) (content.Text, error) {
	seconds := float64(audio.Len()) / float64(audio.Encoding().BytesPerSecond())
	return content.NewText(fmt.Sprintf("heard %.1f seconds", seconds)), nil
}

// Synthesise implements provider.Synthesiser: a rising note for each word.
func (engine) Synthesise(ctx context.Context, s *provider.Speech, out provider.Sink) error {
	pitch := 220.0
	if s.Voice == "high" {
		pitch = 440
	}
	for i, word := range strings.Fields(s.Text.Reveal()) {
		if word == Fail {
			return fmt.Errorf("couldn't say %q", s.Text.Reveal()) // careless, as an engine can be
		}
		if err := out.Write(ctx, note(pitch*math.Pow(2, float64(i%12)/12))); err != nil {
			return err
		}
	}
	return nil
}

func note(hertz float64) []byte {
	samples := int(perWord.Seconds() * rate)
	pcm := make([]byte, 0, samples*content.BytesPerSample)
	for i := range samples {
		at := float64(i) / float64(samples)
		loud := 6000 * math.Sin(math.Pi*at) // no click at either end
		v := loud * math.Sin(2*math.Pi*hertz*float64(i)/rate)
		pcm = binary.LittleEndian.AppendUint16(pcm, uint16(int16(v))) // #nosec G115 -- the sample's own bits
	}
	return pcm
}

// AsWritten says a reply word for word. Only synthetic text is safe with it.
type AsWritten struct{}

// Prepare implements voiceapi.Preparer.
func (AsWritten) Prepare(_ context.Context, _ *provider.Set, s *summary.Source) (*summary.Speech, error) {
	return &summary.Speech{Class: speakable.Reply, Text: s.Text}, nil
}
