// Package smartturn tells a finished turn from a pause for thought with
// Smart Turn, which listens to how it was said.
package smartturn

import (
	"context"
	"encoding/binary"
	"io"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/onnx"
	"github.com/lowaa/slop-factory/slop-voice/internal/onnxprovider"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

const (
	// Name is what a profile calls the adapter.
	Name = "smart-turn"
	// File is the model's.
	File = "smart-turn.onnx"
	// threads makes an answer quick, which the speaker is waiting for.
	threads = 4
)

// Adapter runs the model with the engine that engine makes.
func Adapter(engine func() *onnx.Engine) *provider.Adapter {
	return &provider.Adapter{
		Info: config.AdapterInfo{Kinds: []config.Kind{config.TurnDetection}, Local: true},
		Load: func(ctx context.Context, l *provider.Local) (provider.Provider, error) {
			m, err := onnxprovider.Load(ctx, engine(), l, onnx.Model{
				Path: File, Threads: threads,
				Inputs: []string{"input_features"}, Outputs: []string{"logits"},
			})
			if err != nil {
				return nil, err
			}
			return &detector{m}, nil
		},
	}
}

type detector struct{ *onnxprovider.Model }

// EndOfTurn implements provider.TurnDetector.
func (d *detector) EndOfTurn(ctx context.Context, audio *content.Buffer) (bool, error) {
	if audio.Encoding().SampleRate != sampleRate {
		return false, provider.NewError(d.Profile, provider.ReasonInternal)
	}
	heard, err := latest(audio)
	if err != nil {
		return false, err
	}
	in := &onnx.Tensor{Shape: []int64{1, bands, frames}, Float32: shared().features(heard)}
	clear(heard)
	defer in.Clear()
	out, err := d.Run(ctx, in)
	if err != nil {
		return false, err
	}
	if len(out[0].Float32) != 1 {
		return false, provider.NewError(d.Profile, provider.ReasonEngineFailed)
	}
	// It is called logits, but has been through the sigmoid.
	return float64(out[0].Float32[0]) > d.Profile.Threshold, nil
}

// latest is the end of audio, as long as the model hears, with silence before
// it if there is less.
func latest(audio *content.Buffer) ([]float64, error) {
	r, length := audio.Reader(), audio.Len()/content.BytesPerSample
	if over := length - samples; over > 0 {
		if _, err := io.CopyN(io.Discard, r, int64(over)*content.BytesPerSample); err != nil {
			return nil, err
		}
		length = samples
	}
	pcm := make([]byte, length*content.BytesPerSample)
	defer clear(pcm)
	if _, err := io.ReadFull(r, pcm); err != nil {
		return nil, err
	}
	heard := make([]float64, samples)
	for i := range length {
		heard[samples-length+i] = float64(int16(binary.LittleEndian.Uint16(pcm[2*i:]))) / (1 << 15) // #nosec G115 -- the same bits
	}
	return heard, nil
}
