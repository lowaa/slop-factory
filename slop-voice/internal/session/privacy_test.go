package session_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"log"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/openaispeech"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/session"
	"github.com/lowaa/slop-factory/slop-voice/internal/speechtest"
)

// Synthetic content, each piece recognisable wherever it might turn up.
const (
	spokenMarker     = "MARKER-microphone-audio-"
	transcriptMarker = "MARKER-transcript"
	replyMarker      = "MARKER-reply-text"
	speechMarker     = "MARKER-synthesised-speech-"
)

// watch runs a conversation in an empty home and temporary directory, with
// everything logged kept, and then looks for traces of it.
type watch struct {
	hear, say *speechtest.Server
	set       *provider.Set
	session   *session.Session
	logs      bytes.Buffer
	dirs      []string
}

func newWatch(t *testing.T) *watch {
	t.Helper()
	w := &watch{hear: speechtest.New(t), say: speechtest.New(t)}
	w.hear.Transcript = transcriptMarker
	w.say.Audio = []byte(speechMarker)
	r := provider.Registry{openaispeech.Name: openaispeech.Adapter(&openaispeech.Options{})}
	c := speechtest.Config(t, r, openaispeech.Name, w.hear, w.say)
	require.True(t, *c.LocalOnly)
	var err error
	w.set, err = (&provider.Builder{Registry: r}).Build(t.Context(), c, nil)
	require.NoError(t, err)

	for _, name := range []string{"HOME", "TMPDIR", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME"} {
		dir := t.TempDir()
		t.Setenv(name, dir)
		w.dirs = append(w.dirs, dir)
	}
	cwd := t.TempDir()
	t.Chdir(cwd)
	w.dirs = append(w.dirs, cwd)
	was := log.Writer()
	log.SetOutput(&w.logs)
	t.Cleanup(func() { log.SetOutput(was) })
	w.session = session.New(&session.Options{
		Logger: slog.New(slog.NewJSONHandler(&w.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	return w
}

// utterance has been spoken but not yet transcribed.
func (w *watch) utterance(t *testing.T) *session.Utterance {
	t.Helper()
	u, err := w.session.Listen(w.set, nil)
	require.NoError(t, err)
	require.NoError(t, u.Write([]byte(spokenMarker)))
	return u
}

func (w *watch) reply(t *testing.T) *session.Reply {
	t.Helper()
	r, err := w.session.Speak(w.set, nil, &provider.Speech{Text: content.NewText(replyMarker)})
	require.NoError(t, err)
	return r
}

// leftNothing checks that no content can still be read, was logged, or was
// put in errs or on disk.
func (w *watch) leftNothing(t *testing.T, u *session.Utterance, r *session.Reply, errs ...error) {
	t.Helper()
	// Before Close, which discards whatever is left: a turn lets go by itself.
	require.ErrorIs(t, u.Write([]byte{0, 0}), content.ErrDiscarded)
	n, err := r.Read(t.Context(), make([]byte, 1<<10))
	assert.Zero(t, n)
	require.Error(t, err)
	w.session.Close()
	require.NoError(t, w.set.Close())
	seen := w.logs.String()
	assert.Contains(t, seen, "provider call", "the calls were logged at all")
	for _, err := range errs {
		if err != nil {
			seen += err.Error()
		}
	}
	for _, marker := range []string{spokenMarker, transcriptMarker, replyMarker, speechMarker, "MARKER"} {
		for _, form := range []string{marker, hex.EncodeToString([]byte(marker)), base64.StdEncoding.EncodeToString([]byte(marker))[:8]} {
			assert.NotContains(t, strings.ToLower(seen), strings.ToLower(form))
		}
	}
	for _, dir := range w.dirs {
		require.NoError(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				assert.Fail(t, "a file was written", path)
			}
			return err
		}))
	}
}

func readAll(ctx context.Context, r *session.Reply) ([]byte, error) {
	var all []byte
	pcm := make([]byte, 7)
	for {
		n, err := r.Read(ctx, pcm)
		all = append(all, pcm[:n]...)
		if err != nil {
			return all, err
		}
	}
}

func TestNothingIsLeftAfterACompletedTurn(t *testing.T) {
	w := newWatch(t)
	u := w.utterance(t)
	said, err := u.Transcribe(t.Context())
	require.NoError(t, err)
	assert.Equal(t, transcriptMarker, said.Text.Reveal())
	r := w.reply(t)
	heard, end := readAll(t.Context(), r)
	require.ErrorIs(t, end, io.EOF)
	assert.Equal(t, speechMarker, string(heard))
	// The markers did reach the providers, so their absence elsewhere means something.
	assert.Contains(t, w.hear.Requests()[0].Form["file"], spokenMarker)
	assert.Equal(t, replyMarker, w.say.Requests()[0].Form["input"])
	w.leftNothing(t, u, r)
}

// midway answers with some of body, then waits for the caller to go away.
func midway(started chan<- struct{}, body string) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "audio/pcm")
		_, _ = io.WriteString(rw, body)
		rw.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
	}
}

func TestNothingIsLeftAfterAnInterruption(t *testing.T) {
	w := newWatch(t)
	hearing, speaking := make(chan struct{}), make(chan struct{})
	w.hear.Transcribe = midway(hearing, `{"text":"`+transcriptMarker)
	w.say.Speak = midway(speaking, speechMarker)
	u, r := w.utterance(t), w.reply(t)
	ended := make(chan error, 1)
	go func() { _, err := u.Transcribe(context.Background()); ended <- err }()
	<-hearing
	<-speaking
	n, err := r.Read(t.Context(), make([]byte, 4))
	require.NoError(t, err)
	assert.Equal(t, 4, n)
	u.Discard()
	r.Discard()
	heard := <-ended
	require.Error(t, heard)
	_, spoke := readAll(t.Context(), r)
	require.ErrorIs(t, spoke, content.ErrDiscarded)
	w.leftNothing(t, u, r, heard, spoke)
}

func TestNothingIsLeftAfterADisconnect(t *testing.T) {
	w := newWatch(t)
	speaking := make(chan struct{})
	w.say.Speak = midway(speaking, speechMarker)
	u, r := w.utterance(t), w.reply(t)
	<-speaking
	w.session.Close()
	_, spoke := r.Read(t.Context(), make([]byte, 4))
	require.Error(t, spoke)
	w.leftNothing(t, u, r, spoke)
}

func TestNothingIsLeftAfterAProviderFailure(t *testing.T) {
	quoting := func(status int) http.HandlerFunc {
		return func(rw http.ResponseWriter, _ *http.Request) {
			http.Error(rw, "can't process "+transcriptMarker+replyMarker+speechMarker, status)
		}
	}
	for name, h := range map[string]http.HandlerFunc{
		"refused with a quote": quoting(http.StatusBadRequest),
		"an error as a 200":    quoting(http.StatusOK),
		"cut off": func(rw http.ResponseWriter, _ *http.Request) {
			rw.Header().Set("Content-Type", "audio/pcm")
			_, _ = io.WriteString(rw, speechMarker)
			rw.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWatch(t)
			w.hear.Transcribe, w.say.Speak = h, h
			u := w.utterance(t)
			_, heard := u.Transcribe(t.Context())
			require.Error(t, heard)
			r := w.reply(t)
			_, spoke := readAll(t.Context(), r)
			require.Error(t, spoke)
			require.NotErrorIs(t, spoke, io.EOF)
			assert.Len(t, w.hear.Requests(), 1, "no second try")
			assert.Len(t, w.say.Requests(), 1, "and no other provider")
			w.leftNothing(t, u, r, heard, spoke)
		})
	}
}

// An adapter that is careless with its errors, or panics, still leaks nothing.
func TestACarelessAdapterQuotesNothing(t *testing.T) {
	for name, set := range map[string]*provider.Set{
		"panics": scripted(t, &voice{
			transcribe: func(context.Context, *content.Buffer) (content.Text, error) { panic(transcriptMarker) },
			synthesise: func(context.Context, *provider.Speech, provider.Sink) error { panic(replyMarker) },
		}),
		"quotes": scripted(t, &voice{
			transcribe: func(context.Context, *content.Buffer) (content.Text, error) {
				return content.NewText(transcriptMarker), errors.New(transcriptMarker)
			},
			synthesise: func(context.Context, *provider.Speech, provider.Sink) error { return errors.New(replyMarker) },
		}),
	} {
		t.Run(name, func(t *testing.T) { careless(t, set) })
	}
}

func careless(t *testing.T, set *provider.Set) {
	w := newWatch(t)
	require.NoError(t, w.set.Close())
	w.set = set
	u := w.utterance(t)
	_, heard := u.Transcribe(t.Context())
	assert.Equal(t, provider.ReasonInternal, provider.ReasonOf(heard))
	r := w.reply(t)
	_, spoke := readAll(t.Context(), r)
	assert.Equal(t, provider.ReasonInternal, provider.ReasonOf(spoke))
	w.leftNothing(t, u, r, heard, spoke)
}
