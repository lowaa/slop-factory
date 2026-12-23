// Package pihome gives pi a home of its own: a configuration with one model,
// Slop Voice's relay, and none of the user's logins, settings or sessions. It
// is written once, before there is anything to say, and handles no content.
package pihome

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

const (
	// Model is the one model, as pi is asked for it. The relay puts the
	// configured model's name in its place, which pi could misread: it takes
	// what follows a colon for a thinking level.
	Model = provider + "/" + modelID
	// KeyEnv names the variable a session's relay key is given in.
	KeyEnv = "SLOP_VOICE_RELAY_KEY"

	provider = "slop-voice"
	modelID  = "summary"
)

// Options configures New.
type Options struct {
	// RelayURL is the API that pi calls for its model.
	RelayURL string
	// ContextTokens and MaxTokens bound a request and its answer.
	ContextTokens, MaxTokens int
}

// Home is the directory. Close removes it.
type Home struct{ dir string }

// New makes the directory, readable by the user alone.
func New(o *Options) (*Home, error) {
	dir, err := os.MkdirTemp("", "slop-voice-pi-")
	if err != nil {
		return nil, err
	}
	h := &Home{dir: dir}
	if err := h.fill(o); err != nil {
		return nil, errors.Join(err, h.Close())
	}
	return h, nil
}

func (h *Home) fill(o *Options) error {
	free := map[string]int{"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0}
	for name, v := range map[string]any{
		"models.json": map[string]any{"providers": map[string]any{provider: map[string]any{
			"baseUrl": o.RelayURL, "api": "openai-completions", "apiKey": "$" + KeyEnv,
			"models": []any{map[string]any{
				"id": modelID, "name": modelID, "reasoning": false, "input": []string{"text"},
				"contextWindow": o.ContextTokens, "maxTokens": o.MaxTokens, "cost": free,
			}},
		}}},
		"settings.json": map[string]any{
			"collapseChangelog": true, "enableInstallTelemetry": false, "enableAnalytics": false,
			// A listener is waiting: a second try would come too late.
			"retry":      map[string]any{"enabled": false},
			"compaction": map[string]any{"enabled": false},
		},
	} {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(h.dir, name), b, 0o600); err != nil {
			return err
		}
	}
	return os.Mkdir(h.WorkDir(), 0o700)
}

// AgentDir is pi's configuration directory.
func (h *Home) AgentDir() string { return h.dir }

// WorkDir is an empty directory for pi to run in.
func (h *Home) WorkDir() string { return filepath.Join(h.dir, "work") }

// Close removes the directory. No session is running by then.
func (h *Home) Close() error { return os.RemoveAll(h.dir) }
