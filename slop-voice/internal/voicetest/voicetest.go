// Package voicetest is a speech engine that needs no model: what it hears it
// describes by its length or takes from a script, and what it says is a tone.
// Any loud sound is speech to it, and a short utterance an unfinished one. It is for tests and
// for the build that a phone is tried against, never for the real one.
package voicetest

import (
	"context"
	"encoding/binary"
	"errors"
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

// Config uses the engine for everything.
const Config = `
selected: {transcription: scripted, synthesis: scripted, speech_detection: scripted, turn_detection: scripted}
transcription: {scripted: {adapter: scripted, model: none}}
synthesis: {scripted: {adapter: scripted, model: none, voices: [low, high]}}
speech_detection: {scripted: {adapter: scripted, model: none}}
turn_detection: {scripted: {adapter: scripted, model: none}}
`

const (
	rate = 24000
	// perWord is how long each word's note lasts.
	perWord = 200 * time.Millisecond
	// finished is how long an utterance lasts at least, pauses included.
	finished = 1500 * time.Millisecond
	// loud is the level that counts as speech, of a sample's 32767.
	loud = 500
)

// Script is what the engine hears and answers, a line each time.
type Script struct {
	// Heard are the first utterances, without a doubt about any word.
	Heard []string
	// Answers are what it says as a summariser, which fails after them.
	Answers []string
}

// Registry has the engine alone, which hears heard first.
func Registry(heard ...string) provider.Registry { return Scripted(&Script{Heard: heard}) }

// Scripted has the engine alone, with all that s has for it.
func Scripted(s *Script) provider.Registry {
	e := engine{script: queue(s.Heard), answers: queue(s.Answers)}
	return provider.Registry{Adapter: {
		Info: config.AdapterInfo{Kinds: config.Kinds(), Local: true},
		New:  func(context.Context, *config.Profile) (provider.Provider, error) { return e, nil },
	}}
}

func queue(lines []string) chan string {
	all := make(chan string, len(lines))
	for _, line := range lines {
		all <- line
	}
	return all
}

type engine struct{ script, answers chan string }

// Summarise implements provider.Summariser.
func (e engine) Summarise(context.Context, *provider.Prompt) (content.Text, error) {
	select {
	case line := <-e.answers:
		return content.NewText(line), nil
	default:
		return content.Text{}, errors.New("the script has no more answers")
	}
}

func (engine) Ready(context.Context) error { return nil }
func (engine) Close() error                { return nil }
func (engine) Encoding() content.Format    { return content.Format{SampleRate: rate} }

// Transcribe implements provider.Transcriber.
func (e engine) Transcribe(_ context.Context, r *provider.Recording) (*provider.Transcription, error) {
	select {
	case line := <-e.script:
		words := []provider.Word{}
		for _, w := range strings.Fields(line) {
			words = append(words, provider.Word{Text: content.NewText(w), Confidence: 1})
		}
		return &provider.Transcription{Text: content.NewText(line), Words: words}, nil
	default:
	}
	audio := r.Audio
	seconds := float64(audio.Len()) / float64(audio.Encoding().BytesPerSecond())
	return &provider.Transcription{Text: content.NewText(fmt.Sprintf("heard %.1f seconds", seconds)), Words: []provider.Word{}}, nil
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

// EndOfTurn implements provider.TurnDetector.
func (engine) EndOfTurn(_ context.Context, audio *content.Buffer) (bool, error) {
	return audio.Len() >= int(finished.Seconds()*float64(audio.Encoding().BytesPerSecond())), nil
}

// Detect implements provider.SpeechDetector.
func (engine) Detect(f content.Format) (provider.SpeechStream, error) {
	return &level{frame: f.SampleRate / 50}, nil
}

// level hears by loudness.
type level struct{ frame, seen, peak int }

func (l *level) Frame() int { return l.frame }
func (*level) Close() error { return nil }

func (l *level) Push(_ context.Context, pcm []byte) (frames []float64, _ error) {
	for i := 0; i+1 < len(pcm); i += content.BytesPerSample {
		v := int(int16(binary.LittleEndian.Uint16(pcm[i:]))) // #nosec G115 -- the sample's own bits
		l.peak = max(l.peak, v, -v)
		if l.seen++; l.seen < l.frame {
			continue
		}
		likely := 0.0
		if l.peak >= loud {
			likely = 1
		}
		frames = append(frames, likely)
		l.seen, l.peak = 0, 0
	}
	return frames, nil
}

func note(hertz float64) []byte {
	samples := int(perWord.Seconds() * rate)
	pcm := make([]byte, 0, samples*content.BytesPerSample)
	for i := range samples {
		at := float64(i) / float64(samples)
		volume := 6000 * math.Sin(math.Pi*at) // no click at either end
		v := volume * math.Sin(2*math.Pi*hertz*float64(i)/rate)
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
