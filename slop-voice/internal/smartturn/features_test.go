package smartturn

import (
	"encoding/json"
	"math"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
)

// signal is reference.py's: silence, then a rising tone that comes and goes,
// with noise.
func signal() []float64 {
	made := make([]float64, samples)
	seed := uint32(1)
	for i := 3 * sampleRate; i < samples; i++ {
		seed = seed*1664525 + 1013904223
		t := float64(i) / sampleRate
		made[i] = 0.4*math.Sin(2*math.Pi*(150*t+90*t*t))*math.Abs(math.Sin(5*t)) + 0.02*(float64(seed>>16)/32768-1)
	}
	return made
}

func TestFeaturesAreTheModelsOwn(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("testdata/reference.json")
	require.NoError(t, err)
	var want []float64
	require.NoError(t, json.Unmarshal(raw, &want))
	require.Len(t, want, (bands*frames+96)/97)
	got := shared().features(signal())
	for i, w := range want {
		assert.InDelta(t, w, got[i*97], 1e-4, "value %d", i*97)
	}
}

func TestSilenceHasFeatures(t *testing.T) {
	t.Parallel()
	for _, v := range shared().features(make([]float64, samples)) {
		require.InDelta(t, -1.5, v, 1e-6)
	}
}

func TestShortAudioComesLast(t *testing.T) {
	t.Parallel()
	b := content.NewBuffer(content.Format{SampleRate: sampleRate}, 100)
	require.NoError(t, b.Append([]byte{0, 0x40, 0, 0xc0}))
	heard, err := latest(b)
	require.NoError(t, err)
	require.Len(t, heard, samples)
	assert.Equal(t, []float64{0, 0.5, -0.5}, heard[samples-3:])
}

func BenchmarkFeatures(b *testing.B) {
	s := signal()
	for b.Loop() {
		shared().features(s)
	}
}
