package smartturn_test

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/onnx"
	"github.com/lowaa/slop-factory/slop-voice/internal/onnxhost"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/smartturn"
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

// runtime's model answers with how much of what it hears is loud, and crashes
// if all of it is the same. To a second of sound it gives two answers.
type runtime struct{}

func (runtime) Load(*onnxhost.Model) (onnxhost.Session, error) { return runtime{}, nil }
func (runtime) Close() error                                   { return nil }

func (runtime) Run(_ context.Context, in []*onnxhost.Tensor) ([]*onnxhost.Tensor, error) {
	const bands, frames = 80, 800
	heard := in[0].Float32
	if len(in) != 1 || len(heard) != bands*frames {
		return nil, errors.New("not what the model takes")
	}
	loud := 0
	for frame := range frames {
		var most float32 = -10
		for band := range bands {
			most = max(most, heard[band*frames+frame])
		}
		if most > 0.5 {
			loud++
		}
	}
	if loud == 0 {
		os.Exit(3)
	}
	if loud < 150 {
		return []*onnxhost.Tensor{{Shape: []int64{1, 2}, Float32: []float32{1, 1}}}, nil
	}
	return []*onnxhost.Tensor{{Shape: []int64{1, 1}, Float32: []float32{float32(loud) / frames}}}, nil
}

func load(t *testing.T, card string) (provider.TurnDetector, error) {
	t.Helper()
	dir := t.TempDir()
	self, err := os.Executable()
	require.NoError(t, err)
	require.NoError(t, os.Symlink(self, filepath.Join(dir, onnx.Program)))
	a := smartturn.Adapter(func() *onnx.Engine {
		return onnx.New(&onnx.Options{Dir: dir, Env: []string{"GORACE=atexit_sleep_ms=0"}})
	})
	p, err := a.Load(t.Context(), &provider.Local{Dir: dir, Card: card, Profile: &config.Profile{
		Kind: config.TurnDetection, Name: "turns", Timeout: time.Minute, Threshold: 0.5,
	}})
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() { assert.NoError(t, p.Close()) })
	return p.(provider.TurnDetector), nil
}

// audio is seconds of silence and of a tone by turns.
func audio(t *testing.T, seconds ...int) *content.Buffer {
	t.Helper()
	b := content.NewBuffer(content.Format{SampleRate: 16000}, 1<<20)
	for i, s := range seconds {
		var pcm []byte
		for at := range s * 16000 {
			level := 0.0
			if i%2 != 0 {
				level = 9000 * math.Sin(float64(at)/5)
			}
			pcm = binary.LittleEndian.AppendUint16(pcm, uint16(int16(level)))
		}
		require.NoError(t, b.Append(pcm))
	}
	return b
}

func TestEndOfTurn(t *testing.T) {
	t.Parallel()
	d, err := load(t, "")
	require.NoError(t, err)
	require.NoError(t, d.Ready(t.Context()))
	for name, tc := range map[string]struct {
		seconds []int
		want    bool
	}{
		"mostly loud":                   {[]int{3, 5}, true},
		"mostly silent":                 {[]int{5, 3}, false},
		"short, with silence before it": {[]int{0, 3}, false},
		"only the last 8 seconds count": {[]int{0, 9, 5}, false},
		"and all of them":               {[]int{9, 5}, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			done, err := d.EndOfTurn(t.Context(), audio(t, tc.seconds...))
			require.NoError(t, err)
			assert.Equal(t, tc.want, done)
		})
	}
}

func TestWhatGoesWrong(t *testing.T) {
	t.Parallel()
	_, err := load(t, "0000:03:00.0")
	require.EqualError(t, err, "turn_detection provider turns: device_unavailable")
	d, err := load(t, "")
	require.NoError(t, err)
	_, err = d.EndOfTurn(t.Context(), content.NewBuffer(content.Format{SampleRate: 24000}, 10))
	require.EqualError(t, err, "turn_detection provider turns: internal")
	_, err = d.EndOfTurn(t.Context(), audio(t, 8))
	require.EqualError(t, err, "turn_detection provider turns: engine_failed")
	_, err = d.EndOfTurn(t.Context(), audio(t, 0, 2))
	require.NoError(t, err, "a crash costs one call")
	_, err = d.EndOfTurn(t.Context(), audio(t, 0, 1))
	require.EqualError(t, err, "turn_detection provider turns: engine_failed", "two answers are none")
	gone := audio(t, 0, 1)
	gone.Discard()
	_, err = d.EndOfTurn(t.Context(), gone)
	assert.Error(t, err)
}
