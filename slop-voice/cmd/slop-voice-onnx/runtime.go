package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"slices"

	ort "github.com/yalue/onnxruntime_go"

	"github.com/lowaa/slop-factory/slop-voice/internal/onnxhost"
)

type runtime struct{}

func newRuntime(library string) (*runtime, error) {
	ort.SetSharedLibraryPath(library)
	if err := ort.InitializeEnvironment(); err != nil {
		return nil, err
	}
	return &runtime{}, nil
}

// Load implements onnxhost.Runtime.
func (*runtime) Load(m *onnxhost.Model) (onnxhost.Session, error) {
	o, err := ort.NewSessionOptions()
	if err != nil {
		return nil, err
	}
	defer func() { _ = o.Destroy() }()
	if err := o.SetIntraOpNumThreads(m.Threads); err != nil {
		return nil, err
	}
	s, err := open(m, o)
	if err != nil {
		return nil, err
	}
	return &session{s: s, outputs: len(m.Outputs) + len(m.Inner)}, nil
}

func open(m *onnxhost.Model, o *ort.SessionOptions) (*ort.DynamicAdvancedSession, error) {
	if len(m.Inner) == 0 {
		return ort.NewDynamicAdvancedSession(m.Path, m.Inputs, m.Outputs, o)
	}
	more := onnxhost.Revealing(m.Inner)
	f, err := os.Open(m.Path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	model := make([]byte, info.Size(), info.Size()+int64(len(more)))
	if _, err := io.ReadFull(f, model); err != nil {
		return nil, err
	}
	defer debug.FreeOSMemory() // it is as big as the model, and only needed here
	return ort.NewDynamicAdvancedSessionWithONNXData(append(model, more...), m.Inputs, slices.Concat(m.Outputs, m.Inner), o)
}

type session struct {
	s       *ort.DynamicAdvancedSession
	outputs int
}

// Close implements onnxhost.Session.
func (s *session) Close() error { return s.s.Destroy() }

// Run implements onnxhost.Session.
func (s *session) Run(ctx context.Context, inputs []*onnxhost.Tensor) (_ []*onnxhost.Tensor, err error) {
	o, err := ort.NewRunOptions()
	if err != nil {
		return nil, err
	}
	stopped := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { defer close(stopped); _ = o.Terminate() })
	defer func() {
		if !stop() {
			<-stopped // it is still using o
		}
		_ = o.Destroy()
	}()
	in, out := make([]ort.Value, 0, len(inputs)), make([]ort.Value, s.outputs)
	defer func() {
		for _, v := range slices.Concat(in, out) {
			if v != nil {
				err = errors.Join(err, v.Destroy())
			}
		}
	}()
	for _, t := range inputs {
		v, err := value(t)
		if err != nil {
			return nil, err
		}
		in = append(in, v)
	}
	if err := s.s.RunWithOptions(in, out, o); err != nil {
		return nil, err
	}
	answers := make([]*onnxhost.Tensor, len(out))
	for i, v := range out {
		t, ok := v.(*ort.Tensor[float32])
		if !ok {
			return nil, fmt.Errorf("output %d isn't float32", i)
		}
		answers[i] = &onnxhost.Tensor{Shape: slices.Clone(t.GetShape()), Float32: slices.Clone(t.GetData())}
		clear(t.GetData())
	}
	return answers, nil
}

func value(t *onnxhost.Tensor) (ort.Value, error) {
	if t.Int64 != nil {
		return ort.NewTensor(ort.NewShape(t.Shape...), t.Int64)
	}
	return ort.NewTensor(ort.NewShape(t.Shape...), t.Float32)
}
