// Package openaispeech is the adapter for servers with OpenAI's speech
// API, whether on this machine or elsewhere: /audio/transcriptions,
// /audio/speech and /models under the profile's endpoint.
package openaispeech

import (
	"context"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/openaiapi"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// Name is what a profile's adapter setting calls it.
const Name = "openai-compatible"

// Adapter registers it.
func Adapter() *provider.Adapter {
	return &provider.Adapter{
		Info: config.AdapterInfo{Kinds: []config.Kind{config.Transcription, config.Synthesis}},
		New: func(_ context.Context, p *config.Profile) (provider.Provider, error) {
			c, err := openaiapi.New(p)
			if err != nil {
				return nil, err
			}
			if p.Kind == config.Synthesis {
				return &synthesiser{Client: c}, nil
			}
			return &transcriber{Client: c}, nil
		},
	}
}
