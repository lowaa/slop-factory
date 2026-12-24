package adminapi_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	rpcv1 "github.com/lowaa/go-server-kit/web/rpc/gen/serverkit/rpc/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/admin/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/adminapi"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/devices"
	"github.com/lowaa/slop-factory/slop-voice/internal/manage"
	"github.com/lowaa/slop-factory/slop-voice/internal/models"
	"github.com/lowaa/slop-factory/slop-voice/internal/modeltest"
	"github.com/lowaa/slop-factory/slop-voice/internal/openaispeech"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
	"github.com/lowaa/slop-factory/slop-voice/internal/voiceapi"
)

const (
	console = "https://desk.example.test"
	wifi    = "http://192.0.2.20:7842"
	local   = "http://localhost:7842"
	key     = "0123456789abcdef0123456789abcdef"
	card    = "0000:03:00.0"

	// Each is somewhere in the settings and must never be anywhere else.
	pasted, path, word, spelling = "sk-PASTED", "SECRET-DIR", "Wintermute", "winter mute"
)

const running = `
local_only: false
vocabulary: [` + word + `]
selected: {transcription: hear, synthesis: say}
offered: {synthesis: [say, other]}
defaults: {preset: coach, rate: 1.5, quiet_hours: "22:00-07:00"}
transcription:
  hear: {adapter: test-engine, model: ears, device: gpu}
  away: {adapter: openai-compatible, model: theirs, endpoint: "https://speech.example.test/` + path + `/v1", credential_file: /` + path + `/key}
synthesis:
  say: {adapter: test-engine, model: mouth, voices: [amy, bob]}
  other: {adapter: test-engine, model: mouth, voices: [bob]}
speech_detection:
  vad: {adapter: test-detector, model: vad}
turn_detection:
  turn: {adapter: test-detector, model: turn, max_pause: 2s}
`

type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// rig is a running service with made-up models, and its administration.
type rig struct {
	pb.AdminServiceClient
	url     string
	api     http.Handler
	jobs    *manage.Jobs
	store   *models.Store
	cat     *config.Catalogue
	engine  *modeltest.Engine
	server  *modeltest.Server
	logs    *buffer
	yaml    string
	models  string // their directory
	headers http.Header
}

func (r *rig) RoundTrip(q *http.Request) (*http.Response, error) {
	q = q.Clone(q.Context())
	for name, values := range r.headers {
		q.Header[name] = values
	}
	return http.DefaultTransport.RoundTrip(q)
}

func newRig(t *testing.T, change func(*adminapi.Options)) *rig {
	t.Helper()
	r := &rig{
		logs: &buffer{}, engine: &modeltest.Engine{}, server: modeltest.NewServer(t), yaml: running,
		models:  filepath.Join(t.TempDir(), path),
		headers: http.Header{"Origin": {console}, adminapi.SecretHeader: {key}},
	}
	r.store = models.New(&models.Options{Dir: r.models})
	r.cat = modeltest.Catalogue(
		r.server.Model("ears", config.Transcription, "ears"), r.server.Model("mouth", config.Synthesis, "mouth"),
		r.server.Model("spare", config.Synthesis, "spare"), r.server.Model("vad", config.SpeechDetection, "vad"),
		r.server.Model("turn", config.TurnDetection, "turn"),
	)
	r.cat.Presets["basic"] = &config.Preset{Description: "a small set", Models: []string{"ears", "mouth"}}
	modeltest.Install(t, r.store, r.cat.Models["ears"])
	modeltest.Install(t, r.store, r.cat.Models["mouth"])

	logger := slog.New(slog.NewTextHandler(r.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	registry := r.engine.Registry()
	registry[openaispeech.Name] = openaispeech.Adapter(&openaispeech.Options{})
	registry[modeltest.Adapter].Info.Pronounces = true
	registry["test-detector"] = &provider.Adapter{
		Info: config.AdapterInfo{Local: true, Kinds: []config.Kind{config.SpeechDetection, config.TurnDetection}},
		Load: func(context.Context, *provider.Local) (provider.Provider, error) {
			return nil, errors.New("never installed")
		},
	}
	r.cat.Models["vad"].Adapter, r.cat.Models["turn"].Adapter = "test-detector", "test-detector"
	read := func() (*config.Config, error) {
		return config.Parse([]byte(r.yaml), &config.Source{Adapters: registry.Infos(), Catalogue: r.cat})
	}
	started, err := read()
	require.NoError(t, err)
	cards := &devices.Finder{Sys: sysfs(t)}
	svc := service.New(&service.Options{
		Config: started, Reread: read, Logger: logger,
		Builder: &provider.Builder{Registry: registry, Models: r.store, Cards: cards},
	})
	require.NoError(t, svc.Load(t.Context()))
	looking := manage.NewModels(&manage.Options{Settings: read, Store: r.store})
	r.jobs = manage.NewJobs(&manage.JobsOptions{
		Models: looking, Reloader: svc, Logger: logger, NeedsRestart: func() []string { return started.NeedsRestart(svc.Config()) },
	})
	o := &adminapi.Options{
		Service: svc, Models: looking, Jobs: r.jobs, Cards: cards, Adapters: registry.Infos(), Reread: read, NeedsRestart: started.NeedsRestart,
		Origins: []config.Origin{console, wifi, local}, Secret: content.NewText(key), Logger: logger.Handler(),
	}
	if change != nil {
		change(o)
	}
	r.api, err = adminapi.New(o)
	require.NoError(t, err)
	srv := httptest.NewServer(r.api)
	t.Cleanup(func() { srv.Close(); r.jobs.Close(); require.NoError(t, svc.Close()) })
	r.url = srv.URL
	r.AdminServiceClient = pb.NewAdminServiceClient(connect.NewClient(connecthttp.NewTransport(&http.Client{Transport: r}, srv.URL,
		connecthttp.WithCodecs(connectproto.NewBinaryCodec()))))
	return r
}

// sysfs has one graphics card, as the kernel lays it out.
func sysfs(t *testing.T) string {
	t.Helper()
	sys := t.TempDir()
	at := filepath.Join(sys, "devices", card)
	require.NoError(t, os.MkdirAll(filepath.Join(at, "drm", "renderD128"), 0o700))
	for name, value := range map[string]string{
		"vendor": "0x1002", "device": "0x7550", "mem_info_vram_total": "16000", "mem_info_vram_used": "4000",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(at, name), []byte(value), 0o600))
	}
	require.NoError(t, os.MkdirAll(filepath.Join(sys, "class", "drm", "card0"), 0o700))
	require.NoError(t, os.Symlink(at, filepath.Join(sys, "class", "drm", "card0", "device")))
	return sys
}

// calls is every method, with a request that would do something.
func (r *rig) calls() map[string]func(context.Context) (proto.Message, error) {
	names := []string{"spare"}
	return map[string]func(context.Context) (proto.Message, error){
		"GetHealth": func(ctx context.Context) (proto.Message, error) { return r.GetHealth(ctx, &pb.GetHealthRequest{}) },
		"GetConfiguration": func(ctx context.Context) (proto.Message, error) {
			return r.GetConfiguration(ctx, &pb.GetConfigurationRequest{})
		},
		"CheckConfiguration": func(ctx context.Context) (proto.Message, error) {
			return r.CheckConfiguration(ctx, &pb.CheckConfigurationRequest{})
		},
		"GetHardware": func(ctx context.Context) (proto.Message, error) { return r.GetHardware(ctx, &pb.GetHardwareRequest{}) },
		"ListModels":  func(ctx context.Context) (proto.Message, error) { return r.ListModels(ctx, &pb.ListModelsRequest{}) },
		"ReloadConfiguration": func(ctx context.Context) (proto.Message, error) {
			return r.ReloadConfiguration(ctx, &pb.ReloadConfigurationRequest{RequestId: "a"})
		},
		"InstallModels": func(ctx context.Context) (proto.Message, error) {
			return r.InstallModels(ctx, &pb.InstallModelsRequest{RequestId: "b", Names: names})
		},
		"VerifyModels": func(ctx context.Context) (proto.Message, error) {
			return r.VerifyModels(ctx, &pb.VerifyModelsRequest{RequestId: "c"})
		},
		"UpdateModels": func(ctx context.Context) (proto.Message, error) {
			return r.UpdateModels(ctx, &pb.UpdateModelsRequest{RequestId: "d"})
		},
		"RemoveModels": func(ctx context.Context) (proto.Message, error) {
			return r.RemoveModels(ctx, &pb.RemoveModelsRequest{RequestId: "e", Names: names})
		},
		"GetJob":   func(ctx context.Context) (proto.Message, error) { return r.GetJob(ctx, &pb.GetJobRequest{Id: "x"}) },
		"ListJobs": func(ctx context.Context) (proto.Message, error) { return r.ListJobs(ctx, &pb.ListJobsRequest{}) },
		"CancelJob": func(ctx context.Context) (proto.Message, error) {
			return r.CancelJob(ctx, &pb.CancelJobRequest{Id: "x"})
		},
	}
}

// codes are what a caller is told: the Connect code, and the finer one of an
// answer that got as far as the API.
func codes(t *testing.T, err error) string {
	t.Helper()
	var e *connect.Error
	require.ErrorAs(t, err, &e)
	for _, d := range e.Details() {
		m, err := connectproto.UnmarshalErrorDetail(d)
		require.NoError(t, err)
		return e.Code().String() + " " + m.(*rpcv1.ErrorDetail).GetCode()
	}
	return e.Code().String()
}

func (r *rig) finish(t *testing.T, j *pb.Job, err error) *pb.Job {
	t.Helper()
	require.NoError(t, err)
	r.jobs.Wait()
	got, err := r.GetJob(t.Context(), &pb.GetJobRequest{Id: j.GetId()})
	require.NoError(t, err)
	require.NotNil(t, got.GetJob().GetFinishedAt())
	return got.GetJob()
}

func TestEveryRefusalChangesNothing(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		options func(*adminapi.Options)
		headers http.Header
		want    string
	}{
		"no key is configured": {
			options: func(o *adminapi.Options) { o.Secret = content.Text{} }, want: "unimplemented admin_off",
		},
		"nor is one sent": {
			options: func(o *adminapi.Options) { o.Secret = content.Text{} },
			headers: http.Header{adminapi.SecretHeader: nil}, want: "unimplemented admin_off",
		},
		"no key":          {headers: http.Header{adminapi.SecretHeader: nil}, want: "unauthenticated unauthenticated"},
		"a blank key":     {headers: http.Header{adminapi.SecretHeader: {""}}, want: "unauthenticated unauthenticated"},
		"a wrong key":     {headers: http.Header{adminapi.SecretHeader: {key + "0"}}, want: "unauthenticated unauthenticated"},
		"two keys":        {headers: http.Header{adminapi.SecretHeader: {key, "x"}}, want: "unauthenticated unauthenticated"},
		"the voice's key": {headers: http.Header{adminapi.SecretHeader: nil, voiceapi.SecretHeader: {key}}, want: "unauthenticated unauthenticated"},
		"a proxy's word on who it is": {
			headers: http.Header{adminapi.SecretHeader: nil, "Tailscale-User-Login": {"owner@example.test"}, "X-Forwarded-Proto": {"https"}},
			want:    "unauthenticated unauthenticated",
		},
		"in the clear, by a proxy": {headers: http.Header{"X-Forwarded-Proto": {"http"}}, want: "permission_denied insecure"},
		"in the clear, with a wrong key": {
			headers: http.Header{"X-Forwarded-Proto": {"http"}, adminapi.SecretHeader: {"x"}}, want: "permission_denied insecure",
		},
		"by a proxy that doesn't say":   {headers: http.Header{"X-Forwarded-For": {"192.0.2.7"}}, want: "permission_denied insecure"},
		"by a proxy that says it anew":  {headers: http.Header{"Forwarded": {"proto=https"}}, want: "permission_denied insecure"},
		"by proxies that don't agree":   {headers: http.Header{"X-Forwarded-Proto": {"https", "http"}}, want: "permission_denied insecure"},
		"by proxies that say it in one": {headers: http.Header{"X-Forwarded-Proto": {"https, http"}}, want: "permission_denied insecure"},
		"from the internet": {
			headers: http.Header{"X-Forwarded-Proto": {"https"}, "Tailscale-Funnel-Request": {"?1"}}, want: "permission_denied insecure",
		},
		"from a page in the clear": {headers: http.Header{"Origin": {wifi}}, want: "permission_denied insecure"},
		"from another page":        {headers: http.Header{"Origin": {"https://other.example.test"}}, want: "permission_denied"},
		"from no page":             {headers: http.Header{"Origin": nil}, want: "permission_denied"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t, tc.options)
			for header, values := range tc.headers {
				r.headers[header] = values
			}
			asked := len(r.server.Asked())
			r.yaml = "nope"
			calls := r.calls()
			require.Len(t, calls, pb.File_slopvoice_admin_v1_admin_proto.Services().Get(0).Methods().Len(), "every method")
			for method, call := range calls {
				_, err := call(t.Context())
				assert.Equal(t, tc.want, codes(t, err), method)
			}
			assert.Empty(t, r.jobs.List())
			assert.Len(t, r.server.Asked(), asked)
			installed, err := r.store.Installed()
			require.NoError(t, err)
			assert.Equal(t, []string{"ears", "mouth"}, installed)
			assert.Equal(t, 1, r.engine.Loads("ears"))
			assert.NotContains(t, r.logs.String(), key)
		})
	}
}

// Only this machine's own proxy, or a page on it, can be believed.
func TestOnlyAConnectionFromThisMachine(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	for from, want := range map[string]int{
		"127.0.0.1:5": http.StatusOK, "[::1]:5": http.StatusOK, "[::ffff:127.0.0.1]:5": http.StatusOK,
		"192.0.2.7:5": http.StatusForbidden, "[2001:db8::1]:5": http.StatusForbidden, "": http.StatusForbidden, "@": http.StatusForbidden,
	} {
		q := httptest.NewRequest(http.MethodPost, adminapi.Path+"GetHealth", nil)
		q.RemoteAddr = from
		q.Header = http.Header{
			"Origin": {console}, adminapi.SecretHeader: {key}, "Content-Type": {"application/proto"}, "X-Forwarded-Proto": {"https"},
		}
		w := httptest.NewRecorder()
		r.api.ServeHTTP(w, q)
		assert.Equal(t, want, w.Code, from)
	}
}

func TestWhoMayAdminister(t *testing.T) {
	t.Parallel()
	for name, headers := range map[string]http.Header{
		"a page over HTTPS":        {"Origin": {console}, "X-Forwarded-Proto": {"https"}, "X-Forwarded-For": {"192.0.2.7"}},
		"a page on this machine":   {"Origin": {local}},
		"a safe page, called here": {"Origin": {console}},
	} {
		r := newRig(t, nil)
		for header, values := range headers {
			r.headers[header] = values
		}
		got, err := r.GetHealth(t.Context(), &pb.GetHealthRequest{})
		require.NoError(t, err, name)
		assert.True(t, got.GetReady())
	}
}

func TestPreflight(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	for origin, want := range map[string]int{console: http.StatusNoContent, "https://other.example.test": http.StatusForbidden} {
		q := httptest.NewRequest(http.MethodOptions, adminapi.Path+"GetHealth", nil)
		q.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		r.api.ServeHTTP(w, q)
		assert.Equal(t, want, w.Code)
		assert.Equal(t, want == http.StatusNoContent, strings.Contains(w.Header().Get("Access-Control-Allow-Headers"), adminapi.SecretHeader))
		assert.Equal(t, want == http.StatusNoContent, w.Header().Get("Access-Control-Allow-Origin") == origin)
	}
}

func text(t *testing.T, m proto.Message) string {
	t.Helper()
	raw, err := protojson.Marshal(m)
	require.NoError(t, err)
	return string(raw)
}

func TestWhatAnAdministratorSees(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	r.cat.Models["spare"].Files[0].URL += "?sig=" + pasted
	r.yaml = strings.Replace(running, "bob]", "bob], pronunciations: {"+word+": "+spelling+"}", 1) + `
models:
  own:
    {kind: transcription, adapter: ` + pasted + `, files: [{name: f, size: 1, sha256: ` + strings.Repeat("0", 64) + `, url: "https://models.example.test/f?sig=` + pasted + `"}]}
`
	for name, call := range r.calls() {
		got, err := call(t.Context())
		if name == "GetJob" || name == "CancelJob" {
			assert.Equal(t, "not_found no_such_job", codes(t, err))
			continue
		}
		require.NoError(t, err, name)
		said := text(t, got)
		for _, secret := range []string{path, word, spelling, pasted, key} {
			assert.NotContains(t, said, secret, name)
		}
	}
	r.jobs.Wait()

	cfg, err := r.GetConfiguration(t.Context(), &pb.GetConfigurationRequest{})
	require.NoError(t, err)
	assert.False(t, cfg.GetConfiguration().GetLocalOnly())
	assert.EqualValues(t, 1, cfg.GetConfiguration().GetVocabularyCount())
	kinds := cfg.GetConfiguration().GetKinds()
	require.Len(t, kinds, len(config.Kinds()))
	by := map[string]*pb.Profile{}
	for _, k := range kinds {
		for _, p := range k.GetProfiles() {
			by[p.GetName()] = p
		}
	}
	away := by["away"]
	assert.True(t, away.GetCredentialConfigured())
	assert.True(t, away.GetDestination().GetOffHost())
	assert.Equal(t, "speech.example.test", away.GetDestination().GetHost())
	assert.Empty(t, away.GetDevice())
	assert.Nil(t, away.Threshold)
	assert.False(t, by["hear"].GetCredentialConfigured())
	assert.Equal(t, "gpu", by["hear"].GetDevice())
	assert.EqualValues(t, 30_000, by["hear"].GetTimeoutMs())
	assert.Equal(t, []string{"amy", "bob"}, by["say"].GetVoices())
	assert.EqualValues(t, 200, by["vad"].GetPauseMs())
	assert.EqualValues(t, 100, by["vad"].GetMinSpeechMs())
	assert.Nil(t, by["vad"].MaxPauseMs)
	assert.EqualValues(t, 2000, by["turn"].GetMaxPauseMs())
	assert.InDelta(t, 0.5, by["turn"].GetThreshold(), 0)
	assert.Nil(t, by["turn"].PauseMs)

	cards, err := r.GetHardware(t.Context(), &pb.GetHardwareRequest{})
	require.NoError(t, err)
	assert.JSONEq(t, `{"graphicsCards":[{"vendor":"AMD","pciId":"1002:7550","memoryBytes":"16000","memoryUsedBytes":"4000",
		"default":true,"usedBy":[{"kind":"transcription","name":"hear"}]}]}`, text(t, cards))
	well, err := r.GetHealth(t.Context(), &pb.GetHealthRequest{})
	require.NoError(t, err)
	assert.True(t, well.GetReady())
	var providers []string
	for _, p := range well.GetProviders() {
		providers = append(providers, strings.TrimSpace(fmt.Sprint(p.GetComponent().GetKind(), " ", p.GetProfile(), " ", p.GetSelected())))
	}
	assert.ElementsMatch(t, []string{
		"transcription hear true", "synthesis say true", "synthesis other false", "speech_detection  false", "turn_detection  false", "summary  false",
	}, providers)
	defaults := cfg.GetConfiguration().GetDefaults()
	assert.JSONEq(t, `{"options":{"preset":"SPEECH_PRESET_COACH"},"rate":1.5,"quietHours":"22:00-07:00"}`, text(t, defaults))
	for _, k := range kinds {
		if k.GetKind() == "synthesis" {
			assert.Equal(t, []string{"other"}, k.GetOffered())
		} else {
			assert.Empty(t, k.GetOffered())
		}
	}
}

func TestLookingAfterModels(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	first, err := r.InstallModels(t.Context(), &pb.InstallModelsRequest{RequestId: "one", Names: []string{"spare", "basic"}})
	require.NoError(t, err)
	assert.Equal(t, pb.JobKind_JOB_KIND_INSTALL, first.GetJob().GetKind())
	done := r.finish(t, first.GetJob(), nil)
	assert.Equal(t, pb.JobState_JOB_STATE_SUCCEEDED, done.GetState())
	require.Len(t, done.GetOutcomes(), 3)
	assert.Equal(t, pb.ModelResult_MODEL_RESULT_INSTALLED, done.GetOutcomes()[0].GetResult())
	assert.Equal(t, pb.ModelResult_MODEL_RESULT_ALREADY_INSTALLED, done.GetOutcomes()[1].GetResult())
	assert.Equal(t, "spare", done.GetDownload().GetModel())
	assert.Zero(t, r.engine.Loads("spare"), "installing doesn't use it")
	again, err := r.InstallModels(t.Context(), &pb.InstallModelsRequest{RequestId: "one", Names: []string{"spare", "basic"}})
	require.NoError(t, err)
	assert.Equal(t, done.GetId(), again.GetJob().GetId())
	_, err = r.RemoveModels(t.Context(), &pb.RemoveModelsRequest{RequestId: "one", Names: []string{"spare"}})
	assert.Equal(t, "invalid_argument request_reused", codes(t, err))

	// The file no longer selects it, but the service has it loaded.
	r.yaml = strings.Replace(running, "transcription: hear, ", "", 1)
	started, err := r.RemoveModels(t.Context(), &pb.RemoveModelsRequest{RequestId: "two", Names: []string{"spare", "mouth", "ears", "theirs", "nope"}})
	done = r.finish(t, started.GetJob(), err)
	assert.Equal(t, pb.JobState_JOB_STATE_FAILED, done.GetState())
	assert.Nil(t, done.GetFailure(), "the outcomes say it")
	var failures []string
	for _, o := range done.GetOutcomes() {
		failures = append(failures, o.GetFailure())
	}
	assert.Equal(t, []string{"", "selected", "in_use", "external_model", "unknown_model"}, failures)
	var by []string
	for _, p := range done.GetOutcomes()[1].GetSelectedBy() {
		by = append(by, p.GetKind()+" "+p.GetName())
	}
	assert.Equal(t, []string{"synthesis other", "synthesis say"}, by, "offered counts too")

	list, err := r.ListModels(t.Context(), &pb.ListModelsRequest{})
	require.NoError(t, err)
	states := map[string]pb.ModelState{}
	for _, m := range list.GetModels() {
		states[m.GetName()] = m.GetState()
	}
	assert.Equal(t, pb.ModelState_MODEL_STATE_INSTALLED, states["ears"])
	assert.Equal(t, pb.ModelState_MODEL_STATE_NOT_INSTALLED, states["spare"])
	assert.Equal(t, "basic", list.GetPresets()[0].GetName())

	r.cat.Models["spare"].Files[0].URL = "http://127.0.0.1:1/?sig=" + pasted
	install, err := r.InstallModels(t.Context(), &pb.InstallModelsRequest{RequestId: "three", Names: []string{"spare"}})
	done = r.finish(t, install.GetJob(), err)
	assert.Equal(t, "download_failed", done.GetOutcomes()[0].GetFailure())
	assert.Contains(t, r.logs.String(), "download_failed")
	assert.NotContains(t, r.logs.String(), pasted)
	all, err := r.ListJobs(t.Context(), &pb.ListJobsRequest{})
	require.NoError(t, err)
	assert.Len(t, all.GetJobs(), 3)
	_, err = r.CancelJob(t.Context(), &pb.CancelJobRequest{Id: done.GetId()})
	require.NoError(t, err)
}

func (r *rig) reload(t *testing.T, id string) *pb.Job {
	t.Helper()
	started, err := r.ReloadConfiguration(t.Context(), &pb.ReloadConfigurationRequest{RequestId: id})
	return r.finish(t, started.GetJob(), err)
}

func TestReloading(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	r.yaml = strings.Replace(running, "device: gpu", "device: cpu", 1) + "admin_secret_file: /" + path + "/other\n"
	checked, err := r.CheckConfiguration(t.Context(), &pb.CheckConfigurationRequest{})
	require.NoError(t, err)
	assert.Empty(t, checked.GetProblems())
	assert.Equal(t, []string{"admin_secret_file"}, checked.GetNeedsRestart())
	assert.Equal(t, 1, r.engine.Loads("ears"), "checking loads nothing")
	done := r.reload(t, "one")
	assert.Equal(t, pb.JobState_JOB_STATE_SUCCEEDED, done.GetState())
	assert.Equal(t, []string{"admin_secret_file"}, done.GetReload().GetNeedsRestart())
	changed := map[string]pb.ProfileChange{}
	for _, k := range done.GetReload().GetProfiles() {
		changed[k.GetKind()] = k.GetChange()
	}
	assert.Equal(t, map[string]pb.ProfileChange{
		"transcription": pb.ProfileChange_PROFILE_CHANGE_LOADED, "synthesis": pb.ProfileChange_PROFILE_CHANGE_KEPT,
		"speech_detection": pb.ProfileChange_PROFILE_CHANGE_OFF, "turn_detection": pb.ProfileChange_PROFILE_CHANGE_OFF, "summary": pb.ProfileChange_PROFILE_CHANGE_OFF,
	}, changed)

	r.yaml = strings.Replace(running, "synthesis: say}", "synthesis: say, speech_detection: vad}", 1)
	done = r.reload(t, "two")
	assert.Equal(t, pb.JobState_JOB_STATE_FAILED, done.GetState())
	assert.Equal(t, "providers_failed", done.GetFailure().GetCode())
	assert.Equal(t, "model_not_installed", done.GetFailure().GetProviders()[0].GetReason())
	assert.Equal(t, "vad", done.GetFailure().GetProviders()[0].GetModel())

	r.yaml = "log_level: " + pasted + "\nlisten: " + pasted
	done = r.reload(t, "three")
	assert.Equal(t, "configuration_invalid", done.GetFailure().GetCode())
	assert.Equal(t, "log_level", done.GetFailure().GetProblems()[0].GetSetting())
	r.yaml = "listen: ''\n" + pasted + ": 1"
	assert.EqualValues(t, 2, r.reload(t, "four").GetFailure().GetProblems()[0].GetLine())
	bad, err := r.CheckConfiguration(t.Context(), &pb.CheckConfigurationRequest{})
	require.NoError(t, err)
	assert.JSONEq(t, `{"problems":[{"line":2}]}`, text(t, bad))
	_, err = r.ListModels(t.Context(), &pb.ListModelsRequest{})
	assert.Equal(t, "failed_precondition configuration_invalid", codes(t, err))
	assert.NotContains(t, text(t, done), pasted)
	assert.NotContains(t, r.logs.String(), pasted, "the log can be shared more widely than the file")

	now, err := r.GetConfiguration(t.Context(), &pb.GetConfigurationRequest{})
	require.NoError(t, err)
	assert.Equal(t, "hear", now.GetConfiguration().GetKinds()[0].GetSelected(), "it goes on with what it had")
}

func TestAnOldVersionThatStays(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	was := r.cat.Models["spare"]
	modeltest.Install(t, r.store, was)
	r.cat.Models["spare"] = r.server.Model("spare", config.Synthesis, "newer")
	old := filepath.Join(r.models, "spare", was.Version())
	require.NoError(t, os.Chmod(old, 0o500)) // #nosec G302 -- its files can't be deleted
	t.Cleanup(func() {
		_ = os.Chmod(old, 0o700)                                                         // #nosec G302 -- a directory
		_ = os.Chmod(filepath.Join(r.models, "spare", ".tmp-old-"+was.Version()), 0o700) // #nosec G302 -- a directory
	})
	started, err := r.UpdateModels(t.Context(), &pb.UpdateModelsRequest{RequestId: "a", Names: []string{"spare"}})
	done := r.finish(t, started.GetJob(), err)
	assert.Equal(t, pb.JobState_JOB_STATE_SUCCEEDED, done.GetState())
	assert.Equal(t, pb.ModelResult_MODEL_RESULT_UPDATED, done.GetOutcomes()[0].GetResult())
	assert.True(t, done.GetOutcomes()[0].GetOldVersionLeft())
	assert.Empty(t, done.GetOutcomes()[0].GetFailure())
	assert.Contains(t, r.logs.String(), "older version is still there")
}

// What the system says of a file is for the log alone.
func TestTroubleOnTheServer(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(o *adminapi.Options) {
		require.NoError(t, os.Remove(filepath.Join(o.Cards.Sys, "class", "drm", "card0", "device")))
		require.NoError(t, os.RemoveAll(filepath.Join(o.Cards.Sys, "class", "drm")))
		require.NoError(t, os.WriteFile(filepath.Join(o.Cards.Sys, "class", "drm"), nil, 0o600))
	})
	_, err := r.GetHardware(t.Context(), &pb.GetHardwareRequest{})
	assert.Equal(t, "internal internal", codes(t, err))
	assert.NotContains(t, err.Error(), "drm")
	require.NoError(t, os.WriteFile(filepath.Join(r.models, "vad"), nil, 0o600))
	_, err = r.ListModels(t.Context(), &pb.ListModelsRequest{})
	assert.Equal(t, "internal internal", codes(t, err))
	assert.NotContains(t, err.Error(), path)
	assert.Contains(t, r.logs.String(), path)
}

func TestARequestThatMakesNoSense(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	install := func(id string, names ...string) error {
		_, err := r.InstallModels(t.Context(), &pb.InstallModelsRequest{RequestId: id, Names: names})
		return err
	}
	for name, err := range map[string]error{
		"no id": install("", "spare"), "a long id": install(strings.Repeat("a", 65), "spare"), "an odd id": install("a b", "spare"),
		"no names": install("a"), "a path": install("a", "../ears"), "many": install("a", slices.Repeat([]string{"ears"}, 101)...),
	} {
		assert.Equal(t, "invalid_argument invalid", codes(t, err), name)
	}
	_, err := r.RemoveModels(t.Context(), &pb.RemoveModelsRequest{RequestId: "a"})
	assert.Equal(t, "invalid_argument invalid", codes(t, err), "none doesn't mean all")
	newer := &pb.VerifyModelsRequest{RequestId: "a"}
	newer.ProtoReflect().SetUnknown([]byte{0xf8, 0x01, 0x01}) // field 31
	_, err = r.VerifyModels(t.Context(), newer)
	assert.Equal(t, "unimplemented unknown_field", codes(t, err))
	assert.Empty(t, r.jobs.List())
}

func TestItNeedsAllItsParts(t *testing.T) {
	t.Parallel()
	_, err := adminapi.New(&adminapi.Options{})
	require.Error(t, err)
}
