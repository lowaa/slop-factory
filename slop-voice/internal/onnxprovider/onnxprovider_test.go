package onnxprovider_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/onnx"
	"github.com/lowaa/slop-factory/slop-voice/internal/onnxhost"
	"github.com/lowaa/slop-factory/slop-voice/internal/onnxprovider"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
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

// runtime's model answers with its input, if it is positive.
type runtime struct{}

func (runtime) Load(m *onnxhost.Model) (onnxhost.Session, error) {
	_, err := os.Stat(m.Path)
	return runtime{}, err
}
func (runtime) Close() error { return nil }

func (runtime) Run(_ context.Context, in []*onnxhost.Tensor) ([]*onnxhost.Tensor, error) {
	if in[0].Float32[0] < 0 {
		return nil, errors.New("it can't")
	}
	return []*onnxhost.Tensor{{Shape: []int64{1}, Float32: []float32{in[0].Float32[0]}}}, nil
}

func load(t *testing.T, file, card string) (*onnxprovider.Model, error) {
	t.Helper()
	dir := t.TempDir()
	self, err := os.Executable()
	require.NoError(t, err)
	require.NoError(t, os.Symlink(self, filepath.Join(dir, onnx.Program)))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "model.onnx"), nil, 0o600))
	return onnxprovider.Load(t.Context(),
		onnx.New(&onnx.Options{Dir: dir, Env: []string{"GORACE=atexit_sleep_ms=0"}}),
		&provider.Local{Profile: &config.Profile{Kind: config.TurnDetection, Name: "turns"}, Dir: dir, Card: card},
		onnx.Model{Path: file, Inputs: []string{"in"}, Outputs: []string{"out"}, Threads: 1})
}

func TestRunsAModel(t *testing.T) {
	t.Parallel()
	m, err := load(t, "model.onnx", "")
	require.NoError(t, err)
	require.NoError(t, m.Ready(t.Context()))
	assert.Empty(t, m.Card())
	run := func(x float32) ([]*onnx.Tensor, error) {
		return m.Run(t.Context(), &onnx.Tensor{Shape: []int64{1}, Float32: []float32{x}})
	}
	out, err := run(3)
	require.NoError(t, err)
	assert.Equal(t, []float32{3}, out[0].Float32)
	_, err = run(-1)
	require.EqualError(t, err, "turn_detection provider turns: engine_failed")
	require.NoError(t, m.Close())
	require.Error(t, m.Ready(t.Context()), "it is gone")
}

func TestSaysWhyItCannotLoad(t *testing.T) {
	t.Parallel()
	_, err := load(t, "model.onnx", "0000:03:00.0")
	require.EqualError(t, err, "turn_detection provider turns: device_unavailable")
	_, err = load(t, "missing.onnx", "")
	require.EqualError(t, err, "turn_detection provider turns: engine_failed")
}
