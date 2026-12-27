package voicetest_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/voicetest"
)

func TestItHearsAScriptFirst(t *testing.T) {
	t.Parallel()
	registry := voicetest.Registry("Merge ticket 2.")
	p, err := registry[voicetest.Adapter].New(t.Context(), nil)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, p.Close()) })
	ears, ok := p.(provider.Transcriber)
	require.True(t, ok)
	format := content.Format{SampleRate: 1000}
	audio := content.NewBuffer(format, 4000)
	require.NoError(t, audio.Append(make([]byte, 3000)))
	first, err := ears.Transcribe(t.Context(), &provider.Recording{Audio: audio})
	require.NoError(t, err)
	assert.Equal(t, "Merge ticket 2.", first.Text.Reveal())
	require.Len(t, first.Words, 3)
	assert.InDelta(t, 1, first.Words[0].Confidence, 0)
	then, err := ears.Transcribe(t.Context(), &provider.Recording{Audio: audio})
	require.NoError(t, err)
	assert.Equal(t, "heard 1.5 seconds", then.Text.Reveal())
}

func TestItHearsLoudnessAndLength(t *testing.T) {
	t.Parallel()
	registry := voicetest.Registry()
	c, err := config.Parse([]byte(voicetest.Config), &config.Source{Adapters: registry.Infos()})
	require.NoError(t, err)
	set, err := (&provider.Builder{Registry: registry}).Build(t.Context(), c, nil)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, set.Close()) })

	format := content.Format{SampleRate: 1000}
	ears, _, err := set.SpeechDetector("")
	require.NoError(t, err)
	s, err := ears.Detect(format)
	require.NoError(t, err)
	require.Equal(t, 20, s.Frame())
	loud := bytes.Repeat([]byte{0, 8}, 25)
	frames, err := s.Push(t.Context(), append(make([]byte, 50), loud...))
	require.NoError(t, err)
	assert.Equal(t, []float64{0, 1}, frames)
	require.NoError(t, s.Close())

	turns, _, err := set.TurnDetector("")
	require.NoError(t, err)
	for ms, want := range map[int]bool{1400: false, 1500: true} {
		said := content.NewBuffer(format, 4000)
		require.NoError(t, said.Append(make([]byte, 2*ms)))
		done, err := turns.EndOfTurn(t.Context(), said)
		require.NoError(t, err)
		assert.Equal(t, want, done, "%d ms", ms)
	}
}

func TestItSummarisesByAScriptAndThenFails(t *testing.T) {
	t.Parallel()
	registry := voicetest.Scripted(&voicetest.Script{Answers: []string{"Mars", "Venus"}})
	p, err := registry[voicetest.Adapter].New(t.Context(), nil)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, p.Close()) })
	writer, ok := p.(provider.Summariser)
	require.True(t, ok)
	for _, want := range []string{"Mars", "Venus"} {
		answer, err := writer.Summarise(t.Context(), &provider.Prompt{})
		require.NoError(t, err)
		assert.Equal(t, want, answer.Reveal())
	}
	_, err = writer.Summarise(t.Context(), &provider.Prompt{})
	require.Error(t, err)
}
