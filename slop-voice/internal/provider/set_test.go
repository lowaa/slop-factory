package provider_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

const private = "MARKER-private-words"

// engine is a provider of every kind.
type engine struct {
	profile *config.Profile
	closed  int
	err     error
}

func (*engine) Ready(context.Context) error { return nil }
func (e *engine) Close() error              { e.closed++; return e.err }
func (*engine) Transcribe(context.Context, *provider.Recording) (*provider.Transcription, error) {
	return &provider.Transcription{}, nil
}
func (*engine) Encoding() content.Format { return content.Format{} }
func (*engine) Synthesise(context.Context, *provider.Speech, provider.Sink) error {
	return nil
}
func (*engine) Detect(content.Format) (provider.SpeechStream, error)     { return nil, nil }
func (*engine) EndOfTurn(context.Context, *content.Buffer) (bool, error) { return false, nil }

type factory struct {
	built []*engine
	// fail is what building each named profile answers.
	fail map[string]error
	made func(*engine) provider.Provider
}

func (f *factory) registry() provider.Registry {
	return provider.Registry{"engine": {
		Info: config.AdapterInfo{Kinds: config.Kinds(), Local: true},
		New: func(_ context.Context, p *config.Profile) (provider.Provider, error) {
			if err := f.fail[p.Name]; err != nil {
				return nil, err
			}
			e := &engine{profile: p}
			f.built = append(f.built, e)
			if f.made != nil {
				return f.made(e), nil
			}
			return e, nil
		},
	}}
}

func parse(t *testing.T, r provider.Registry, voice string) *config.Config {
	t.Helper()
	c, err := config.Parse([]byte(fmt.Sprintf(`
selected: {transcription: hear, synthesis: %s, speech_detection: vad, turn_detection: turn}
transcription: {hear: {adapter: engine, model: m, device: "gpu:1"}, spare: {adapter: engine, model: m}}
synthesis:
  say: {adapter: engine, model: m, voices: [a]}
  other: {adapter: engine, model: m, voices: [a]}
speech_detection: {vad: {adapter: engine, model: m}}
turn_detection: {turn: {adapter: engine, model: m}}
`, voice)), &config.Source{Adapters: r.Infos()})
	require.NoError(t, err)
	return c
}

func TestASetHasTheSelectedProfiles(t *testing.T) {
	t.Parallel()
	f := &factory{}
	r := f.registry()
	set, err := (&provider.Builder{Registry: r}).Build(t.Context(), parse(t, r, "say"), nil)
	require.NoError(t, err)
	require.Len(t, f.built, 4, "and builds no other")
	assert.Equal(t, config.Device("gpu:1"), f.built[0].profile.Device, "the adapter gets the device it was given")

	for _, name := range []string{"", "hear"} {
		_, p, err := set.Transcriber(name)
		require.NoError(t, err)
		assert.Equal(t, "hear", p.Name)
	}
	_, p, err := set.Synthesiser("")
	require.NoError(t, err)
	assert.Equal(t, "say", p.Name)
	_, _, err = set.SpeechDetector("")
	require.NoError(t, err)
	_, _, err = set.TurnDetector("")
	require.NoError(t, err)
	// Never answered with the selected one instead.
	for _, name := range []string{"spare", "nobody"} {
		_, _, err = set.Transcriber(name)
		require.ErrorIs(t, err, provider.ErrNotOffered)
	}
	require.NoError(t, set.Close())
	for _, e := range f.built {
		assert.Equal(t, 1, e.closed)
	}
}

func TestChangingSynthesisKeepsTranscription(t *testing.T) {
	t.Parallel()
	f := &factory{}
	r := f.registry()
	first, err := (&provider.Builder{Registry: r}).Build(t.Context(), parse(t, r, "say"), nil)
	require.NoError(t, err)
	second, err := (&provider.Builder{Registry: r}).Build(t.Context(), parse(t, r, "other"), nil)
	require.NoError(t, err)
	name := func(_ provider.Provider, p *config.Profile, err error) string {
		require.NoError(t, err)
		return p.Name
	}
	hearing := func(s *provider.Set) string { h, p, err := s.Transcriber(""); return name(h, p, err) }
	saying := func(s *provider.Set) string { h, p, err := s.Synthesiser(""); return name(h, p, err) }
	assert.Equal(t, "hear", hearing(first))
	assert.Equal(t, "hear", hearing(second))
	assert.Equal(t, "say", saying(first), "the first set hasn't changed")
	assert.Equal(t, "other", saying(second))
}

func TestAProviderThatCantBeBuiltLeavesTheOthers(t *testing.T) {
	t.Parallel()
	missing := &provider.Error{Kind: config.Transcription, Profile: "hear", Reason: provider.ReasonModelNotInstalled}
	f := &factory{fail: map[string]error{"hear": missing, "say": errors.New(private)}}
	r := f.registry()
	set, err := (&provider.Builder{Registry: r}).Build(t.Context(), parse(t, r, "say"), nil)
	require.NoError(t, err)
	_, _, err = set.Transcriber("")
	require.ErrorIs(t, err, missing)
	_, _, err = set.Synthesiser("")
	assert.Equal(t, provider.ReasonInternal, provider.ReasonOf(err))
	assert.NotContains(t, err.Error(), private)
	_, _, err = set.TurnDetector("")
	require.NoError(t, err)
	require.NoError(t, set.Close())
}

// onlyReady is a provider of no kind.
type onlyReady struct{ provider.Provider }

func TestAFailedBuildClosesWhatItBuilt(t *testing.T) {
	t.Parallel()
	t.Run("an adapter of the wrong kind", func(t *testing.T) {
		t.Parallel()
		f := &factory{}
		f.made = func(e *engine) provider.Provider {
			if e.profile.Kind == config.SpeechDetection {
				return onlyReady{e}
			}
			return e
		}
		r := f.registry()
		_, err := (&provider.Builder{Registry: r}).Build(t.Context(), parse(t, r, "say"), nil)
		require.ErrorContains(t, err, "doesn't do speech_detection")
		assertAllClosed(t, f, 3)
	})
	t.Run("cancelled", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		f := &factory{}
		f.made = func(e *engine) provider.Provider {
			if e.profile.Kind == config.Synthesis {
				cancel()
			}
			return e
		}
		r := f.registry()
		_, err := (&provider.Builder{Registry: r}).Build(ctx, parse(t, r, "say"), nil)
		require.ErrorIs(t, err, context.Canceled)
		assertAllClosed(t, f, 2)
	})
	t.Run("an unknown adapter", func(t *testing.T) {
		t.Parallel()
		_, err := (&provider.Builder{Registry: provider.Registry{}}).Build(t.Context(), parse(t, (&factory{}).registry(), "say"), nil)
		require.ErrorContains(t, err, "no adapter")
	})
}

func assertAllClosed(t *testing.T, f *factory, want int) {
	t.Helper()
	require.Len(t, f.built, want)
	for _, e := range f.built {
		assert.Equal(t, 1, e.closed, e.profile.Kind)
	}
}

func TestContain(t *testing.T) {
	t.Parallel()
	p := &config.Profile{Kind: config.Synthesis, Name: "say"}
	require.NoError(t, provider.Contain(p, nil))
	require.ErrorIs(t, provider.Contain(p, fmt.Errorf("%s: %w", private, context.Canceled)), context.Canceled)
	require.ErrorIs(t, provider.Contain(p, fmt.Errorf("%s: %w", private, content.ErrDiscarded)), content.ErrDiscarded)
	assert.Equal(t, provider.ReasonTimeout, provider.ReasonOf(provider.Contain(p, context.DeadlineExceeded)))
	refused := &provider.Error{Kind: p.Kind, Profile: p.Name, Reason: provider.ReasonRejected, Status: 500}
	for _, err := range []error{
		errors.New(private), fmt.Errorf("%s: %w", private, refused), fmt.Errorf("%s: %w", private, context.Canceled),
		fmt.Errorf("%s: %w", private, content.ErrDiscarded), fmt.Errorf("%s: %w", private, context.DeadlineExceeded),
	} {
		assert.NotContains(t, provider.Contain(p, err).Error(), private)
	}
	assert.EqualError(t, provider.Contain(p, refused), "synthesis provider say: rejected (HTTP 500)")
}
