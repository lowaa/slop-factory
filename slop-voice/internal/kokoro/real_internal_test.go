package kokoro

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/models"
	"github.com/lowaa/slop-factory/slop-voice/internal/onnx"
	"github.com/lowaa/slop-factory/slop-voice/internal/pronounce"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/sayso"
)

const (
	realEngines = "SLOP_VOICE_REAL_ONNX"
	realModel   = "SLOP_VOICE_REAL_KOKORO"
	// updateTerms has TestHowTermsAreSaid write its file instead.
	updateTerms = "SLOP_VOICE_UPDATE_TERMS"
)

// installed is where the real engine and model are, for the tests of them.
func installed(t *testing.T) (engines, model string) {
	t.Helper()
	engines, model = os.Getenv(realEngines), os.Getenv(realModel)
	if engines == "" || model == "" {
		t.Skipf("set %s and %s to where the engine and the model are", realEngines, realModel)
	}
	return engines, model
}

// real is Kokoro as installed, with every voice of the catalogue.
func real(t *testing.T) (*synthesiser, *config.Model) {
	t.Helper()
	engines, dir := installed(t)
	catalogue, err := models.Builtin()
	require.NoError(t, err)
	m := catalogue.Models[Name]
	p := &config.Profile{Kind: config.Synthesis, Name: "real", Voices: m.Voices, Timeout: time.Minute}
	made, err := Adapter(&Options{Dir: engines}).Load(t.Context(), &provider.Local{Profile: p, Dir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, made.Close()) })
	return made.(*synthesiser), m
}

// heard keeps the length of what is spoken, and has onFirst at the first of it.
type heard struct {
	bytes, loud int
	onFirst     func()
}

func (h *heard) Write(_ context.Context, pcm []byte) error {
	if h.bytes == 0 && h.onFirst != nil {
		h.onFirst()
	}
	h.bytes += len(pcm)
	for i := 1; i < len(pcm); i += 2 {
		if high := int8(pcm[i]); high > 8 || high < -8 { // #nosec G115 -- the sample's own high byte
			h.loud++
		}
	}
	return nil
}

func (h *heard) seconds() float64 { return float64(h.bytes) / content.BytesPerSample / sampleRate }

func TestEveryVoiceReallySpeaks(t *testing.T) {
	s, m := real(t)
	const text = "The build failed on main, and two tests need a look."
	for _, name := range m.Voices {
		h := &heard{}
		require.NoError(t, s.Synthesise(t.Context(), &provider.Speech{Text: content.NewText(text), Voice: name}, h))
		assert.InDelta(t, 3.5, h.seconds(), 1.5, name)
		assert.Greater(t, h.loud, sampleRate/4, "%s is silent", name)
	}
	plain, fast := &heard{}, &heard{}
	require.NoError(t, s.Synthesise(t.Context(), &provider.Speech{Text: content.NewText(text), Voice: "bf_emma"}, plain))
	require.NoError(t, s.Synthesise(t.Context(), &provider.Speech{Text: content.NewText(text), Voice: "bf_emma", Rate: 1.5}, fast))
	assert.InDelta(t, plain.seconds()/1.5, fast.seconds(), 0.5)
}

func TestCancellingReallyStopsIt(t *testing.T) {
	s, _ := real(t)
	long := strings.Repeat("This is one of many sentences that nobody will hear. ", 20)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cancelled := make(chan time.Time, 1)
	h := &heard{onFirst: func() {
		// Well into the next piece, which takes several times as long.
		time.AfterFunc(50*time.Millisecond, func() { cancelled <- time.Now(); cancel() })
	}}
	require.ErrorIs(t, s.Synthesise(ctx, &provider.Speech{Text: content.NewText(long), Voice: "bf_emma"}, h), context.Canceled)
	returned := time.Now()
	assert.Less(t, h.seconds(), 10.0, "of a minute")
	require.NoError(t, s.Synthesise(t.Context(), &provider.Speech{Text: content.NewText("One."), Voice: "bf_emma"}, &heard{}))
	t.Logf("it returned %s after being cancelled, and had said something else %s later",
		returned.Sub(<-cancelled).Round(time.Microsecond), time.Since(returned).Round(time.Millisecond))
}

// TestHowTermsAreSaid compares technical terms with how they were said when
// someone last went through testdata/terms.txt.
func TestHowTermsAreSaid(t *testing.T) {
	engines, dir := installed(t)
	engine := onnx.New(&onnx.Options{Dir: engines})
	defer func() { assert.NoError(t, engine.Close()) }()
	guess, err := sayso.Load(t.Context(), engine, dir)
	require.NoError(t, err)
	l := &provider.Local{Profile: &config.Profile{}, Dir: dir}
	british, err := newSpeech(l, pronounce.British, guess)
	require.NoError(t, err)
	american, err := newSpeech(l, pronounce.American, guess)
	require.NoError(t, err)

	path := filepath.Join("testdata", "terms.txt")
	f, err := os.Open(path) // #nosec G304 -- the test's own
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	var now, want strings.Builder
	for lines := bufio.NewScanner(f); lines.Scan(); {
		term, _, _ := strings.Cut(lines.Text(), " | ")
		_, _ = fmt.Fprintln(&want, lines.Text())
		_, _ = fmt.Fprintf(&now, "%s | %s | %s\n", term, said(t, british, term), said(t, american, term))
	}
	if os.Getenv(updateTerms) != "" {
		require.NoError(t, os.WriteFile(path, []byte(now.String()), 0o600)) // #nosec G703 -- the test's own
		return
	}
	assert.Equal(t, want.String(), now.String())
}

func said(t *testing.T, v *pronounce.Voice, term string) string {
	t.Helper()
	sounds, err := v.Say(t.Context(), term)
	require.NoError(t, err)
	var all []string
	for _, s := range sounds {
		all = append(all, s.Phonemes)
	}
	return strings.Join(all, " ")
}

type recorded struct{ pcm []byte }

func (r *recorded) Write(_ context.Context, pcm []byte) error {
	r.pcm = append(r.pcm, pcm...)
	return nil
}

// loudest is the greatest height of its samples, of 1.
func (r *recorded) loudest(from, to int64) float64 {
	most := 0.0
	for i := from; i < to; i++ {
		most = max(most, math.Abs(float64(int16(binary.LittleEndian.Uint16(r.pcm[2*i:]))))/math.MaxInt16) // #nosec G115 -- the same bits
	}
	return most
}

func TestWordsAreReallyWhereItSays(t *testing.T) {
	s, m := real(t)
	const step, near = sampleRate / 40, sampleRate * 3 / 40
	for _, name := range m.Voices {
		for _, rate := range []float32{1, 1.5} {
			said, words := &recorded{}, []provider.WordAt{}
			require.NoError(t, s.Synthesise(t.Context(), &provider.Speech{Text: content.NewText("I looked at both of them. Stop. Stop. That is all there was."), Voice: name, Rate: rate, Place: func(_ int64, more []provider.WordAt) {
				words = append(words, more...)
			}}, said))
			require.Len(t, words, 13, name)
			for _, w := range words {
				if w.Text.Reveal() == "Stop" { // others may hardly be said
					assert.Greater(t, said.loudest(w.From, w.To), 0.15, "%s at %v", name, rate)
				}
			}
			for at := int64(0); at+step <= int64(len(said.pcm)/content.BytesPerSample); at += step {
				if said.loudest(at, at+step) > 0.3 {
					assert.True(t, slices.ContainsFunc(words, func(w provider.WordAt) bool { return at+step > w.From-near && at < w.To+near }), "%s at %v: %d ms", name, rate, at/24)
				}
			}
		}
	}
}
