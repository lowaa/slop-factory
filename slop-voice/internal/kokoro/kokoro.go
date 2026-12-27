// Package kokoro is the adapter for the Kokoro speech model
// (https://huggingface.co/hexgrad/Kokoro-82M, Apache-2.0), run on this
// machine's CPU.
package kokoro

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/onnx"
	"github.com/lowaa/slop-factory/slop-voice/internal/pronounce"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/sayso"
)

// Name is what a profile's adapter setting calls it.
const Name = "kokoro"

// The model's files, with a .bin for each voice, the dictionaries of each
// dialect, and Sayso's.
const (
	modelFile    = "model.onnx"
	phonemesFile = "tokenizer.json"
)

const (
	sampleRate = 24000
	// maxThreads leaves cores free on a machine with 8: with a thread on each,
	// a piece waits for whichever is held up by other work, and took up to 1.2 s
	// rather than 0.3 s.
	maxThreads = 6
)

// Options are what an Adapter needs besides a profile.
type Options struct {
	// Dir is where its engine is installed.
	Dir string
	// Clock measures the profile's Timeout; the wall clock when nil.
	Clock clock.Clock
}

// Adapter registers it.
func Adapter(o *Options) *provider.Adapter {
	return &provider.Adapter{
		Info: config.AdapterInfo{Kinds: []config.Kind{config.Synthesis}, Local: true, Pronounces: true},
		Load: func(ctx context.Context, l *provider.Local) (provider.Provider, error) {
			return load(ctx, l, o)
		},
	}
}

type synthesiser struct {
	profile *config.Profile
	clock   clock.Clock
	engine  *onnx.Engine
	model   *onnx.Session
	tokens  tokens
	voices  map[string]*voice
	speech  map[pronounce.Dialect]*pronounce.Voice
	times   bool
}

func load(ctx context.Context, l *provider.Local, o *Options) (_ provider.Provider, err error) {
	s := &synthesiser{
		profile: l.Profile, clock: clock.Or(o.Clock), engine: onnx.New(&onnx.Options{Dir: o.Dir}),
		voices: map[string]*voice{}, speech: map[pronounce.Dialect]*pronounce.Voice{},
	}
	defer func() {
		if err != nil {
			err = errors.Join(s.failure(err), s.engine.Close())
		}
	}()
	if s.tokens, err = readTokens(l.Dir); err != nil {
		return nil, err
	}
	guess, err := sayso.Load(ctx, s.engine, l.Dir)
	if err != nil {
		return nil, err
	}
	for _, name := range l.Profile.Voices {
		v, err := readVoice(l.Dir, name)
		if err != nil {
			return nil, err
		}
		s.voices[name] = v
		if s.speech[v.dialect] == nil {
			if s.speech[v.dialect], err = newSpeech(l, v.dialect, guess); err != nil {
				return nil, err
			}
		}
	}
	// Another export of the model may have no such value, which shows as it is loaded,
	// or one of another type, which shows as it is first used.
	err = s.start(ctx, l, lengths)
	if errors.Is(err, onnx.ErrFailed) || provider.ReasonOf(err) == provider.ReasonEngineFailed {
		err = s.start(ctx, l)
	}
	return s, err
}

// start loads the model and has it say something: the first run is slow, and shows
// whether the model works at all.
func (s *synthesiser) start(ctx context.Context, l *provider.Local, inner ...string) (err error) {
	s.model, err = s.engine.Load(ctx, &onnx.Model{
		Path: filepath.Join(l.Dir, modelFile), Threads: max(1, min(maxThreads, runtime.NumCPU()/2)),
		Inputs: []string{"input_ids", "style", "speed"}, Outputs: []string{"waveform"}, Inner: inner,
	})
	if err != nil {
		return err
	}
	err = s.Synthesise(ctx, &provider.Speech{
		Text: content.NewText("Ready."), Voice: l.Profile.Voice(), Place: func(int64, []provider.WordAt) { s.times = true },
	}, nowhere{})
	if err != nil {
		return errors.Join(err, s.model.Close())
	}
	return nil
}

type nowhere struct{}

func (nowhere) Write(context.Context, []byte) error { return nil }

func newSpeech(l *provider.Local, d pronounce.Dialect, guess pronounce.Guesser) (*pronounce.Voice, error) {
	var files []io.Reader
	for _, quality := range []string{"gold", "silver"} {
		f, err := os.Open(filepath.Join(l.Dir, fmt.Sprintf("%s_%s.json", d, quality))) // #nosec G304 -- as above
		if err != nil {
			return nil, fmt.Errorf("kokoro: %w", err)
		}
		defer func() { _ = f.Close() }()
		files = append(files, f)
	}
	words, err := pronounce.NewLexicon(d, files...)
	if err != nil {
		return nil, err
	}
	return pronounce.NewVoice(words, guess, l.Profile.Pronunciations)
}

// Card implements provider.Placed.
func (*synthesiser) Card() string { return "" }

// TimesWords implements provider.Timed.
func (s *synthesiser) TimesWords() bool { return s.times }

// Encoding implements provider.Synthesiser.
func (*synthesiser) Encoding() content.Format { return content.Format{SampleRate: sampleRate} }

// Ready implements provider.Provider.
func (s *synthesiser) Ready(ctx context.Context) error { return s.failure(s.engine.Ready(ctx)) }

// Close implements provider.Provider.
func (s *synthesiser) Close() error { return s.engine.Close() }

// failure is err as one that says which part to look at.
func (s *synthesiser) failure(err error) error {
	switch {
	case errors.Is(err, onnx.ErrNotInstalled):
		return provider.NewError(s.profile, provider.ReasonEngineNotInstalled)
	case errors.Is(err, onnx.ErrCrashed), errors.Is(err, onnx.ErrFailed):
		return provider.NewError(s.profile, provider.ReasonEngineFailed)
	}
	return err
}

// Synthesise implements provider.Synthesiser.
func (s *synthesiser) Synthesise(ctx context.Context, speech *provider.Speech, out provider.Sink) error {
	v := s.voices[speech.Voice]
	if v == nil {
		return provider.NewError(s.profile, provider.ReasonInternal)
	}
	saying, cancel := s.timeout(ctx)
	sounds, err := s.speech[v.dialect].With(speech.Pronunciations).Say(saying, speech.Text.Reveal())
	cancel()
	if err != nil {
		return s.failure(err)
	}
	from, placed := int64(0), speech.Place != nil
	for _, p := range divide(sounds) {
		pcm, words, err := s.piece(ctx, v, &p, speech.Rate)
		if err != nil {
			return s.failure(err)
		}
		until := from + int64(len(pcm)/content.BytesPerSample)
		// Without those of one piece nobody could tell what is in the rest.
		if placed = placed && (words != nil || len(pcm) == 0); placed {
			for i := range words {
				words[i].From += from
				words[i].To += from
			}
			speech.Place(until, words)
		}
		from = until
		err = out.Write(ctx, pcm)
		clear(pcm)
		if err != nil {
			return err
		}
	}
	return nil
}

// timeout is ctx with the profile's Timeout, which is read for each reply.
func (s *synthesiser) timeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return provider.WithTimeout(ctx, s.clock, s.profile)
}

// piece is the sound of p and where its words are in that, or nil if the model
// doesn't tell.
func (s *synthesiser) piece(ctx context.Context, v *voice, p *piece, rate float32) ([]byte, []provider.WordAt, error) {
	ctx, cancel := s.timeout(ctx)
	defer cancel()
	ids := s.tokens.of(p.phonemes)
	if len(ids) == 2 {
		return nil, nil, nil
	}
	if rate == 0 {
		rate = 1
	}
	made, err := s.model.Run(ctx,
		&onnx.Tensor{Shape: []int64{1, int64(len(ids))}, Int64: ids},
		&onnx.Tensor{Shape: []int64{1, styleSize}, Float32: v.styleFor(len(ids) - 2)},
		&onnx.Tensor{Shape: []int64{1}, Float32: []float32{rate}},
	)
	clear(ids)
	if err != nil {
		return nil, nil, err
	}
	defer made[0].Clear()
	from, to := loudIn(made[0].Float32)
	var words []provider.WordAt
	if len(made) > 1 {
		words = s.tokens.place(p, made[1].Float32, len(made[0].Float32), from, to)
	}
	return encode(made[0].Float32[from:to], time.Duration(float32(p.pause)/rate)), words, nil
}

const (
	// lengths is how long the model makes each phoneme, in frames.
	lengths = "/encoder/Clip_output_0"
	frame   = sampleRate / 40
)

// place is where the words of p are in what is kept of its sound of so many samples,
// or nil if the lengths aren't those of the sound.
func (t tokens) place(p *piece, lengths []float32, samples, from, to int) []provider.WordAt {
	starts := make([]int64, 1, len(lengths)+1) // of each phoneme, and where the last ends
	for _, n := range lengths {
		starts = append(starts, starts[len(starts)-1]+int64(n)*frame)
	}
	at := []int{} // which of them each rune is, or the next if it has no sound
	next := 1
	for _, r := range p.phonemes {
		at = append(at, next)
		if _, ok := t[r]; ok {
			next++
		}
	}
	at = append(at, next)
	if starts[len(starts)-1] != int64(samples) || len(lengths) != next+1 {
		return nil
	}
	kept := func(rune int) int64 { return min(max(starts[at[rune]], int64(from)), int64(to)) - int64(from) }
	words := make([]provider.WordAt, len(p.words))
	for i, w := range p.words {
		words[i] = provider.WordAt{Text: content.NewText(w.word), From: kept(w.from), To: kept(w.to)}
	}
	return words
}

const (
	// quiet is below what is heard as speech.
	quiet = 0.01
	// edge is left around it, so that no soft sound is cut.
	edge = sampleRate / 40
)

// loudIn is where wave is without the silence that the model puts around each
// piece, which would delay the first and leave gaps between the others.
func loudIn(wave []float32) (int, int) {
	loud := func(v float32) bool { return v > quiet || v < -quiet }
	from, to := 0, len(wave)
	for from < to && !loud(wave[from]) {
		from++
	}
	for to > from && !loud(wave[to-1]) {
		to--
	}
	return max(from-edge, 0), min(to+edge, len(wave))
}

// encode is wave as 16-bit samples with silence after it.
func encode(wave []float32, pause time.Duration) []byte {
	silence := int(pause.Seconds() * sampleRate)
	pcm := make([]byte, 0, (len(wave)+silence)*content.BytesPerSample)
	for _, v := range wave {
		v = min(max(v, -1), 1)
		if v != v { // not a number
			v = 0
		}
		pcm = binary.LittleEndian.AppendUint16(pcm, uint16(int16(math.Round(float64(v)*math.MaxInt16)))) // #nosec G115 -- in range
	}
	return append(pcm, make([]byte, silence*content.BytesPerSample)...)
}
