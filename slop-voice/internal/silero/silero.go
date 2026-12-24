// Package silero detects speech with Silero VAD.
package silero

import (
	"context"
	"encoding/binary"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/onnx"
	"github.com/lowaa/slop-factory/slop-voice/internal/onnxprovider"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

const (
	// Name is what a profile calls the adapter.
	Name = "silero"
	// File is the model's.
	File = "silero_vad.onnx"

	sampleRate = 16000
	frame      = 512
	// before is how much of the last frame the model hears again.
	before = 64
	memory = 2 * 128
)

// Adapter runs the model with the engine that engine makes.
func Adapter(engine func() *onnx.Engine) *provider.Adapter {
	return &provider.Adapter{
		Info: config.AdapterInfo{Kinds: []config.Kind{config.SpeechDetection}, Local: true},
		Load: func(ctx context.Context, l *provider.Local) (provider.Provider, error) {
			m, err := onnxprovider.Load(ctx, engine(), l, onnx.Model{
				Path: File, Threads: 1,
				Inputs: []string{"input", "state", "sr"}, Outputs: []string{"output", "stateN"},
			})
			if err != nil {
				return nil, err
			}
			return &detector{m}, nil
		},
	}
}

type detector struct{ *onnxprovider.Model }

// Detect implements provider.SpeechDetector.
func (d *detector) Detect(f content.Format) (provider.SpeechStream, error) {
	if f.SampleRate != sampleRate {
		return nil, provider.NewError(d.Profile, provider.ReasonInternal)
	}
	return &stream{
		d: d, heard: make([]float32, before, before+frame),
		state: &onnx.Tensor{Shape: []int64{2, 1, memory / 2}, Float32: make([]float32, memory)},
	}, nil
}

type stream struct {
	d     *detector
	heard []float32 // the end of the last frame, and what there is of the next
	state *onnx.Tensor
}

// Frame implements provider.SpeechStream.
func (*stream) Frame() int { return frame }

// Close implements provider.SpeechStream.
func (s *stream) Close() error {
	clear(s.heard[:cap(s.heard)])
	s.state.Clear()
	return nil
}

// Push implements provider.SpeechStream.
func (s *stream) Push(ctx context.Context, pcm []byte) ([]float64, error) {
	var likely []float64
	for ; len(pcm) >= content.BytesPerSample; pcm = pcm[content.BytesPerSample:] {
		s.heard = append(s.heard, float32(int16(binary.LittleEndian.Uint16(pcm)))/(1<<15)) // #nosec G115 -- the same bits
		if len(s.heard) < before+frame {
			continue
		}
		l, err := s.listen(ctx)
		if err != nil {
			return nil, err
		}
		likely = append(likely, l)
		s.heard = s.heard[:copy(s.heard, s.heard[frame:])]
	}
	return likely, nil
}

func (s *stream) listen(ctx context.Context) (float64, error) {
	out, err := s.d.Run(ctx,
		&onnx.Tensor{Shape: []int64{1, before + frame}, Float32: s.heard},
		s.state,
		&onnx.Tensor{Shape: []int64{1}, Int64: []int64{sampleRate}}, // the runtime's binding refuses one with no dimensions
	)
	if err != nil {
		return 0, err
	}
	if len(out[0].Float32) != 1 || len(out[1].Float32) != memory {
		return 0, provider.NewError(s.d.Profile, provider.ReasonEngineFailed)
	}
	s.state.Clear()
	s.state.Float32 = out[1].Float32
	return float64(out[0].Float32[0]), nil
}
