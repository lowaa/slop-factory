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
