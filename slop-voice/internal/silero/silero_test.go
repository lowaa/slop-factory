package silero_test

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/onnx"
	"github.com/lowaa/slop-factory/slop-voice/internal/onnxhost"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/silero"
)

// TestMain is the engine when a test runs a copy of it under that name.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) != onnx.Program {
		os.Exit(m.Run())
	}
	if onnxhost.Serve(os.Stdin, os.Stdout, runtime{}) != nil {
		os.Exit(1)
	}
}

// runtime's model answers with what shows that it got the right input: the
// first sample it hears again, plus how often it has been asked, which it
// keeps in its state.
type runtime struct{}

func (runtime) Load(m *onnxhost.Model) (onnxhost.Session, error) {
	if _, err := os.Stat(m.Path); err != nil {
		return nil, err
	}
	return runtime{}, nil
}
func (runtime) Close() error { return nil }

func (runtime) Run(_ context.Context, in []*onnxhost.Tensor) ([]*onnxhost.Tensor, error) {
	heard, state, rate := in[0], in[1], in[2]
	if len(heard.Float32) != 576 || len(state.Float32) != 256 || rate.Int64[0] != 16000 || len(rate.Shape) != 1 {
		return nil, errors.New("not what the model takes")
	}
	if heard.Float32[575] < 0 {
		os.Exit(3)
	}
	// A copy: the host clears what a run was given.
	next := &onnxhost.Tensor{Shape: state.Shape, Float32: slices.Clone(state.Float32)}
	next.Float32[0]++
	return []*onnxhost.Tensor{
		{Shape: []int64{1, 1}, Float32: []float32{heard.Float32[0] + next.Float32[0]}}, next,
	}, nil
}

var profile = &config.Profile{Kind: config.SpeechDetection, Name: "ears", Timeout: time.Minute}

func load(t *testing.T, card string) (provider.SpeechDetector, error) {
	t.Helper()
	dir := t.TempDir()
	self, err := os.Executable()
	require.NoError(t, err)
	require.NoError(t, os.Symlink(self, filepath.Join(dir, onnx.Program)))
	require.NoError(t, os.WriteFile(filepath.Join(dir, silero.File), nil, 0o600))
	a := silero.Adapter(func() *onnx.Engine {
		return onnx.New(&onnx.Options{Dir: dir, Env: []string{"GORACE=atexit_sleep_ms=0"}})
	})
	p, err := a.Load(t.Context(), &provider.Local{Profile: profile, Dir: dir, Card: card})
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() { assert.NoError(t, p.Close()) })
	return p.(provider.SpeechDetector), nil
}

// sound is n samples of the same level.
func sound(n int, level int16) []byte {
	var pcm []byte
	for range n {
		pcm = binary.LittleEndian.AppendUint16(pcm, uint16(level))
	}
	return pcm
}

func TestDetect(t *testing.T) {
	t.Parallel()
	d, err := load(t, "")
	require.NoError(t, err)
	require.NoError(t, d.Ready(t.Context()))
	s, err := d.Detect(content.Format{SampleRate: 16000})
	require.NoError(t, err)
	other, err := d.Detect(content.Format{SampleRate: 16000})
	require.NoError(t, err)
	assert.Equal(t, 512, s.Frame())
	for _, step := range []struct {
		pcm  []byte
		want []float64
	}{
		{sound(511, 1<<14), nil},
		{sound(1, 1<<14), []float64{1}}, // silence came before the first
		{sound(1100, 1<<13), []float64{2.5, 3.25}},
		{sound(436, 0), []float64{4.25}},
	} {
		got, err := s.Push(t.Context(), step.pcm)
		require.NoError(t, err)
		assert.Equal(t, step.want, got)
	}
	got, err := other.Push(t.Context(), sound(512, 0))
	require.NoError(t, err)
	assert.Equal(t, []float64{1}, got, "each microphone has its own memory")

	_, err = s.Push(t.Context(), sound(512, -1))
	require.EqualError(t, err, "speech_detection provider ears: engine_failed")
	_, err = other.Push(t.Context(), sound(512, 0))
	require.NoError(t, err, "a crash costs one call")
	require.NoError(t, s.Close())
	require.NoError(t, other.Close())
}

func TestWhatItCant(t *testing.T) {
	t.Parallel()
	_, err := load(t, "0000:03:00.0")
	require.EqualError(t, err, "speech_detection provider ears: device_unavailable")
	d, err := load(t, "")
	require.NoError(t, err)
	_, err = d.Detect(content.Format{SampleRate: 24000})
	require.EqualError(t, err, "speech_detection provider ears: internal")
}
