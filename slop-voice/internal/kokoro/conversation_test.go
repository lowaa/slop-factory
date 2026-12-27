package kokoro_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/devices"
	"github.com/lowaa/slop-factory/slop-voice/internal/kokoro"
	"github.com/lowaa/slop-factory/slop-voice/internal/kokorotest"
	"github.com/lowaa/slop-factory/slop-voice/internal/models"
	"github.com/lowaa/slop-factory/slop-voice/internal/openaispeech"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
	"github.com/lowaa/slop-factory/slop-voice/internal/session"
	"github.com/lowaa/slop-factory/slop-voice/internal/speechtest"
)

// talk is a conversation whose replies Kokoro speaks, installed as a user
// would, and whose transcripts another provider makes.
type talk struct {
	yaml    string
	service *service.Service
	session *session.Session
	engine  *engineLog
	remote  *speechtest.Server
	logs    bytes.Buffer
	dirs    []string
}

func model(t *testing.T) *config.Model {
	t.Helper()
	from := kokorotest.Install(t, "bf_one", "af_two")
	server := httptest.NewServer(http.FileServer(http.Dir(from)))
	t.Cleanup(server.Close)
	m := &config.Model{
		Name: "kokoro", Kind: config.Synthesis, Adapter: kokoro.Name, Licence: "MIT", Devices: []string{"cpu"}, Voices: []string{"bf_one", "af_two"},
	}
	files, err := os.ReadDir(from)
	require.NoError(t, err)
	for _, f := range files {
		raw, err := os.ReadFile(filepath.Join(from, f.Name())) // #nosec G304 -- the test's own
		require.NoError(t, err)
		sum := sha256.Sum256(raw)
		m.Files = append(m.Files, &config.File{Name: f.Name(), URL: server.URL + "/" + f.Name(), Size: int64(len(raw)), SHA256: hex.EncodeToString(sum[:])})
	}
	return m
}

func newTalk(t *testing.T) *talk {
	t.Helper()
	k := &talk{engine: standIn(t, ""), remote: speechtest.New(t)}
	k.remote.Transcript, k.remote.Audio = "heard", []byte("elsewhere!")
	m := model(t)
	store := models.New(&models.Options{Dir: t.TempDir()})
	_, err := store.Install(t.Context(), m, nil)
	require.NoError(t, err)
	registry := provider.Registry{kokoro.Name: kokoro.Adapter(&kokoro.Options{Dir: k.engine.Dir}), openaispeech.Name: openaispeech.Adapter(&openaispeech.Options{})}
	k.choose("own")
	read := func() (*config.Config, error) {
		return config.Parse([]byte(k.yaml), &config.Source{
			Adapters: registry.Infos(), Catalogue: &config.Catalogue{Models: map[string]*config.Model{m.Name: m}},
		})
	}
	cfg, err := read()
	require.NoError(t, err)
	for _, name := range []string{"HOME", "TMPDIR", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME"} {
		dir := t.TempDir()
		t.Setenv(name, dir)
		k.dirs = append(k.dirs, dir)
	}
	cwd := t.TempDir()
	t.Chdir(cwd)
	k.dirs = append(k.dirs, cwd)
	was := log.Writer()
	log.SetOutput(&k.logs)
	t.Cleanup(func() { log.SetOutput(was) })
	logger := slog.New(slog.NewJSONHandler(&k.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	k.service = service.New(&service.Options{
		Config: cfg, Builder: &provider.Builder{Registry: registry, Models: store, Cards: &devices.Finder{Sys: t.TempDir()}},
		Logger: logger, Reread: read, Applied: func(*config.Config) {},
	})
	require.NoError(t, k.service.Load(t.Context()))
	// Room for all of a reply, so that the engine gets to its last piece though
	// nobody has read the first.
	k.session = session.New(&session.Options{Logger: logger, MaxAhead: time.Minute})
	t.Cleanup(func() {
		k.session.Close()
		require.NoError(t, k.service.Close())
	})
	return k
}

func (k *talk) choose(synthesis string) {
	k.yaml = `
selected: {transcription: hear, synthesis: ` + synthesis + `}
transcription:
  hear: {adapter: openai-compatible, model: ` + speechtest.Model + `, endpoint: "` + k.remote.URL + `"}
synthesis:
  own: {adapter: kokoro, model: kokoro, voices: [bf_one, af_two], pronunciations: {frobnic: cube control}}
  other: {adapter: openai-compatible, model: ` + speechtest.Model + `, endpoint: "` + k.remote.URL + `", voices: [amy]}
`
}

func (k *talk) hears(t *testing.T) string {
	t.Helper()
	u, err := k.session.Listen(k.service, nil)
	require.NoError(t, err)
	require.NoError(t, u.Write([]byte{1, 2}))
	text, err := u.Transcribe(t.Context())
	require.NoError(t, err)
	return text.Text.Reveal()
}

func (k *talk) speak(t *testing.T, text string) *session.Reply {
	t.Helper()
	r, err := k.session.Speak(k.service, nil, &provider.Speech{Text: content.NewText(text)})
	require.NoError(t, err)
	return r
}

func readAll(t *testing.T, r *session.Reply) ([]byte, error) {
	t.Helper()
	var all []byte
	for pcm := make([]byte, 4096); ; {
		n, err := r.Read(t.Context(), pcm)
		all = append(all, pcm[:n]...)
		if err != nil {
			return all, err
		}
	}
}

// leftNothing checks that nothing said was logged or put on disk.
func (k *talk) leftNothing(t *testing.T, errs ...error) {
	t.Helper()
	k.session.Close()
	require.NoError(t, k.service.Close())
	seen := k.logs.String()
	assert.Contains(t, seen, "provider call", "the calls were logged at all")
	for _, err := range errs {
		seen += err.Error()
	}
	// The words, their spelling out, and the phonemes sent to the engine.
	for _, said := range []string{"MARKER", "marker", "cube", "kjˈUb", "ˈMˌ"} {
		assert.NotContains(t, seen, said)
	}
	for _, dir := range k.dirs {
		require.NoError(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				assert.Fail(t, "a file was written", path)
			}
			return err
		}))
	}
}

func TestAConversationKeepsItsEarsWhenItsVoiceChanges(t *testing.T) {
	k := newTalk(t)
	assert.Equal(t, "heard", k.hears(t))
	said, err := readAll(t, k.speak(t, "the frobnic test"))
	require.ErrorIs(t, err, io.EOF)
	assert.NotEmpty(t, said)
	spoken := k.engine.Spoken(t)
	assert.Equal(t, "voice 1: ðə kjˈUb kəntɹˈOl tˈEst", spoken[len(spoken)-1], "with the profile's own pronunciation")

	k.choose("other")
	applied, err := k.service.Reload(t.Context())
	require.NoError(t, err)
	require.NotEmpty(t, applied)
	assert.Equal(t, "heard", k.hears(t))
	said, err = readAll(t, k.speak(t, "the test"))
	require.ErrorIs(t, err, io.EOF)
	assert.Equal(t, "elsewhere!", string(said))
	assert.Len(t, k.engine.Spoken(t), len(spoken), "Kokoro wasn't asked")

	k.choose("own")
	_, err = k.service.Reload(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "heard", k.hears(t))
	_, err = readAll(t, k.speak(t, "the test"))
	require.ErrorIs(t, err, io.EOF)
	k.leftNothing(t)
}

func TestNothingIsLeftOfAReply(t *testing.T) {
	const words = "MARKER frobnic test. "
	for name, end := range map[string]func(t *testing.T, k *talk) error{
		"that was finished": func(t *testing.T, k *talk) error {
			_, err := readAll(t, k.speak(t, words))
			require.ErrorIs(t, err, io.EOF)
			return err
		},
		"that was interrupted": func(t *testing.T, k *talk) error {
			r := k.speak(t, words+"Stop!")
			k.engine.Stuck(t)
			r.Discard()
			_, err := readAll(t, r)
			require.ErrorIs(t, err, content.ErrDiscarded)
			return err
		},
		"whose listener left": func(t *testing.T, k *talk) error {
			r := k.speak(t, words+"Stop!")
			k.engine.Stuck(t)
			k.session.Close() // waits for the engine to be free of it
			_, err := readAll(t, r)
			require.Error(t, err)
			return err
		},
		"that crashed the engine": func(t *testing.T, k *talk) error {
			_, err := readAll(t, k.speak(t, words+"Is it one?"))
			assert.Equal(t, provider.ReasonEngineFailed, provider.ReasonOf(err))
			assert.Empty(t, k.remote.Requests(), "no other provider was tried")
			_, next := readAll(t, k.speak(t, "the test"))
			require.ErrorIs(t, next, io.EOF)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			k := newTalk(t)
			k.leftNothing(t, end(t, k))
		})
	}
}

func TestReadinessSaysThatTheEngineIsMissing(t *testing.T) {
	k := newTalk(t)
	require.NoError(t, os.Remove(filepath.Join(k.engine.Dir, "slop-voice-onnx")))
	k.choose("other")
	_, err := k.service.Reload(t.Context())
	require.NoError(t, err)
	k.choose("own")
	_, err = k.service.Reload(context.WithoutCancel(t.Context()))
	require.ErrorContains(t, err, string(provider.ReasonEngineNotInstalled))
	assert.Equal(t, service.Ready, k.service.Readiness(t.Context()).Components[config.Synthesis].State, "the setup before still works")
}
