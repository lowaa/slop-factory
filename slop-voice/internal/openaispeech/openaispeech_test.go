package openaispeech_test

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/openaispeech"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/speechtest"
)

const marker = "MARKER-private-words"

var registry = provider.Registry{openaispeech.Name: openaispeech.Adapter()}

func build(t *testing.T, s *speechtest.Server, change func(*config.Config)) *provider.Set {
	t.Helper()
	c := speechtest.Config(t, registry, openaispeech.Name, s, s)
	if change != nil {
		change(c)
	}
	set, err := (&provider.Builder{Registry: registry}).Build(t.Context(), c, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, set.Close()) })
	return set
}

func transcriber(t *testing.T, s *speechtest.Server, change func(*config.Config)) provider.Transcriber {
	t.Helper()
	p, _, err := build(t, s, change).Transcriber("")
	require.NoError(t, err)
	return p
}

func synthesiser(t *testing.T, s *speechtest.Server, change func(*config.Config)) provider.Synthesiser {
	t.Helper()
	p, _, err := build(t, s, change).Synthesiser("")
	require.NoError(t, err)
	return p
}

func quick(c *config.Config) {
	c.Transcription["hear"].Timeout = 50 * time.Millisecond
	c.Synthesis["say"].Timeout = 50 * time.Millisecond
}

func speech(t *testing.T, pcm string) *content.Buffer {
	t.Helper()
	b := content.NewBuffer(content.Format{SampleRate: 16000}, 1<<20)
	require.NoError(t, b.Append([]byte(pcm)))
	return b
}

func utterance(t *testing.T, pcm string, vocabulary ...content.Text) *provider.Recording {
	t.Helper()
	return &provider.Recording{Audio: speech(t, pcm), Vocabulary: vocabulary}
}

type sink struct {
	got []byte
	err error
}

func (s *sink) Write(_ context.Context, pcm []byte) error {
	s.got = append(s.got, pcm...)
	return s.err
}

func assertReason(t *testing.T, err error, want provider.Reason) {
	t.Helper()
	var known *provider.Error
	require.ErrorAs(t, err, &known)
	assert.Equal(t, want, known.Reason)
	assert.NotContains(t, err.Error(), "MARKER")
	assert.NotContains(t, err.Error(), "127.0.0.1")
}

func TestTranscribeUploadsAWAV(t *testing.T) {
	t.Parallel()
	s := speechtest.New(t)
	s.Transcript = marker
	said, err := transcriber(t, s, nil).Transcribe(t.Context(), utterance(t, "abcdef", content.NewText("Slop Voice"), content.NewText("Connect")))
	require.NoError(t, err)
	assert.Equal(t, marker, said.Text.Reveal())
	require.Len(t, s.Requests(), 1)
	got := s.Requests()[0]
	assert.Equal(t, speechtest.Model, got.Form["model"])
	assert.Equal(t, "json", got.Form["response_format"])
	assert.Equal(t, "Slop Voice, Connect.", got.Form["prompt"])
	assert.Nil(t, said.Words, "it doesn't say how sure it is")
	assert.Empty(t, got.Authorization)
	wav := []byte(got.Form["file"])
	require.Len(t, wav, 44+6)
	assert.Equal(t, "RIFF", string(wav[:4]))
	assert.Equal(t, uint32(36+6), binary.LittleEndian.Uint32(wav[4:]))
	assert.Equal(t, "WAVEfmt ", string(wav[8:16]))
	assert.Equal(t, uint32(16000), binary.LittleEndian.Uint32(wav[24:]))
	assert.Equal(t, uint32(32000), binary.LittleEndian.Uint32(wav[28:]))
	assert.Equal(t, uint32(6), binary.LittleEndian.Uint32(wav[40:]))
	assert.Equal(t, "abcdef", string(wav[44:]))
}

func TestSynthesiseStreamsWholeSamples(t *testing.T) {
	t.Parallel()
	s := speechtest.New(t)
	s.Speak = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "audio/pcm")
		for _, part := range []string{"a", "bcd", "ef"} { // split inside samples
			_, _ = io.WriteString(w, part)
			w.(http.Flusher).Flush()
		}
	}
	p := synthesiser(t, s, nil)
	assert.Equal(t, content.Format{SampleRate: 24000}, p.Encoding())
	out := &sink{}
	require.NoError(t, p.Synthesise(t.Context(), &provider.Speech{Text: content.NewText(marker), Voice: "bob"}, out))
	assert.Equal(t, "abcdef", string(out.got))
	require.Len(t, s.Requests(), 1)
	asked := map[string]string{"model": speechtest.Model, "input": marker, "voice": "bob", "response_format": "pcm"}
	assert.Equal(t, asked, s.Requests()[0].Form)

	require.NoError(t, p.Synthesise(t.Context(), &provider.Speech{Text: content.NewText(marker), Voice: "bob", Rate: 1.25}, out))
	asked["speed"] = "1.25"
	assert.Equal(t, asked, s.Requests()[1].Form)
}

func TestReady(t *testing.T) {
	t.Parallel()
	s := speechtest.New(t)
	require.NoError(t, transcriber(t, s, nil).Ready(t.Context()))
	assertReason(t, transcriber(t, s, func(c *config.Config) { c.Transcription["hear"].Model = "nope" }).Ready(t.Context()), provider.ReasonModelNotFound)
	for _, r := range s.Requests() {
		assert.Equal(t, "/v1/models", r.Path, "asked for nothing else")
	}
}

// Every way a provider can fail is a reason, and none repeats its words.
func TestFailures(t *testing.T) {
	t.Parallel()
	status := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { http.Error(w, marker, code) }
	}
	answer := func(kind, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", kind)
			_, _ = io.WriteString(w, body)
		}
	}
	cut := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "audio/pcm")
		w.Header().Set("Content-Length", "100")
		_, _ = io.WriteString(w, marker)
	}
	hang := func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	hangAfterSome := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/pcm")
		_, _ = io.WriteString(w, marker)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}
	for name, tc := range map[string]struct {
		handler     http.HandlerFunc
		transcribe  provider.Reason
		synthesise  provider.Reason
		status      int
		shortenWait bool
	}{
		"unauthorised": {handler: status(401), transcribe: provider.ReasonUnauthorised, synthesise: provider.ReasonUnauthorised, status: 401},
		"forbidden":    {handler: status(403), transcribe: provider.ReasonUnauthorised, synthesise: provider.ReasonUnauthorised, status: 403},
		"server error": {handler: status(500), transcribe: provider.ReasonRejected, synthesise: provider.ReasonRejected, status: 500},
		"redirect": {handler: func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/"+marker, http.StatusTemporaryRedirect)
		},
			transcribe: provider.ReasonRejected, synthesise: provider.ReasonRejected, status: 307},
		"not JSON or audio": {handler: answer("text/html", marker), transcribe: provider.ReasonBadResponse, synthesise: provider.ReasonBadResponse},
		"other JSON":        {handler: answer("application/json", `{"error":"`+marker+`"}`), transcribe: provider.ReasonBadResponse, synthesise: provider.ReasonBadResponse},
		"oversized":         {handler: answer("application/json", `{"text":"`+strings.Repeat("x", 4<<20)+`"}`), transcribe: provider.ReasonBadResponse, synthesise: provider.ReasonBadResponse},
		"no such type":      {handler: answer("audio/;;", marker), transcribe: provider.ReasonBadResponse, synthesise: provider.ReasonBadResponse},
		"half a sample":     {handler: answer("audio/pcm", "abc"), transcribe: provider.ReasonBadResponse, synthesise: provider.ReasonBadResponse},
		"nothing":           {handler: answer("audio/pcm", ""), transcribe: provider.ReasonBadResponse, synthesise: provider.ReasonBadResponse},
		"cut off":           {handler: cut, transcribe: provider.ReasonUnreachable, synthesise: provider.ReasonUnreachable},
		"no answer":         {handler: hang, transcribe: provider.ReasonTimeout, synthesise: provider.ReasonTimeout, shortenWait: true},
		"stalls part-way":   {handler: hangAfterSome, transcribe: provider.ReasonTimeout, synthesise: provider.ReasonTimeout, shortenWait: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := speechtest.New(t)
			s.Transcribe, s.Speak = tc.handler, tc.handler
			var change func(*config.Config)
			if tc.shortenWait {
				change = quick
			}
			said, err := transcriber(t, s, change).Transcribe(t.Context(), utterance(t, "ab"))
			assertReason(t, err, tc.transcribe)
			assert.Nil(t, said)
			var known *provider.Error
			require.ErrorAs(t, err, &known)
			assert.Equal(t, tc.status, known.Status)
			err = synthesiser(t, s, change).Synthesise(t.Context(), &provider.Speech{Text: content.NewText(marker)}, &sink{})
			assertReason(t, err, tc.synthesise)
		})
	}
}

func TestUnreachable(t *testing.T) {
	t.Parallel()
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	s := &speechtest.Server{URL: gone.URL + "/v1"}
	assertReason(t, transcriber(t, s, nil).Ready(t.Context()), provider.ReasonUnreachable)
}

func TestSlowListenersArentATimeout(t *testing.T) {
	t.Parallel()
	s := speechtest.New(t)
	s.Audio = make([]byte, 64<<10)
	// The stub has to answer within it, however busy the machine is.
	const timeout = 500 * time.Millisecond
	waited := false
	out := sinkFunc(func(ctx context.Context) error {
		if waited {
			return nil
		}
		waited = true
		// Past the provider's timeout, which must not be running.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(timeout + 100*time.Millisecond):
			return nil
		}
	})
	require.NoError(t, synthesiser(t, s, func(c *config.Config) { c.Synthesis["say"].Timeout = timeout }).
		Synthesise(t.Context(), &provider.Speech{}, out))
}

type sinkFunc func(context.Context) error

func (f sinkFunc) Write(ctx context.Context, _ []byte) error { return f(ctx) }

func TestCancellationAndDiscard(t *testing.T) {
	t.Parallel()
	s := speechtest.New(t)
	ctx, cancel := context.WithCancel(t.Context())
	s.Transcribe = func(_ http.ResponseWriter, r *http.Request) { cancel(); <-r.Context().Done() }
	_, err := transcriber(t, s, nil).Transcribe(ctx, utterance(t, "ab"))
	require.ErrorIs(t, err, context.Canceled)

	gone := speech(t, "ab")
	gone.Discard()
	_, err = transcriber(t, s, nil).Transcribe(t.Context(), &provider.Recording{Audio: gone})
	require.ErrorIs(t, err, content.ErrDiscarded)

	err = synthesiser(t, s, nil).Synthesise(t.Context(), &provider.Speech{}, &sink{err: content.ErrDiscarded})
	require.ErrorIs(t, err, content.ErrDiscarded)
}

func TestCredentials(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := func(name, text string, mode os.FileMode) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
		require.NoError(t, os.Chmod(path, mode))
		return path
	}
	use := func(path string) func(*config.Config) {
		return func(c *config.Config) { c.Transcription["hear"].CredentialFile = path }
	}
	s := speechtest.New(t)
	require.NoError(t, transcriber(t, s, use(file("good", "sk-key\n", 0o600))).Ready(t.Context()))
	assert.Equal(t, "Bearer sk-key", s.Requests()[0].Authorization)
	for name, path := range map[string]string{
		"missing":          filepath.Join(dir, "none"),
		"others can read":  file("open", "sk-MARKER", 0o644),
		"empty":            file("empty", "\n", 0o600),
		"more than a key":  file("two", "sk-MARKER\nX: y", 0o600),
		"not a plain file": dir,
	} {
		_, _, err := build(t, s, use(path)).Transcriber("")
		require.Error(t, err, name)
		assertReason(t, err, provider.ReasonCredentialUnavailable)
	}
	assert.Len(t, s.Requests(), 1, "nothing is sent without the credential")
}

// A local profile's name could be made to resolve elsewhere after it was
// checked, so the connection itself is held to this machine.
func TestALocalProfileCannotLeaveTheMachine(t *testing.T) {
	t.Parallel()
	c := speechtest.Config(t, registry, openaispeech.Name, &speechtest.Server{URL: "http://127.0.0.1:9/v1"}, speechtest.New(t))
	p := *c.Transcription["hear"]
	set, err := (&provider.Builder{Registry: registry}).Build(t.Context(), c, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = set.Close() })
	elsewhere, err := config.Parse([]byte(fmt.Sprintf("local_only: false\nselected: {transcription: hear}\ntranscription:\n  hear: {adapter: %s, model: m, endpoint: 'https://192.0.2.1', sends_off_host: true}", openaispeech.Name)),
		&config.Source{Adapters: registry.Infos()})
	require.NoError(t, err)
	c.Transcription["hear"].Endpoint = elsewhere.Transcription["hear"].Endpoint
	assert.False(t, p.Destination().OffHost)
	with, _, err := set.Transcriber("")
	require.NoError(t, err)
	assertReason(t, with.Ready(t.Context()), provider.ReasonDestinationRefused)
}
