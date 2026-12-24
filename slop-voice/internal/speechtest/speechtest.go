// Package speechtest is a speech server for tests: it answers as an
// OpenAI-compatible one does, with what the test gives it.
package speechtest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// Model is the one model the server says it has.
const Model = "stub-model"

// Server is the stub. Set its fields before it is called.
type Server struct {
	URL string
	// Transcript answers a transcription, and Audio a synthesis.
	Transcript string
	Audio      []byte
	// Models, Transcribe and Speak replace an answer, after the request is
	// recorded.
	Models, Transcribe, Speak http.HandlerFunc

	mu       sync.Mutex
	requests []*Request
}

// Request is one the server got.
type Request struct {
	Path, Authorization string
	// Form is a transcription's fields, its file under "file", or a
	// synthesis's JSON.
	Form map[string]string
}

// New is a running server, stopped when the test ends.
func New(t testing.TB) *Server {
	t.Helper()
	s := &Server{Transcript: "stub transcript", Audio: []byte{1, 0, 2, 0}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models", s.answer(nil, func() http.HandlerFunc { return s.Models }, func(w http.ResponseWriter) {
		_, _ = fmt.Fprintf(w, `{"data":[{"id":"other"},{"id":%q}]}`, Model)
	}))
	mux.HandleFunc("POST /v1/audio/transcriptions", s.answer(readForm, func() http.HandlerFunc { return s.Transcribe }, func(w http.ResponseWriter) {
		_ = json.NewEncoder(w).Encode(map[string]string{"text": s.Transcript})
	}))
	mux.HandleFunc("POST /v1/audio/speech", s.answer(readJSON, func() http.HandlerFunc { return s.Speak }, func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "audio/pcm")
		_, _ = w.Write(s.Audio)
	}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	s.URL = srv.URL + "/v1"
	return s
}

func (s *Server) answer(read func(*http.Request) map[string]string, override func() http.HandlerFunc, usual func(http.ResponseWriter)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got := &Request{Path: r.URL.Path, Authorization: r.Header.Get("Authorization")}
		if read != nil {
			got.Form = read(r)
		}
		s.mu.Lock()
		s.requests = append(s.requests, got)
		s.mu.Unlock()
		if h := override(); h != nil {
			h(w, r)
			return
		}
		usual(w)
	}
}

// readForm reads the upload part by part: http's own form parsing may put
// a file on disk, which these tests look for.
func readForm(r *http.Request) map[string]string {
	form := map[string]string{}
	parts, err := r.MultipartReader()
	if err != nil {
		return form
	}
	for {
		p, err := parts.NextPart()
		if err != nil {
			return form
		}
		raw, _ := io.ReadAll(p)
		form[p.FormName()] = string(raw)
	}
}

func readJSON(r *http.Request) map[string]string {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	form := map[string]string{}
	for name, value := range body {
		form[name] = fmt.Sprint(value)
	}
	return form
}

// Requests are those so far.
func (s *Server) Requests() []*Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*Request(nil), s.requests...)
}

// Config is a local-only config that uses transcribe for transcription and
// speak for synthesis, with the voices amy and bob.
func Config(t testing.TB, r provider.Registry, adapter string, transcribe, speak *Server) *config.Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), config.FileName)
	require.NoError(t, os.WriteFile(path, []byte(YAML(adapter, transcribe, speak)), 0o600))
	c, err := config.Load(&config.Source{Path: path, Adapters: r.Infos()})
	require.NoError(t, err)
	return c
}

// YAML is the text of Config.
func YAML(adapter string, transcribe, speak *Server) string {
	return fmt.Sprintf(`
selected: {transcription: hear, synthesis: say}
transcription:
  hear: {adapter: %[1]s, model: %[2]s, endpoint: %[3]q}
synthesis:
  say: {adapter: %[1]s, model: %[2]s, endpoint: %[4]q, voices: [amy, bob]}
`, adapter, Model, transcribe.URL, speak.URL)
}
