package service_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/devices"
	"github.com/lowaa/slop-factory/slop-voice/internal/models"
	"github.com/lowaa/slop-factory/slop-voice/internal/modeltest"
	"github.com/lowaa/slop-factory/slop-voice/internal/openaispeech"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
	"github.com/lowaa/slop-factory/slop-voice/internal/session"
	"github.com/lowaa/slop-factory/slop-voice/internal/speechtest"
)

// talk is a conversation with a running service, whose installed models
// each say their own name.
type talk struct {
	dir     string
	engine  *modeltest.Engine
	store   *models.Store
	service *service.Service
	session *session.Session
	remote  *speechtest.Server
	models  map[string]*config.Model
	yaml    string
	levels  []slog.Level
	// breakAdapter has the engine no longer say where it runs.
	breakAdapter func()
}

const profiles = `
local_only: false
transcription:
  a: {adapter: test-engine, model: ears-a}
  b: {adapter: test-engine, model: ears-b}
  card: {adapter: test-engine, model: ears-b, device: gpu}
  missing: {adapter: test-engine, model: not-installed}
synthesis:
  x: {adapter: test-engine, model: voice-x, voices: [amy]}
  y: {adapter: test-engine, model: voice-y, voices: [amy]}
  remote: {adapter: openai-compatible, model: stub-model, endpoint: "REMOTE", voices: [amy]}
  nowhere: {adapter: openai-compatible, model: nope, endpoint: "REMOTE", voices: [amy]}
`

func (k *talk) choose(transcription, synthesis string) {
	k.yaml = "selected: {transcription: " + transcription + ", synthesis: " + synthesis + "}" + strings.ReplaceAll(profiles, "REMOTE", k.remote.URL)
}

func newTalk(t *testing.T) *talk {
	t.Helper()
	server := modeltest.NewServer(t)
	k := &talk{dir: t.TempDir(), engine: &modeltest.Engine{}, remote: speechtest.New(t), models: map[string]*config.Model{}}
	k.store = models.New(&models.Options{Dir: k.dir})
	for name, kind := range map[string]config.Kind{
		"ears-a": config.Transcription, "ears-b": config.Transcription, "voice-x": config.Synthesis, "voice-y": config.Synthesis,
		"not-installed": config.Transcription,
	} {
		k.models[name] = server.Model(name, kind, name+"!") // whole samples
		if name != "not-installed" {
			modeltest.Install(t, k.store, k.models[name])
		}
	}
	registry := k.engine.Registry()
	registry[openaispeech.Name] = openaispeech.Adapter(&openaispeech.Options{})
	k.breakAdapter = func() {
		registry[modeltest.Adapter].Load = func(context.Context, *provider.Local) (provider.Provider, error) { return &engine{}, nil }
	}
	read := func() (*config.Config, error) {
		return config.Parse([]byte(k.yaml), &config.Source{Adapters: registry.Infos(), Catalogue: &config.Catalogue{Models: k.models}})
	}
	k.choose("a", "x")
	cfg, err := read()
	require.NoError(t, err)
	k.service = service.New(&service.Options{
		Config: cfg, Builder: &provider.Builder{Registry: registry, Models: k.store, Cards: &devices.Finder{Sys: t.TempDir()}},
		Logger: slog.New(slog.DiscardHandler), Reread: read,
		Applied: func(c *config.Config) { k.levels = append(k.levels, c.Level()) },
	})
	require.NoError(t, k.service.Load(t.Context()))
	k.session = session.New(&session.Options{Logger: slog.New(slog.DiscardHandler)})
	t.Cleanup(func() {
		k.session.Close()
		require.NoError(t, k.service.Close())
		for name := range k.models {
			assert.Zero(t, k.engine.Open(name+"!"), "%s is still loaded", name)
		}
	})
	return k
}

func (k *talk) listen(t *testing.T) *session.Utterance {
	t.Helper()
	u, err := k.session.Listen(k.service, nil)
	require.NoError(t, err)
	require.NoError(t, u.Write([]byte{1, 2}))
	return u
}

// hears is which model transcribes the next utterance, and says which
// speaks the next reply.
func (k *talk) hears(t *testing.T) string { t.Helper(); return heard(t, k.listen(t)) }

func heard(t *testing.T, u *session.Utterance) string {
	t.Helper()
	text, err := u.Transcribe(t.Context())
	require.NoError(t, err)
	return strings.TrimSuffix(text.Text.Reveal(), "!")
}

func (k *talk) says(t *testing.T) string {
	t.Helper()
	r, err := k.session.Speak(k.service, nil, &provider.Speech{})
	require.NoError(t, err)
	var all []byte
	for pcm := make([]byte, 64); ; {
		n, err := r.Read(t.Context(), pcm)
		all = append(all, pcm[:n]...)
		if errors.Is(err, io.EOF) {
			return strings.TrimSuffix(string(all), "!")
		}
		require.NoError(t, err)
	}
}

func changes(applied []*service.Applied) map[config.Kind]service.Change {
	got := map[config.Kind]service.Change{}
	for _, a := range applied {
		got[a.Kind] = a.Change
	}
	return got
}

// The heart of it: a reload while someone is speaking.
func TestAReloadDuringATurn(t *testing.T) {
	t.Parallel()
	k := newTalk(t)
	speaking := k.listen(t)
	transcribing := k.listen(t)
	started, finish := make(chan struct{}), make(chan struct{})
	k.engine.OnTranscribe = func(_ context.Context, says string) {
		if says == "ears-a!" {
			started <- struct{}{}
			<-finish
		}
	}
	first := make(chan string)
	go func() { text, _ := transcribing.Transcribe(context.Background()); first <- text.Text.Reveal() }()
	<-started

	k.choose("b", "x")
	applied, err := k.service.Reload(t.Context())
	require.NoError(t, err)
	assert.Equal(t, map[config.Kind]service.Change{
		config.Transcription: service.Loaded, config.Synthesis: service.Kept,
		config.SpeechDetection: service.Off, config.Summary: service.Off, config.TurnDetection: service.Off,
	}, changes(applied))

	assert.Equal(t, "ears-b", k.hears(t), "what comes next has the new model, in the same conversation")
	assert.Equal(t, 1, k.engine.Open("ears-a!"), "the turns in progress still need the old one")
	finish <- struct{}{}
	assert.Equal(t, "ears-a!", <-first)
	assert.Equal(t, 1, k.engine.Open("ears-a!"))
	go func() { <-started; finish <- struct{}{} }()
	assert.Equal(t, "ears-a", heard(t, speaking), "begun before the reload, though transcribed after it")
	assert.Zero(t, k.engine.Open("ears-a!"), "unloaded with the last turn that used it")
	require.NoError(t, k.store.Remove("ears-a"), "and free to be removed")
	require.ErrorIs(t, k.store.Remove("ears-b"), models.ErrInUse)
}

// An interrupted turn gives its model back only once the engine has let go.
func TestAnInterruptedTurnDuringAReload(t *testing.T) {
	t.Parallel()
	k := newTalk(t)
	u := k.listen(t)
	started, finish, ended := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	k.engine.OnTranscribe = func(context.Context, string) { close(started); <-finish }
	go func() { _, err := u.Transcribe(context.Background()); ended <- err }()
	<-started
	k.choose("b", "x")
	_, err := k.service.Reload(t.Context())
	require.NoError(t, err)
	u.Discard()
	assert.Equal(t, 1, k.engine.Open("ears-a!"), "it is still running")
	close(finish)
	require.ErrorIs(t, <-ended, context.Canceled)
	assert.Zero(t, k.engine.Open("ears-a!"))
}

func TestChangingSynthesisLeavesTranscriptionLoaded(t *testing.T) {
	t.Parallel()
	k := newTalk(t)
	assert.Equal(t, "voice-x", k.says(t))
	for _, next := range []string{"y", "remote", "x"} {
		k.choose("a", next)
		_, err := k.service.Reload(t.Context())
		require.NoError(t, err)
		assert.Equal(t, "ears-a", k.hears(t))
		if next != "remote" {
			assert.Equal(t, "voice-"+next, k.says(t))
		} else {
			assert.Equal(t, string(k.remote.Audio), k.says(t))
		}
	}
	assert.Equal(t, 1, k.engine.Loads("ears-a!"), "loaded once, for the whole conversation")
}

// Other words for how a model differs are shown, and nothing is loaded for them.
func TestAReloadOfWhatAModelIsCalledInShort(t *testing.T) {
	t.Parallel()
	k := newTalk(t)
	assert.Empty(t, k.service.Choices(t.Context()).Profiles[0].InShort)
	faster := *k.models["ears-a"]
	faster.InShort = "faster"
	k.models["ears-a"] = &faster
	_, err := k.service.Reload(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "faster", k.service.Choices(t.Context()).Profiles[0].InShort)
	assert.Equal(t, 1, k.engine.Loads("ears-a!"))
}

// A conversation can choose any that is offered, at once: all are loaded.
func TestOfferedProfiles(t *testing.T) {
	t.Parallel()
	k := newTalk(t)
	hears := func(profile string) string {
		u, err := k.session.Listen(k.service, &session.Choice{Profile: profile})
		require.NoError(t, err)
		require.NoError(t, u.Write([]byte{1, 0}))
		return heard(t, u)
	}
	k.yaml += "offered: {transcription: [b], synthesis: [remote]}\n"
	applied, err := k.service.Reload(t.Context())
	require.NoError(t, err)
	var got []string
	for _, a := range applied {
		got = append(got, string(a.Kind)+" "+a.Profile+" "+string(a.Change))
	}
	assert.Equal(t, []string{
		"transcription a kept", "transcription b loaded", "synthesis x kept", "synthesis remote loaded",
		"speech_detection  off", "turn_detection  off", "summary  off",
	}, got)
	assert.Equal(t, "ears-a", hears(""))
	assert.Equal(t, "ears-b", hears("b"))
	assert.Equal(t, "ears-a", hears("a"))
	assert.Equal(t, 1, k.engine.Loads("ears-a!"))
	assert.Equal(t, 1, k.engine.Loads("ears-b!"))
	require.ErrorIs(t, k.store.Remove("ears-b"), models.ErrInUse)

	k.remote.Models = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }
	k.choose("b", "x")
	k.yaml += "offered: {transcription: [a]}\n"
	_, err = k.service.Reload(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "ears-b", hears(""))
	assert.Equal(t, 1, k.engine.Loads("ears-a!"), "changing which is the default loads nothing")
	assert.Equal(t, 1, k.engine.Loads("ears-b!"))
	k.yaml = strings.Replace(k.yaml, "{transcription: [a]}", "{synthesis: [remote]}", 1)
	_, err = k.service.Reload(t.Context())
	require.ErrorContains(t, err, "unauthorised", "a new one that doesn't work holds the reload up")
	assert.Equal(t, "ears-a", hears("a"), "and what was offered still is")
}

// Voice is ready when the selected profiles are, whatever else is offered.
func TestAnOfferedProfileThatIsDown(t *testing.T) {
	t.Parallel()
	k := newTalk(t)
	k.yaml += "offered: {synthesis: [remote]}\n"
	_, err := k.service.Reload(t.Context())
	require.NoError(t, err)
	k.remote.Models = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }
	assert.True(t, k.service.Readiness(t.Context()).Ready)
	states := map[string]service.Component{}
	for _, c := range k.service.Choices(t.Context()).Profiles {
		states[c.Profile.Name] = c.Component
	}
	assert.Equal(t, map[string]service.Component{
		"a": {State: service.Ready}, "x": {State: service.Ready}, "remote": {State: service.Failed, Reason: provider.ReasonUnauthorised},
	}, states)
}

// Whatever is wrong, the conversation goes on with what it had.
func TestAFailedReloadChangesNothing(t *testing.T) {
	t.Parallel()
	failing := func(k *talk, how func() error) {
		k.engine.OnLoad = func(_ context.Context, l *provider.Local) error {
			if l.Profile.Model == "ears-b" {
				return how()
			}
			return nil
		}
		k.choose("b", "y")
	}
	for name, tc := range map[string]struct {
		spoil  func(t *testing.T, k *talk)
		reason provider.Reason // or none, when no provider is to blame
		want   string
	}{
		"invalid": {spoil: func(_ *testing.T, k *talk) { k.yaml = "nope: 1" }, want: "nope"},
		"off host": {spoil: func(_ *testing.T, k *talk) {
			k.choose("a", "remote")
			k.yaml = strings.Replace(k.yaml, k.remote.URL, "https://api.example/v1", 1)
		}, want: "sends_off_host: true"},
		"not installed":  {spoil: func(_ *testing.T, k *talk) { k.choose("missing", "y") }, reason: provider.ReasonModelNotInstalled},
		"damaged":        {spoil: func(t *testing.T, k *talk) { modeltest.Damage(t, k.dir, k.models["ears-b"]); k.choose("b", "y") }, reason: provider.ReasonModelDamaged},
		"no such card":   {spoil: func(_ *testing.T, k *talk) { k.choose("card", "y") }, reason: provider.ReasonDeviceUnavailable},
		"doesn't load":   {spoil: func(_ *testing.T, k *talk) { failing(k, func() error { return errors.New("out of memory") }) }, reason: provider.ReasonInternal},
		"panics loading": {spoil: func(_ *testing.T, k *talk) { failing(k, func() error { panic("bad model") }) }, reason: provider.ReasonInternal},
		"loads but isn't ready": {spoil: func(_ *testing.T, k *talk) {
			k.engine.OnReady = func(p *config.Profile) error {
				if p.Name == "b" {
					return provider.NewError(p, provider.ReasonTimeout)
				}
				return nil
			}
			k.choose("b", "y")
		}, reason: provider.ReasonTimeout},
		"endpoint isn't ready": {spoil: func(_ *testing.T, k *talk) { k.choose("b", "nowhere") }, reason: provider.ReasonModelNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			k := newTalk(t)
			during := k.listen(t)
			tc.spoil(t, k)
			_, err := k.service.Reload(t.Context())
			require.Error(t, err)
			if tc.want != "" {
				require.ErrorContains(t, err, tc.want)
			} else {
				var why *service.ReloadError
				require.ErrorAs(t, err, &why)
				require.Len(t, why.Problems, 1)
				assert.Equal(t, tc.reason, why.Problems[0].Reason)
				require.ErrorContains(t, err, string(tc.reason))
			}
			assert.Equal(t, "ears-a", heard(t, during))
			assert.Equal(t, "ears-a", k.hears(t))
			assert.Equal(t, "voice-x", k.says(t))
			assert.True(t, k.service.Readiness(t.Context()).Ready)
			assert.Equal(t, 1, k.engine.Loads("ears-a!"), "it was never unloaded")
			assert.Equal(t, 1, k.engine.Loads("voice-x!"))
			assert.Zero(t, k.engine.Open("ears-b!"), "what was loaded for nothing is freed")
			assert.Zero(t, k.engine.Open("voice-y!"))
			assert.Empty(t, k.levels)
		})
	}
}

func TestACancelledReloadChangesNothing(t *testing.T) {
	t.Parallel()
	k := newTalk(t)
	for name, at := range map[string]func(k *talk, cancel func()){
		"loading": func(k *talk, cancel func()) {
			k.engine.OnLoad = func(context.Context, *provider.Local) error { cancel(); return nil }
		},
		"asking": func(k *talk, cancel func()) {
			k.engine.OnLoad = nil
			k.engine.OnReady = func(*config.Profile) error { cancel(); return nil }
		},
	} {
		ctx, cancel := context.WithCancel(t.Context())
		at(k, cancel)
		k.choose("b", "x")
		_, err := k.service.Reload(ctx)
		require.ErrorIs(t, err, context.Canceled, name)
		assert.Equal(t, "ears-a", k.hears(t))
		assert.Zero(t, k.engine.Open("ears-b!"))
	}
}

// It was down before, and the reload is about something else.
func TestAKeptProviderThatIsDownDoesntHoldUpAReload(t *testing.T) {
	t.Parallel()
	k := newTalk(t)
	k.engine.OnReady = func(p *config.Profile) error {
		if p.Name == "a" {
			return provider.NewError(p, provider.ReasonUnreachable)
		}
		return nil
	}
	k.choose("a", "y")
	applied, err := k.service.Reload(t.Context())
	require.NoError(t, err)
	assert.Equal(t, service.Kept, applied[0].Change)
	assert.Equal(t, provider.ReasonUnreachable, applied[0].Reason)
	assert.Equal(t, "voice-y", k.says(t))
}

func TestAReloadPicksUpWhatWasMissing(t *testing.T) {
	t.Parallel()
	k := newTalk(t)
	assert.True(t, k.service.Readiness(t.Context()).Ready)
	k.choose("missing", "x")
	_, err := k.service.Reload(t.Context())
	require.Error(t, err)
	modeltest.Install(t, k.store, k.models["not-installed"])
	assert.Equal(t, "ears-a", k.hears(t), "installing it doesn't use it")
	k.yaml = "log_level: debug\n" + k.yaml
	k.engine.OnReady = func(p *config.Profile) error { return nil }
	_, err = k.service.Reload(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "not-installed", k.hears(t))
	assert.Equal(t, []slog.Level{slog.LevelDebug}, k.levels)
}

func TestReadinessIsOfTheNewProvidersAtOnce(t *testing.T) {
	t.Parallel()
	k := newTalk(t)
	assert.True(t, k.service.Readiness(t.Context()).Ready)
	k.yaml = strings.Replace(k.yaml, "synthesis: x", "", 1)
	_, err := k.service.Reload(t.Context())
	require.NoError(t, err)
	assert.Equal(t, service.Unconfigured, k.service.Readiness(t.Context()).Components[config.Synthesis].State, "not the answer from before")
}

func TestOneReloadAtATime(t *testing.T) {
	t.Parallel()
	k := newTalk(t)
	loading, finish := make(chan struct{}), make(chan struct{})
	k.engine.OnLoad = func(context.Context, *provider.Local) error { close(loading); <-finish; return nil }
	k.choose("b", "x")
	done := make(chan error, 1)
	go func() { _, err := k.service.Reload(context.Background()); done <- err }()
	<-loading
	assert.Equal(t, "ears-a", k.hears(t), "talking goes on meanwhile")
	_, err := k.service.Reload(t.Context())
	require.ErrorIs(t, err, service.ErrBusy)
	close(finish)
	require.NoError(t, <-done)
}

func TestNoReloadBeforeTheFirstLoad(t *testing.T) {
	t.Parallel()
	loading, finish := make(chan struct{}), make(chan struct{})
	s := start(t, &engine{ready: ok}, &options{selected: "{transcription: hear}", build: func(context.Context, *config.Profile) error {
		close(loading)
		<-finish
		return nil
	}})
	_, err := s.Reload(t.Context())
	require.ErrorIs(t, err, service.ErrLoading)
	done := make(chan error, 1)
	go func() { done <- s.Load(context.Background()) }()
	<-loading
	_, err = s.Reload(t.Context())
	require.ErrorIs(t, err, service.ErrLoading)
	close(finish)
	require.NoError(t, <-done)
	require.NoError(t, s.Close())
}

func TestAReloadThatMeetsABrokenAdapterChangesNothing(t *testing.T) {
	t.Parallel()
	k := newTalk(t)
	k.engine.OnLoad = func(context.Context, *provider.Local) error { return nil }
	k.breakAdapter()
	k.choose("b", "x")
	_, err := k.service.Reload(t.Context())
	require.ErrorContains(t, err, "doesn't say where it runs")
	assert.Equal(t, "ears-a", k.hears(t))
}

func TestAfterTheServiceHasStopped(t *testing.T) {
	t.Parallel()
	k := newTalk(t)
	u := k.listen(t)
	u.Discard()
	require.NoError(t, k.service.Close())
	_, err := u.Transcribe(t.Context())
	require.ErrorIs(t, err, content.ErrDiscarded, "the provider is closed, so it isn't called")
	_, err = k.session.Listen(k.service, nil)
	require.ErrorIs(t, err, service.ErrLoading)
	_, err = k.session.Speak(k.service, nil, &provider.Speech{})
	require.ErrorIs(t, err, service.ErrLoading)
	_, err = k.service.Reload(t.Context())
	require.ErrorIs(t, err, service.ErrLoading)
}

// It has been replaced, or never used, so its trouble is only logged.
func TestAProviderThatFailsToCloseDoesntSpoilAReload(t *testing.T) {
	t.Parallel()
	k := newTalk(t)
	k.engine.OnClose = errors.New("stuck")
	k.choose("b", "nowhere")
	_, err := k.service.Reload(t.Context())
	require.ErrorContains(t, err, "model_not_found")
	require.NotContains(t, err.Error(), "internal")
	k.choose("b", "x")
	_, err = k.service.Reload(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "ears-b", k.hears(t))
	k.engine.OnClose = nil
}
