// Package modeltest is made-up models for tests: a server to install them
// from, and an engine that "runs" them by saying what is in their file, which
// shows which model did the work.
package modeltest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/models"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

const (
	// Adapter is what the engine is registered as.
	Adapter = "test-engine"
	// Weights is the name of each model's one file.
	Weights = "weights.bin"
)

// Server serves the models' files.
type Server struct {
	URL string

	mu    sync.Mutex
	files map[string]http.HandlerFunc
	asked []string
}

// NewServer is a running server, stopped when the test ends.
func NewServer(t testing.TB) *Server {
	t.Helper()
	s := &Server{files: map[string]http.HandlerFunc{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.asked = append(s.asked, r.URL.Path)
		h := s.files[r.URL.Path]
		s.mu.Unlock()
		if h == nil {
			http.NotFound(w, r)
			return
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	s.URL = srv.URL
	return s
}

// Asked is the paths requested so far.
func (s *Server) Asked() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.asked...)
}

// Handle has h answer for path.
func (s *Server) Handle(path string, h http.HandlerFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[path] = h
}

// Model is a model whose weights are says, and serves them.
func (s *Server) Model(name string, kind config.Kind, says string) *config.Model {
	path := "/" + name + "/" + Weights
	s.Handle(path, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(says)) })
	sum := sha256.Sum256([]byte(says))
	m := &config.Model{
		Name: name, Kind: kind, Adapter: Adapter, Licence: "MIT", Devices: []string{"cpu", "gpu"},
		Files: []*config.File{{Name: Weights, URL: s.URL + path, Size: int64(len(says)), SHA256: hex.EncodeToString(sum[:])}},
	}
	if kind == config.Synthesis {
		m.Voices = []string{"amy", "bob"}
	}
	return m
}

// Catalogue is a catalogue of those models.
func Catalogue(all ...*config.Model) *config.Catalogue {
	c := &config.Catalogue{Models: map[string]*config.Model{}, Presets: map[string]*config.Preset{}}
	for _, m := range all {
		c.Models[m.Name] = m
	}
	return c
}

// Install puts m in store.
func Install(t testing.TB, store *models.Store, m *config.Model) {
	t.Helper()
	_, err := store.Install(t.Context(), m, nil)
	require.NoError(t, err)
}

// Damage changes the installed weights of m under dir, but not their size.
func Damage(t testing.TB, dir string, m *config.Model) {
	t.Helper()
	path := filepath.Join(dir, m.Name, m.Version(), Weights)
	was, err := os.ReadFile(path) // #nosec G304 -- the test's own
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte(strings.Repeat("?", len(was))), 0o600)) // #nosec G703 -- as above
}

// Engine is an adapter of transcription and synthesis that keeps count.
type Engine struct {
	mu     sync.Mutex
	open   map[string]int
	loads  map[string]int
	OnLoad func(ctx context.Context, l *provider.Local) error
	// OnReady answers each readiness check.
	OnReady func(p *config.Profile) error
	// OnTranscribe is run by a transcription, before it answers.
	OnTranscribe func(ctx context.Context, says string)
	// OnClose is what closing a provider answers, once it is closed.
	OnClose error
	// Elsewhere is the card it claims to run on, if not the one it was given.
	Elsewhere string
}

// Registry has the engine alone.
func (e *Engine) Registry() provider.Registry {
	return provider.Registry{Adapter: {Info: config.AdapterInfo{Kinds: []config.Kind{config.Transcription, config.Synthesis}, Local: true}, Load: e.load}}
}

// Open is how many are loaded and not closed of the model that says says,
// and Loads how many ever were.
func (e *Engine) Open(says string) int { e.mu.Lock(); defer e.mu.Unlock(); return e.open[says] }

// Loads is described at Open.
func (e *Engine) Loads(says string) int { e.mu.Lock(); defer e.mu.Unlock(); return e.loads[says] }

func (e *Engine) count(says string, by int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.open == nil {
		e.open, e.loads = map[string]int{}, map[string]int{}
	}
	e.open[says] += by
	e.loads[says] += max(by, 0)
}

func (e *Engine) load(ctx context.Context, l *provider.Local) (provider.Provider, error) {
	if e.OnLoad != nil {
		if err := e.OnLoad(ctx, l); err != nil {
			return nil, err
		}
	}
	raw, err := os.ReadFile(filepath.Join(l.Dir, Weights))
	card := l.Card
	if e.Elsewhere != "" {
		card = e.Elsewhere
	}
	e.count(string(raw), 1)
	return &loaded{engine: e, profile: l.Profile, says: string(raw), card: card}, err
}

type loaded struct {
	engine     *Engine
	profile    *config.Profile
	says, card string
}

func (l *loaded) Card() string { return l.card }
func (l *loaded) Close() error { l.engine.count(l.says, -1); return l.engine.OnClose }

func (l *loaded) Ready(context.Context) error {
	if l.engine.OnReady != nil {
		return l.engine.OnReady(l.profile)
	}
	return nil
}

func (l *loaded) Transcribe(ctx context.Context, _ *provider.Recording) (*provider.Transcription, error) {
	if l.engine.OnTranscribe != nil {
		l.engine.OnTranscribe(ctx, l.says)
	}
	return &provider.Transcription{Text: content.NewText(l.says)}, ctx.Err()
}

func (*loaded) Encoding() content.Format { return content.Format{SampleRate: 1000} }

func (l *loaded) Synthesise(ctx context.Context, _ *provider.Speech, out provider.Sink) error {
	return out.Write(ctx, []byte(l.says))
}
