package whisper_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/testfifo"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/placed"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/whisper"
)

const (
	small = "0000:12:00.0"
	big   = "0000:03:00.0"
)

// TestMain is the engine's programs when a test runs a copy of it as them.
func TestMain(m *testing.M) {
	switch filepath.Base(os.Args[0]) {
	case whisper.Program:
		serve(os.Getenv("FAKE_DIR"))
	case "vulkan_cards":
		// Not in the order of the bus.
		fmt.Printf("0 %s\n2 %s\n", small, big)
	default:
		os.Exit(m.Run())
	}
}

// serve does what the model's file says.
func serve(dir string) {
	arg := func(name string) string { return os.Args[slices.Index(os.Args, name)+1] }
	model, err := os.ReadFile(arg("--model"))
	if err != nil {
		os.Exit(3)
	}
	does := string(model)
	if does == "broken" {
		os.Exit(3)
	}
	started, _ := json.Marshal(map[string]any{"env": os.Environ(), "args": os.Args[1:]})
	_ = os.WriteFile(filepath.Join(dir, "started"), started, 0o600)
	if held := map[string]string{"on the big card": big, "on the small card": small}[does]; held != "" {
		info := filepath.Join(dir, "proc", fmt.Sprint(os.Getpid()), "fdinfo")
		_ = os.MkdirAll(info, 0o700)
		other := map[string]string{big: small, small: big}[held]
		_ = os.WriteFile(filepath.Join(info, "4"), []byte("pos:\t0\ndrm-pdev:\t"+other+"\ndrm-memory-vram:\t900 KiB\n"), 0o600)
		_ = os.WriteFile(filepath.Join(info, "5"), []byte("pos:\t0\ndrm-pdev:\t"+held+"\ndrm-memory-vram:\t600000 KiB\n"), 0o600)
	}
	l, err := net.Listen("unix", arg("--host"))
	if err != nil {
		os.Exit(3)
	}
	var asked, loaded atomic.Bool
	http.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		if !asked.Swap(true) { // still loading
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		loaded.Store(true)
	})
	http.HandleFunc("POST /inference", func(w http.ResponseWriter, r *http.Request) {
		f, _, err := r.FormFile("file")
		if err != nil || !loaded.Load() {
			os.Exit(3)
		}
		fields, _ := json.Marshal(r.MultipartForm.Value)
		_ = os.WriteFile(filepath.Join(dir, "asked"), fields, 0o600)
		wav, _ := io.ReadAll(f)
		switch pcm := string(wav[44:]); pcm {
		case "crash!":
			os.Exit(3)
		case "refuse":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"text": "secret"}`))
		case "halves":
			w.Header().Set("Content-Length", "1000")
			_, _ = w.Write([]byte(`{"text": "secret`))
			_ = http.NewResponseController(w).Flush()
			os.Exit(3)
		case "babble":
			_, _ = w.Write([]byte(`{"secret`))
		case "wait..":
			say(dir, "waiting")
			<-r.Context().Done()
			say(dir, "cancelled")
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"text": pcm + r.FormValue("prompt") + r.FormValue("response_format") + r.FormValue("temperature"),
				"segments": []any{
					segment(" Merge ticket #234,", " Merge", 0.9, " ticket", 0.8, " #", 0.7, "2", 0.6, "34", 0.95, ",", 0.1),
					segment(" don't", " don", 0.5, "'t", 0.99),
					segment(""),
				},
			})
		}
	})
	// The first to ask gets no answer, as from an engine not yet listening:
	// otherwise only a slow start would show what that does.
	if first, err := l.Accept(); err == nil {
		_ = first.Close()
	}
	_ = http.Serve(l, nil)
}

func segment(text string, tokens ...any) map[string]any {
	words := []any{}
	for i := 0; i < len(tokens); i += 2 {
		words = append(words, map[string]any{"word": tokens[i], "probability": tokens[i+1]})
	}
	return map[string]any{"text": text, "words": words}
}

// say writes a line to the FIFO the test holds (testfifo.Held), so it
// never waits and is never missed.
func say(dir, what string) {
	f, err := os.OpenFile(filepath.Join(dir, "says"), os.O_WRONLY, 0)
	if err != nil {
		os.Exit(4)
	}
	_, _ = f.WriteString(what + "\n")
	_ = f.Close()
}

type rig struct {
	dir     string
	profile *config.Profile
	adapter *provider.Adapter
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{dir: t.TempDir(), profile: &config.Profile{Kind: config.Transcription, Name: "here", Timeout: time.Minute}}
	self, err := os.Executable()
	require.NoError(t, err)
	for _, program := range []string{whisper.Program, "vulkan_cards"} {
		require.NoError(t, os.Symlink(self, filepath.Join(r.dir, program)))
	}
	r.adapter = whisper.Adapter(&placed.Options{
		Dir: r.dir, Proc: filepath.Join(r.dir, "proc"),
		Env: []string{"FAKE_DIR=" + r.dir, "GORACE=atexit_sleep_ms=0"},
	})
	return r
}

func (r *rig) load(t *testing.T, model, card string) (provider.Transcriber, error) {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, whisper.File), []byte(model), 0o600))
	p, err := r.adapter.Load(t.Context(), &provider.Local{Profile: r.profile, Dir: dir, Card: card})
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() { assert.NoError(t, p.Close()) })
	assert.Equal(t, card, p.(provider.Placed).Card())
	return p.(provider.Transcriber), nil
}

// started is how the engine was last started.
func (r *rig) started(t *testing.T) (env, args []string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(r.dir, "started"))
	require.NoError(t, err)
	var s struct{ Env, Args []string }
	require.NoError(t, json.Unmarshal(raw, &s))
	return s.Env, s.Args
}

func recording(t *testing.T, pcm string, vocabulary ...string) *provider.Recording {
	t.Helper()
	r := &provider.Recording{Audio: content.NewBuffer(content.Format{SampleRate: 16000}, 100)}
	require.NoError(t, r.Audio.Append([]byte(pcm)))
	for _, v := range vocabulary {
		r.Vocabulary = append(r.Vocabulary, content.NewText(v))
	}
	return r
}

func reason(t *testing.T, want provider.Reason, err error) {
	t.Helper()
	var known *provider.Error
	require.ErrorAs(t, err, &known)
	assert.Equal(t, want, known.Reason)
	assert.NotContains(t, err.Error(), "secret")
}

func TestTranscribe(t *testing.T) {
	t.Setenv("SECRET_KEY", "ours")
	r := newRig(t)
	w, err := r.load(t, "on the cpu", "")
	require.NoError(t, err)
	require.NoError(t, w.Ready(t.Context()))
	said, err := w.Transcribe(t.Context(), recording(t, "sounds", "Slop Voice", "Tailscale"))
	require.NoError(t, err)
	assert.Equal(t, "Merge ticket #234, don't", said.Text.Reveal())
	words := map[string]float64{}
	for _, w := range said.Words {
		words[w.Text.Reveal()] = w.Confidence
	}
	assert.Equal(t, map[string]float64{"Merge": 0.9, "ticket": 0.8, "#234,": 0.6, "don't": 0.5}, words)

	raw, err := os.ReadFile(filepath.Join(r.dir, "asked"))
	require.NoError(t, err)
	var asked map[string][]string
	require.NoError(t, json.Unmarshal(raw, &asked))
	assert.Equal(t, []string{"true"}, asked["no_language_probabilities"], "they take as long again as the words")

	env, args := r.started(t)
	assert.NotContains(t, strings.Join(env, " "), "ours")
	assert.Contains(t, env, "GGML_VK_VISIBLE_DEVICES=")
	assert.Contains(t, args, "--no-gpu")
}

func TestNothingIsLeft(t *testing.T) {
	run := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", run)
	r := newRig(t)
	w, err := r.load(t, "on the cpu", "")
	require.NoError(t, err)
	made, err := os.ReadDir(run)
	require.NoError(t, err)
	require.Len(t, made, 1)
	info, err := made[0].Info()
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm(), "nobody else may reach the engine")
	require.NoError(t, w.Close())
	made, err = os.ReadDir(run)
	require.NoError(t, err)
	assert.Empty(t, made)
	_, err = w.Transcribe(t.Context(), recording(t, "sounds"))
	reason(t, provider.ReasonEngineFailed, err)
}

func TestACrashCostsOneCall(t *testing.T) {
	t.Parallel()
	w, err := newRig(t).load(t, "on the cpu", "")
	require.NoError(t, err)
	for _, wrong := range []string{"crash!", "refuse", "halves", "babble"} {
		_, err = w.Transcribe(t.Context(), recording(t, wrong))
		reason(t, provider.ReasonEngineFailed, err)
		_, err = w.Transcribe(t.Context(), recording(t, "sounds"))
		require.NoError(t, err, "after %s", wrong)
	}
}

func TestWhereItRuns(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	_, err := r.load(t, "on the big card", big)
	require.NoError(t, err)
	env, args := r.started(t)
	assert.Contains(t, env, "GGML_VK_VISIBLE_DEVICES=2")
	assert.NotContains(t, args, "--no-gpu")
	for name, tc := range map[string]struct{ model, card string }{
		"on the CPU instead":     {"on the cpu", big},
		"on the other card":      {"on the small card", big},
		"not one Vulkan has":     {"on the big card", "0000:99:00.0"},
		"on a card, not the CPU": {"on the big card", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := newRig(t).load(t, tc.model, tc.card)
			reason(t, provider.ReasonDeviceUnavailable, err)
		})
	}
}

func TestWhatDoesntStart(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	_, err := r.load(t, "broken", "")
	reason(t, provider.ReasonEngineFailed, err)
	require.NoError(t, os.Remove(filepath.Join(r.dir, whisper.Program)))
	_, err = r.load(t, "on the cpu", "")
	reason(t, provider.ReasonEngineNotInstalled, err)
	require.NoError(t, os.Remove(filepath.Join(r.dir, "vulkan_cards")))
	_, err = r.load(t, "on the big card", big)
	reason(t, provider.ReasonEngineNotInstalled, err)
	require.NoError(t, os.WriteFile(filepath.Join(r.dir, "vulkan_cards"), []byte("#!/bin/sh\necho '2 "+big+"'\nexit 1\n"), 0o700)) // #nosec G306 -- a program
	_, err = r.load(t, "on the big card", big)
	reason(t, provider.ReasonDeviceUnavailable, err)
}

func TestNeedsSomewhereForItsSocket(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(t.TempDir(), "missing"))
	_, err := newRig(t).load(t, "on the cpu", "")
	reason(t, provider.ReasonInternal, err)
}

func TestGivingUpStopsTheEngine(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	says := testfifo.Held(t, filepath.Join(r.dir, "says"))
	w, err := r.load(t, "on the cpu", "")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	failed := make(chan error, 1)
	go func() {
		_, err := w.Transcribe(ctx, recording(t, "wait.."))
		failed <- err
	}()
	hear := func() string {
		said, err := says.ReadLine(t.Context())
		require.NoError(t, err)
		return said
	}
	assert.Equal(t, "waiting", hear())
	cancel()
	require.ErrorIs(t, <-failed, context.Canceled)
	assert.Equal(t, "cancelled", hear())
}
