package session_test

import (
	"context"
	"io"
	"log/slog"
	"math"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/openaispeech"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/session"
	"github.com/lowaa/slop-factory/slop-voice/internal/speechtest"
)

// voice is a scripted provider of both directions.
type voice struct {
	transcribe func(ctx context.Context, audio *content.Buffer) (content.Text, error)
	synthesise func(ctx context.Context, s *provider.Speech, out provider.Sink) error
}

func (*voice) Ready(context.Context) error { return nil }
func (*voice) Close() error                { return nil }
func (*voice) Encoding() content.Format    { return content.Format{SampleRate: 1000} }
func (v *voice) Transcribe(ctx context.Context, b *provider.Recording) (*provider.Transcription, error) {
	text, err := v.transcribe(ctx, b.Audio)
	return &provider.Transcription{Text: text}, err
}
func (v *voice) Synthesise(ctx context.Context, s *provider.Speech, out provider.Sink) error {
	return v.synthesise(ctx, s, out)
}

func scripted(t *testing.T, v *voice) *provider.Set {
	t.Helper()
	r := provider.Registry{"scripted": {
		Info: config.AdapterInfo{Kinds: []config.Kind{config.Transcription, config.Synthesis}, Local: true},
		New:  func(context.Context, *config.Profile) (provider.Provider, error) { return v, nil },
	}}
	c, err := config.Parse([]byte(`
selected: {transcription: hear, synthesis: say}
transcription: {hear: {adapter: scripted, model: m}}
synthesis: {say: {adapter: scripted, model: m, voices: [amy, bob]}}
`), &config.Source{Adapters: r.Infos()})
	require.NoError(t, err)
	set, err := (&provider.Builder{Registry: r}).Build(t.Context(), c, nil)
	require.NoError(t, err)
	return set
}

func open(t *testing.T, o session.Options) *session.Session {
	t.Helper()
	o.Logger = slog.New(slog.DiscardHandler)
	s := session.New(&o)
	t.Cleanup(s.Close)
	return s
}

func TestAnUtteranceIsBounded(t *testing.T) {
	t.Parallel()
	s := open(t, session.Options{MaxUtterance: time.Second})
	u, err := s.Listen(scripted(t, &voice{}), nil)
	require.NoError(t, err)
	assert.Equal(t, 16000, u.Encoding().SampleRate)
	require.NoError(t, u.Write(make([]byte, 32000)))
	require.ErrorIs(t, u.Write(make([]byte, 2)), content.ErrFull)
}

func TestTheVoiceIsOneTheProfileLists(t *testing.T) {
	t.Parallel()
	var got []string
	set := scripted(t, &voice{synthesise: func(_ context.Context, s *provider.Speech, _ provider.Sink) error {
		got = append(got, s.Voice)
		return nil
	}})
	s := open(t, session.Options{})
	for _, asked := range []string{"", "bob"} {
		r, err := s.Speak(set, nil, &provider.Speech{Voice: asked})
		require.NoError(t, err)
		_, err = r.Read(t.Context(), make([]byte, 2))
		require.ErrorIs(t, err, io.EOF)
	}
	assert.Equal(t, []string{"amy", "bob"}, got)
	_, err := s.Speak(set, nil, &provider.Speech{Voice: "eve"})
	require.ErrorIs(t, err, session.ErrNoVoice)
}

func TestTheRateAndPronunciationsAreChecked(t *testing.T) {
	t.Parallel()
	var got []*provider.Speech
	set := scripted(t, &voice{synthesise: func(_ context.Context, s *provider.Speech, _ provider.Sink) error {
		got = append(got, s)
		return nil
	}})
	s := open(t, session.Options{})
	own := map[string]string{"kubectl": "cube control"}
	for _, rate := range []float32{0, 0.5, 2} {
		r, err := s.Speak(set, nil, &provider.Speech{Rate: rate, Pronunciations: own})
		require.NoError(t, err)
		_, err = r.Read(t.Context(), make([]byte, 2))
		require.ErrorIs(t, err, io.EOF)
	}
	require.Len(t, got, 3)
	assert.InDelta(t, 2, got[2].Rate, 0)
	assert.Equal(t, own, got[2].Pronunciations)
	for _, rate := range []float32{-1, 0.49, 2.01, float32(math.NaN()), float32(math.Inf(1))} {
		_, err := s.Speak(set, nil, &provider.Speech{Rate: rate})
		require.ErrorIs(t, err, session.ErrRate)
	}
	_, err := s.Speak(set, nil, &provider.Speech{Pronunciations: map[string]string{"MARKER": "/MARKER1/"}})
	require.ErrorIs(t, err, session.ErrPronunciations)
	assert.NotContains(t, err.Error(), "MARKER")
	assert.Len(t, got, 3)
}

func TestTheCallerMayReuseItsPronunciations(t *testing.T) {
	t.Parallel()
	changed := make(chan struct{})
	var got map[string]string
	set := scripted(t, &voice{synthesise: func(_ context.Context, s *provider.Speech, _ provider.Sink) error {
		<-changed
		got = s.Pronunciations
		return nil
	}})
	own := map[string]string{"kubectl": "cube control"}
	r, err := open(t, session.Options{}).Speak(set, nil, &provider.Speech{Pronunciations: own})
	require.NoError(t, err)
	clear(own)
	close(changed)
	_, err = r.Read(t.Context(), make([]byte, 2))
	require.ErrorIs(t, err, io.EOF)
	assert.Equal(t, map[string]string{"kubectl": "cube control"}, got)
}

func TestAnUnknownProfileIsRefused(t *testing.T) {
	t.Parallel()
	s := open(t, session.Options{})
	set := scripted(t, &voice{})
	_, err := s.Listen(set, &session.Choice{Profile: "nobody"})
	require.ErrorIs(t, err, provider.ErrNotOffered)
	_, err = s.Speak(set, &session.Choice{Profile: "nobody"}, &provider.Speech{})
	require.ErrorIs(t, err, provider.ErrNotOffered)
}

func TestSynthesisWaitsForTheListener(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		wrote := 0
		set := scripted(t, &voice{synthesise: func(ctx context.Context, _ *provider.Speech, out provider.Sink) error {
			for range 100 {
				if err := out.Write(ctx, make([]byte, 1000)); err != nil {
					return err
				}
				wrote++
			}
			return nil
		}})
		s := session.New(&session.Options{Logger: slog.New(slog.DiscardHandler), MaxAhead: time.Second})
		defer s.Close()
		r, err := s.Speak(set, nil, &provider.Speech{})
		require.NoError(t, err)
		assert.Equal(t, 1000, r.Encoding().SampleRate)
		synctest.Wait()
		assert.Equal(t, 2, wrote, "one second of it")
		r.Discard()
		synctest.Wait()
		assert.Equal(t, 2, wrote)
		_, err = r.Read(t.Context(), make([]byte, 2))
		require.ErrorIs(t, err, content.ErrDiscarded)
	})
}

// Close is what lets a provider be freed: nothing may be using it after.
func TestCloseWaitsForProviders(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		stubborn := func(ctx context.Context) error {
			<-ctx.Done()
			<-release
			return ctx.Err()
		}
		set := scripted(t, &voice{
			transcribe: func(ctx context.Context, _ *content.Buffer) (content.Text, error) {
				return content.Text{}, stubborn(ctx)
			},
			synthesise: func(ctx context.Context, _ *provider.Speech, _ provider.Sink) error { return stubborn(ctx) },
		})
		s := session.New(&session.Options{Logger: slog.New(slog.DiscardHandler)})
		u, err := s.Listen(set, nil)
		require.NoError(t, err)
		heard := make(chan error, 1)
		go func() { _, err := u.Transcribe(t.Context()); heard <- err }()
		_, err = s.Speak(set, nil, &provider.Speech{})
		require.NoError(t, err)
		synctest.Wait()
		closed := make(chan struct{})
		go func() { s.Close(); close(closed) }()
		synctest.Wait()
		select {
		case <-closed:
			t.Fatal("closed while a provider was still in use")
		default:
		}
		close(release)
		<-closed
		require.ErrorIs(t, <-heard, context.Canceled)

		_, err = s.Listen(set, nil)
		require.ErrorIs(t, err, session.ErrClosed)
		_, err = s.Speak(set, nil, &provider.Speech{})
		require.ErrorIs(t, err, session.ErrClosed)
		_, err = u.Transcribe(t.Context())
		require.ErrorIs(t, err, session.ErrClosed)
	})
}

func TestAnInterruptedTranscriptionHasNoAnswer(t *testing.T) {
	t.Parallel()
	var u *session.Utterance
	set := scripted(t, &voice{transcribe: func(context.Context, *content.Buffer) (content.Text, error) {
		u.Discard()
		return content.NewText("too late"), nil
	}})
	u, err := open(t, session.Options{}).Listen(set, nil)
	require.NoError(t, err)
	said, err := u.Transcribe(t.Context())
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, said)
}

// The audio's length is sent ahead of it, so it can't grow meanwhile.
func TestAudioThatComesTooLateIsRefused(t *testing.T) {
	t.Parallel()
	var u *session.Utterance
	set := scripted(t, &voice{transcribe: func(_ context.Context, b *content.Buffer) (content.Text, error) {
		assert.ErrorIs(t, u.Write([]byte{1, 2}), content.ErrSealed)
		assert.Equal(t, 2, b.Len())
		return content.Text{}, nil
	}})
	u, err := open(t, session.Options{}).Listen(set, nil)
	require.NoError(t, err)
	require.NoError(t, u.Write([]byte{1, 2}))
	_, err = u.Transcribe(t.Context())
	require.NoError(t, err)
}

func TestTheCallersContextStopsATranscription(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	set := scripted(t, &voice{transcribe: func(ctx context.Context, _ *content.Buffer) (content.Text, error) {
		cancel()
		<-ctx.Done()
		return content.Text{}, ctx.Err()
	}})
	u, err := open(t, session.Options{}).Listen(set, nil)
	require.NoError(t, err)
	_, err = u.Transcribe(ctx)
	require.ErrorIs(t, err, context.Canceled)
}

// A conversation outlives the providers it began with: each utterance and
// each reply takes the set of the moment.
func TestSynthesisChangesMidConversation(t *testing.T) {
	t.Parallel()
	hear, first, second := speechtest.New(t), speechtest.New(t), speechtest.New(t)
	first.Audio, second.Audio = []byte("11"), []byte("22")
	r := provider.Registry{openaispeech.Name: openaispeech.Adapter(&openaispeech.Options{})}
	s := open(t, session.Options{})
	for i, say := range []*speechtest.Server{first, second} {
		set, err := (&provider.Builder{Registry: r}).Build(t.Context(), speechtest.Config(t, r, openaispeech.Name, hear, say), nil)
		require.NoError(t, err)
		u, err := s.Listen(set, nil)
		require.NoError(t, err)
		require.NoError(t, u.Write([]byte("ab")))
		_, err = u.Transcribe(t.Context())
		require.NoError(t, err)
		reply, err := s.Speak(set, nil, &provider.Speech{})
		require.NoError(t, err)
		heard, end := readAll(t.Context(), reply)
		require.ErrorIs(t, end, io.EOF)
		assert.Equal(t, say.Audio, heard)
		assert.Len(t, hear.Requests(), i+1, "the same transcription provider")
	}
}

func TestAClosedSessionLeavesTheProvidersFree(t *testing.T) {
	t.Parallel()
	set := scripted(t, &voice{})
	s := open(t, session.Options{})
	s.Close()
	_, err := s.Listen(set, nil)
	require.ErrorIs(t, err, session.ErrClosed)
	_, err = s.Speak(set, nil, &provider.Speech{})
	require.ErrorIs(t, err, session.ErrClosed)
	require.NoError(t, set.Close())
	_, err = set.Acquire()
	require.ErrorIs(t, err, provider.ErrRetired, "neither still holds it")
}
