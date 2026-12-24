// Package onnxprovider is what providers that run one ONNX model on the CPU
// have in common.
package onnxprovider

import (
	"context"
	"path/filepath"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/onnx"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// Model is a loaded model with the engine it has to itself. It implements all
// of provider.Placed.
type Model struct {
	Profile *config.Profile
	engine  *onnx.Engine
	session *onnx.Session
}

// Load loads m, whose Path is within l's directory, and takes engine over.
func Load(ctx context.Context, engine *onnx.Engine, l *provider.Local, m onnx.Model) (*Model, error) {
	if l.Card != "" {
		_ = engine.Close()
		return nil, provider.NewError(l.Profile, provider.ReasonDeviceUnavailable)
	}
	m.Path = filepath.Join(l.Dir, m.Path)
	session, err := engine.Load(ctx, &m)
	if err != nil {
		_ = engine.Close()
		return nil, provider.EngineFailure(l.Profile, err)
	}
	return &Model{Profile: l.Profile, engine: engine, session: session}, nil
}

// Card implements provider.Placed.
func (*Model) Card() string { return "" }

// Ready implements provider.Provider.
func (m *Model) Ready(ctx context.Context) error {
	return provider.EngineFailure(m.Profile, m.engine.Ready(ctx))
}

// Close implements provider.Provider.
func (m *Model) Close() error { return m.engine.Close() }

// Run is the session's, with its error as the profile's.
func (m *Model) Run(ctx context.Context, inputs ...*onnx.Tensor) ([]*onnx.Tensor, error) {
	outputs, err := m.session.Run(ctx, inputs...)
	return outputs, provider.EngineFailure(m.Profile, err)
}
