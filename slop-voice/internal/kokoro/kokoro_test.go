package kokoro_test

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/kokoro"
	"github.com/lowaa/slop-factory/slop-voice/internal/kokorotest"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

func TestMain(m *testing.M) {
	runStandIn()
	os.Exit(m.Run())
}

type rig struct {
	provider.Synthesiser
	log *engineLog
}

func profile() *config.Profile {
	return &config.Profile{Kind: config.Synthesis, Name: "own", Voices: []string{"bf_one", "af_two"}, Timeout: time.Minute}
}

func load(t *testing.T, p *config.Profile, dir string, c clock.Clock) (*rig, error) {
	t.Helper()
	return loadOdd(t, p, dir, c, "")
}

// loadOdd is load with something odd about the lengths of phonemes.
func loadOdd(t *testing.T, p *config.Profile, dir string, c clock.Clock, lengths string) (*rig, error) {
	t.Helper()
	log := standIn(t, lengths)
	made, err := kokoro.Adapter(&kokoro.Options{Dir: log.Dir, Clock: c}).Load(t.Context(), &provider.Local{Profile: p, Dir: dir})
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() { assert.NoError(t, made.Close()) })
	assert.Empty(t, made.(provider.Placed).Card())
	return &rig{Synthesiser: made.(provider.Synthesiser), log: log}, nil
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r, err := load(t, profile(), kokorotest.Install(t, "bf_one", "af_two"), nil)
	require.NoError(t, err)
	return r
}

type sink struct {
	pieces [][]int16
	err    error
}

func (s *sink) Write(_ context.Context, pcm []byte) error {
	samples := make([]int16, len(pcm)/2)
	for i := range samples {
		samples[i] = int16(binary.LittleEndian.Uint16(pcm[2*i:])) // #nosec G115 -- the same bits
	}
	s.pieces = append(s.pieces, samples)
	return s.err
}

func (r *rig) say(ctx context.Context, text string, s *sink) error {
	return r.Synthesise(ctx, &provider.Speech{Text: content.NewText(text), Voice: "bf_one"}, s)
}

func TestSpeaksPieceByPiece(t *testing.T) {
	r := newRig(t)
	require.NoError(t, r.Ready(t.Context()))
	s := &sink{}
	require.NoError(t, r.say(t.Context(), "Build the test, the guess is one.", s))
	assert.Equal(t, []string{"voice 1: ɹˈEdi.", "voice 1: bˈIld ðə tˈEst,", "voice 1: ðə GˈEs ˌIˈS wˈʊn."}[:2], r.log.Spoken(t)[:2])
	require.Len(t, s.pieces, 2)
	// 0.1 s for each byte that was said, 25 ms around it, and the pause.
	spoken := 2400*len("bˈIld ðə tˈEst,") + 2*600
	require.Len(t, s.pieces[0], spoken+24000*15/100)
	assert.Equal(t, int16(0), s.pieces[0][599])
	assert.Equal(t, int16(16384), s.pieces[0][600])
	assert.Equal(t, int16(0), s.pieces[0][spoken])
}

func TestTellsWhereEachWordIs(t *testing.T) {
	r := newRig(t)
	assert.True(t, r.Synthesiser.(provider.Timed).TimesWords())
	s, places := &sink{}, []provider.WordAt{}
	var until []int64
	require.NoError(t, r.Synthesise(t.Context(), &provider.Speech{Text: content.NewText("Build the test, the “stop” is one."), Voice: "bf_one", Place: func(to int64, words []provider.WordAt) {
		assert.Len(t, s.pieces, len(until), "before they are written")
		until, places = append(until, to), append(places, words...)
	}}, s))
	require.Len(t, s.pieces, 2)
	first := int64(len(s.pieces[0]))
	assert.Equal(t, []int64{first, first + int64(len(s.pieces[1]))}, until)
	const letter, around = 2400, 600
	at := func(piece int64, before, word string) (int64, int64) {
		from := piece + around + letter*int64(len(before))
		return from, from + letter*int64(len(word))
	}
	var said []string
	for _, p := range places {
		said = append(said, p.Text.Reveal())
	}
	assert.Equal(t, []string{"Build", "the", "test", "the", "stop", "is", "one"}, said)
	from, to := at(0, "bˈIld ðə ", "tˈEst")
	assert.Equal(t, [2]int64{from, to}, [2]int64{places[2].From, places[2].To})
	from, to = at(first, "ðə “", "stˈOp")
	assert.Equal(t, [2]int64{from, to}, [2]int64{places[4].From, places[4].To})
}

func TestSpeaksWithoutTheLengths(t *testing.T) {
	for _, odd := range []string{"unknown", "of another type", "ignored", "wrong"} {
		t.Run(odd, func(t *testing.T) {
			r, err := loadOdd(t, profile(), kokorotest.Install(t, "bf_one", "af_two"), nil, odd)
			require.NoError(t, err)
			assert.False(t, r.Synthesiser.(provider.Timed).TimesWords())
			s := &sink{}
			require.NoError(t, r.Synthesise(t.Context(), &provider.Speech{Text: content.NewText("Build the test, one."), Voice: "bf_one", Place: func(int64, []provider.WordAt) {
				t.Error("nobody knows where they are")
			}}, s))
			assert.Len(t, s.pieces, 2)
		})
	}
}

func TestUsesTheVoiceTheRateAndTheRequestsOwnWords(t *testing.T) {
	r := newRig(t)
	require.NoError(t, r.Synthesise(t.Context(), &provider.Speech{
		Text: content.NewText("test build"), Voice: "af_two", Rate: 1.5, Pronunciations: map[string]string{"build": "cube"},
	}, &sink{}))
	require.NoError(t, r.say(t.Context(), "test build", &sink{}))
	assert.Equal(t, []string{"voice 2 fast: tˈEst kjˈUb", "voice 1: tˈEst bˈIld"}, r.log.Spoken(t)[1:])
}

func TestSaysNothingForNothing(t *testing.T) {
	r := newRig(t)
	s := &sink{}
	for _, text := range []string{"", " ... ", "🎉"} {
		require.NoError(t, r.say(t.Context(), text, s))
	}
	assert.Empty(t, s.pieces)
}

func TestAVoiceThatIsntLoadedIsAnError(t *testing.T) {
	r := newRig(t)
	err := r.Synthesise(t.Context(), &provider.Speech{Text: content.NewText("one"), Voice: "bf_other"}, &sink{})
	assert.Equal(t, provider.ReasonInternal, provider.ReasonOf(err))
}

func TestWordsThatAreGuessed(t *testing.T) {
	r := newRig(t)
	require.NoError(t, r.say(t.Context(), "gues guesguesgues", &sink{}))
	spoken := r.log.Spoken(t)
	assert.Equal(t, []string{"voice 1: GˈEs", "voice 1: ˌGˌUˌEˌSˌGˌUˌEˌSˌGˌUˌEˈS"}, spoken[len(spoken)-2:], "one too long for the model is spelled")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, r.say(ctx, "gues", &sink{}), context.Canceled)
}

func TestCancellingStopsIt(t *testing.T) {
	r := newRig(t)
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	s := &sink{}
	go func() { ended <- r.say(ctx, "Build the test. Stop one two! Never said.", s) }()
	r.log.Stuck(t)
	cancel()
	require.ErrorIs(t, <-ended, context.Canceled)
	assert.Len(t, s.pieces, 1)
	require.NoError(t, r.say(t.Context(), "one", &sink{}))
	assert.Len(t, r.log.Spoken(t), 4, "what came after was never synthesised")
}

func TestStopsWhenNobodyListens(t *testing.T) {
	r := newRig(t)
	s := &sink{err: content.ErrDiscarded}
	require.ErrorIs(t, r.say(t.Context(), "Build the test. One two.", s), content.ErrDiscarded)
	assert.Len(t, s.pieces, 1)
}

func TestACrashFailsOneReply(t *testing.T) {
	r := newRig(t)
	err := r.say(t.Context(), "Is it one?", &sink{})
	require.ErrorIs(t, err, err)
	assert.Equal(t, provider.ReasonEngineFailed, provider.ReasonOf(err))
	s := &sink{}
	require.NoError(t, r.say(t.Context(), "one", s))
	assert.Len(t, s.pieces, 1)
}

func TestGivesUpOnAPieceThatTakesTooLong(t *testing.T) {
	p := profile()
	clk := clock.NewFake(time.Unix(0, 0))
	r, err := load(t, p, kokorotest.Install(t, "bf_one", "af_two"), clk)
	require.NoError(t, err)
	ended := make(chan error, 1)
	go func() { ended <- r.say(t.Context(), "Stop!", &sink{}) }()
	// At the stuck piece, its deadline has been set.
	r.log.Stuck(t)
	clk.Advance(p.Timeout)
	err = <-ended
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Equal(t, provider.ReasonTimeout, provider.ReasonOf(provider.Contain(p, err)))
}

func TestSaysWhyItCannotLoad(t *testing.T) {
	broken := func(file, content string) string {
		dir := kokorotest.Install(t, "bf_one", "af_two")
		require.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte(content), 0o600))
		return dir
	}
	without := func(file string) string {
		dir := kokorotest.Install(t, "bf_one", "af_two")
		require.NoError(t, os.Remove(filepath.Join(dir, file)))
		return dir
	}
	for _, dir := range []string{
		t.TempDir(), without("gb_silver.json"), without("g2p-vocab.json"), broken("tokenizer.json", "nonsense"), broken("tokenizer.json", "{}"), broken("bf_one.bin", "short"),
		broken("gb_gold.json", "nonsense"), broken("g2p-vocab.json", "nonsense"), broken("g2p-vocab.json", "{}"), kokorotest.Install(t, "bf_one"),
	} {
		_, err := load(t, profile(), dir, nil)
		require.Error(t, err)
	}
	_, err := kokoro.Adapter(&kokoro.Options{Dir: t.TempDir()}).Load(t.Context(), &provider.Local{Profile: profile(), Dir: kokorotest.Install(t, "bf_one", "af_two")})
	assert.Equal(t, provider.ReasonEngineNotInstalled, provider.ReasonOf(err))
}
