package cli_test

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/cli"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/openaispeech"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/silero"
	"github.com/lowaa/slop-factory/slop-voice/internal/smartturn"
	"github.com/lowaa/slop-factory/slop-voice/internal/speechtest"
	"github.com/lowaa/slop-factory/slop-voice/internal/transcribecpp"
	"github.com/lowaa/slop-factory/slop-voice/internal/voiceapi"
	"github.com/lowaa/slop-factory/slop-voice/internal/voicetest"
	"github.com/lowaa/slop-factory/slop-voice/internal/whisper"
)

const (
	waitFor = 10 * time.Second
	tick    = 10 * time.Millisecond
)

func write(t *testing.T, yaml string) string {
	t.Helper()
	isolate(t)
	path := filepath.Join(t.TempDir(), config.FileName)
	require.NoError(t, os.WriteFile(path, []byte(yaml), 0o600))
	return path
}

// isolate gives the test directories of its own for models and the control
// socket, whose path has to be short.
func isolate(t *testing.T) {
	t.Helper()
	if os.Getenv("SLOP_VOICE_TEST") == t.Name() {
		return
	}
	dir, err := os.MkdirTemp("", "sv")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("SLOP_VOICE_TEST", t.Name())
	t.Setenv("XDG_RUNTIME_DIR", dir)
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))
}

func run(ctx context.Context, o *cli.Options, args ...string) (string, error) {
	var out bytes.Buffer
	c := cli.New(o)
	c.SetArgs(args)
	c.SetOut(&out)
	c.SetErr(&out)
	err := c.ExecuteContext(ctx)
	return out.String(), err
}

// running is a service started by its own command.
type running struct {
	address, config string
	stop            context.CancelFunc
	done            chan error

	mu   sync.Mutex
	logs strings.Builder
}

func (r *running) text() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.logs.String()
}

var served = regexp.MustCompile(`msg=serving address=(\S+)`)

func serve(t *testing.T, o *cli.Options, yaml string) *running {
	t.Helper()
	if o.Listen == "" {
		o.Listen = "127.0.0.1:0"
	}
	ctx, stop := context.WithCancel(t.Context())
	r := &running{config: write(t, yaml), stop: stop, done: make(chan error, 1)}
	from, to := io.Pipe()
	c := cli.New(o)
	c.SetArgs([]string{"serve", "--config", r.config})
	c.SetErr(to)
	c.SetOut(to)
	go func() { r.done <- c.ExecuteContext(ctx); _ = to.Close() }()
	address := make(chan string, 1)
	read := make(chan struct{})
	go func() {
		defer close(read)
		for lines := bufio.NewScanner(from); lines.Scan(); {
			r.mu.Lock()
			r.logs.WriteString(lines.Text() + "\n")
			r.mu.Unlock()
			if m := served.FindStringSubmatch(lines.Text()); m != nil {
				address <- m[1]
			}
		}
	}()
	t.Cleanup(func() { stop(); <-read })
	select {
	case r.address = <-address:
	case err := <-r.done:
		require.FailNow(t, "didn't start", "%v", err)
	}
	return r
}

func TestServeAndHealth(t *testing.T) {
	stub := speechtest.New(t)
	r := serve(t, &cli.Options{}, speechtest.YAML(openaispeech.Name, stub, stub))
	at := &cli.Options{Listen: r.address}
	// Loading is quick here, but may not be over at the first question.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		out, err := run(t.Context(), at, "health")
		assert.NoError(c, err)
		assert.Contains(c, out, "transcription: ready")
		assert.Contains(c, out, "speech_detection: unconfigured")
	}, waitFor, tick)
	r.stop()
	require.NoError(t, <-r.done)
	_, err := run(t.Context(), at, "health")
	require.ErrorContains(t, err, "no service at")
}

func TestHealthAsksWhereTheConfigSays(t *testing.T) {
	r := serve(t, &cli.Options{}, "")
	path := write(t, "listen: "+r.address)
	_, err := run(t.Context(), &cli.Options{}, "health", "--config", path)
	require.EqualError(t, err, "not ready")
	_, err = run(t.Context(), &cli.Options{}, "health", "--config", write(t, "listen: here"))
	require.ErrorContains(t, err, "listen: expected")
	_, err = run(t.Context(), &cli.Options{}, "config", "check", "--config", write(t, "listen: here"))
	require.ErrorContains(t, err, "listen: expected")
	_, err = run(t.Context(), &cli.Options{Listen: "not an address"}, "health")
	require.ErrorContains(t, err, "invalid character")
	// With no config it asks at the usual address, where anything may answer.
	missing := filepath.Join(t.TempDir(), "none.yaml")
	if _, err = run(t.Context(), &cli.Options{}, "health", "--config", missing); err != nil {
		assert.NotContains(t, err.Error(), missing)
	}
}

func TestPagesAreBehindTheServicesOwnRoutes(t *testing.T) {
	pages := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	r := serve(t, &cli.Options{Pages: pages}, "")
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	for path, want := range map[string]int{"/": 418, "/any": 418, "/healthz": 200, "/readyz": 503, voiceapi.Path + "GetReadiness": 403} {
		res, err := client.Get("http://" + r.address + path)
		require.NoError(t, err)
		_ = res.Body.Close()
		assert.Equal(t, want, res.StatusCode, path)
	}
}

func TestLimitsThatCantWorkStopTheService(t *testing.T) {
	limits := voiceapi.DefaultLimits()
	limits.Renew = limits.Stream + time.Second
	_, err := run(t.Context(), &cli.Options{Limits: limits}, "serve", "--config", write(t, ""))
	require.ErrorContains(t, err, "Renew comes before Stream")
}

func TestAnAddressInUseStopsTheService(t *testing.T) {
	r := serve(t, &cli.Options{}, "")
	_, err := run(t.Context(), &cli.Options{Listen: r.address}, "serve", "--config", write(t, ""))
	require.ErrorContains(t, err, "in use")
}

func TestHealthOfAServiceThatIsntReady(t *testing.T) {
	r := serve(t, &cli.Options{}, "")
	out, err := run(t.Context(), &cli.Options{Listen: r.address}, "health")
	require.EqualError(t, err, "not ready")
	assert.Contains(t, out, "synthesis: unconfigured")
}

// The service answers while a model loads, and stops without waiting for it.
func TestServingWhileLoading(t *testing.T) {
	loading := make(chan struct{})
	registry := provider.Registry{"slow": {
		Info: config.AdapterInfo{Kinds: config.Kinds(), Local: true},
		New: func(ctx context.Context, _ *config.Profile) (provider.Provider, error) {
			close(loading)
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}}
	r := serve(t, &cli.Options{Registry: registry}, "selected: {transcription: a}\ntranscription: {a: {adapter: slow, model: m}}")
	<-loading
	out, err := run(t.Context(), &cli.Options{Listen: r.address}, "health")
	require.Error(t, err)
	assert.Contains(t, out, "transcription: loading")
	r.stop()
	require.NoError(t, <-r.done)
}

// nothing is a provider that does no kind's work.
type nothing struct{}

func (nothing) Ready(context.Context) error { return nil }
func (nothing) Close() error                { return nil }

func TestAProgrammingMistakeInAnAdapterStopsTheService(t *testing.T) {
	registry := provider.Registry{"wrong": {
		Info: config.AdapterInfo{Kinds: config.Kinds(), Local: true},
		New:  func(context.Context, *config.Profile) (provider.Provider, error) { return nothing{}, nil },
	}}
	_, err := run(t.Context(), &cli.Options{Listen: "127.0.0.1:0", Registry: registry}, "serve",
		"--config", write(t, "selected: {transcription: a}\ntranscription: {a: {adapter: wrong, model: m}}"))
	require.ErrorContains(t, err, "loading the providers")
}

func TestServeRefusesToStart(t *testing.T) {
	_, err := run(t.Context(), &cli.Options{}, "serve", "--config", filepath.Join(t.TempDir(), "none"))
	require.ErrorIs(t, err, os.ErrNotExist)

	cloud := fmt.Sprintf("selected: {synthesis: c}\nsynthesis: {c: {adapter: %s, model: m, endpoint: 'https://api.example', voices: [a]}}", openaispeech.Name)
	_, err = run(t.Context(), &cli.Options{Listen: "127.0.0.1:0"}, "serve", "--config", write(t, cloud))
	require.ErrorContains(t, err, "local_only: false")

	taken, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = taken.Close() }()
	_, err = run(t.Context(), &cli.Options{Listen: taken.Addr().String()}, "serve", "--config", write(t, ""))
	require.ErrorContains(t, err, "address already in use")
}

// net/http logs what a server sends unasked, word for word, through the
// standard logger.
func TestWhatLibrariesLogIsWithheld(t *testing.T) {
	was := log.Writer()
	r := serve(t, &cli.Options{}, "")
	log.Print("Unsolicited response starting with MARKER")
	r.stop()
	require.NoError(t, <-r.done)
	assert.Equal(t, was, log.Writer(), "put back afterwards")
	require.EventuallyWithT(t, func(c *assert.CollectT) { assert.Contains(c, r.text(), "a library logged something") }, waitFor, tick)
	assert.NotContains(t, r.text(), "MARKER")
}

func TestConfigCheckSaysWhereDataGoes(t *testing.T) {
	stub := speechtest.New(t)
	out, err := run(t.Context(), &cli.Options{}, "config", "check", "--config", write(t, speechtest.YAML(openaispeech.Name, stub, stub)))
	require.NoError(t, err)
	assert.Contains(t, out, "transcription: hear, model stub-model, on this machine at 127.0.0.1:")
	assert.Contains(t, out, "turn_detection: off")
	assert.Empty(t, stub.Requests(), "it only reads the file")

	registry := cli.Registry(t.TempDir())
	registry["engine"] = &provider.Adapter{Info: config.AdapterInfo{Kinds: config.Kinds(), Local: true}}
	out, err = run(t.Context(), &cli.Options{Registry: registry}, "config", "check", "--config", write(t, `
local_only: false
selected: {transcription: card, synthesis: cloud}
offered: {transcription: [spare]}
transcription: {card: {adapter: engine, model: m, device: gpu}, spare: {adapter: engine, model: n}}
synthesis: {cloud: {adapter: openai-compatible, model: m, endpoint: "https://api.example/v1", sends_off_host: true, voices: [a]}}
`))
	require.NoError(t, err)
	assert.Contains(t, out, "transcription: card, model m, on this machine's gpu")
	assert.Contains(t, out, "transcription: also offered, spare, model n, on this machine's cpu")
	assert.Contains(t, out, "synthesis: cloud, model m. SENDS DATA OFF THIS MACHINE, to or through api.example")

	// As the README has it, of this build's own catalogue.
	const own = "selected: {synthesis: own}\nsynthesis: {own: {adapter: kokoro, model: kokoro, voices: [bf_emma, af_heart], pronunciations: {nginx: engine ex, GIF: /ʤˈɪf/}, device: %s}}"
	out, err = run(t.Context(), &cli.Options{}, "config", "check", "--config", write(t, fmt.Sprintf(own, "cpu")))
	require.NoError(t, err)
	assert.Contains(t, out, "synthesis: own, model kokoro, on this machine's cpu")
	_, err = run(t.Context(), &cli.Options{}, "config", "check", "--config", write(t, fmt.Sprintf(own, "gpu")))
	require.ErrorContains(t, err, "kokoro runs only on: cpu")

	_, err = run(t.Context(), &cli.Options{}, "config", "check", "--config", write(t, "nope: 1"))
	require.ErrorContains(t, err, "nope")
}

const warning = "anyone who can reach this address can use slop-voice"

func TestTheWarningAboutAnOpenAddress(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "secret")
	require.NoError(t, os.WriteFile(secret, []byte("open-sesame\n"), 0o600))
	for name, tc := range map[string]struct {
		listen, yaml string
		want         int
	}{
		"this machine alone":        {listen: "127.0.0.1:0"},
		"every address":             {listen: "0.0.0.0:0", want: 1},
		"every address, and secret": {listen: "0.0.0.0:0", yaml: "secret_file: " + secret},
	} {
		t.Run(name, func(t *testing.T) {
			r := serve(t, &cli.Options{Listen: tc.listen}, tc.yaml+"\n")
			r.stop()
			require.NoError(t, <-r.done, "it starts all the same")
			require.EventuallyWithT(t, func(c *assert.CollectT) { assert.Contains(c, r.text(), "no page can use slop-voice yet") }, waitFor, tick)
			assert.Equal(t, tc.want, strings.Count(r.text(), warning))
			assert.NotContains(t, r.text(), "sesame")
		})
	}
}

func TestASecretThatCantBeReadStopsTheService(t *testing.T) {
	_, err := run(t.Context(), &cli.Options{Listen: "127.0.0.1:0"}, "serve", "--config", write(t, "secret_file: none"))
	require.ErrorContains(t, err, "secret_file")
	require.ErrorIs(t, err, os.ErrNotExist)
}

// The address and the listed page come from the config.
const page = "http://192.0.2.20:7842"

// caller is a page's side of one stream.
type caller struct {
	t *testing.T
	pb.VoiceServiceConverseClientStream
}

func call(t *testing.T, r *running) *caller {
	t.Helper()
	return callOver(t, r, origin(page), pb.OpenReason_OPEN_REASON_FIRST)
}

func callOver(t *testing.T, r *running, transport http.RoundTripper, why pb.OpenReason) *caller {
	t.Helper()
	c := pb.NewVoiceServiceClient(connect.NewClient(connecthttp.NewTransport(&http.Client{Transport: transport}, "http://"+r.address,
		connecthttp.WithWebSocket(), connecthttp.WithCodecs(connectproto.NewBinaryCodec()))))
	s, err := c.Converse(t.Context())
	require.NoError(t, err)
	pcm := func(rate int32) *pb.AudioFormat {
		return &pb.AudioFormat{Encoding: pb.Encoding_ENCODING_PCM_S16LE, SampleRate: rate}
	}
	require.NoError(t, s.Send(&pb.ConverseRequest{Kind: &pb.ConverseRequest_Start{Start: &pb.Start{Input: pcm(16000), Output: pcm(24000), Mode: pb.Mode_MODE_PUSH_TO_TALK, Reason: why}}}))
	return &caller{t: t, VoiceServiceConverseClientStream: s}
}

func (c *caller) speak(id, text string) {
	c.t.Helper()
	require.NoError(c.t, c.Send(&pb.ConverseRequest{Kind: &pb.ConverseRequest_Speak{Speak: &pb.Speak{
		PlaybackId: id, Source: &pb.Speak_Reply{Reply: &pb.ReplySource{Text: text}},
	}}}))
}

// hear plays speech as it comes, until it ends or n bytes of it are heard.
func (c *caller) hear(id string, heard []byte, n int) ([]byte, *pb.PlaybackEnded) {
	c.t.Helper()
	for len(heard) < n {
		m, err := c.Receive()
		require.NoError(c.t, err)
		if e := m.GetPlaybackEnded(); e != nil {
			return heard, e
		}
		if a := m.GetSpeechAudio(); a != nil {
			heard = append(heard, a.GetPcm()...)
			require.NoError(c.t, c.Send(&pb.ConverseRequest{Kind: &pb.ConverseRequest_PlaybackProgress{PlaybackProgress: &pb.PlaybackProgress{
				PlaybackId: id, PlayedSamples: int64(len(heard) / 2),
			}}}))
		}
	}
	return heard, nil
}

func TestAReloadDuringAConversation(t *testing.T) {
	const words = "one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen"
	o := &cli.Options{Registry: voicetest.Registry(), Prepare: voicetest.AsWritten{}}
	r := serve(t, o, voicetest.Config+"allowed_origins: ['"+page+"']\n")
	at := &cli.Options{Registry: voicetest.Registry(), Listen: r.address}
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		_, err := run(t.Context(), at, "health")
		assert.NoError(c, err)
	}, waitFor, tick)
	c := call(t, r)
	defer func() { _ = c.Close() }()
	c.speak("whole", words)
	whole, ended := c.hear("whole", nil, math.MaxInt)
	require.Equal(t, pb.PlaybackEndReason_PLAYBACK_END_REASON_FINISHED, ended.GetReason())

	c.speak("cut", words)
	began, _ := c.hear("cut", nil, 1)
	edited := strings.Replace(voicetest.Config, "[low, high]", "[high, low]", 1) + "allowed_origins: ['" + page + "', 'https://desk.example.test']\n"
	require.NoError(t, os.WriteFile(r.config, []byte(edited), 0o600))
	out, err := run(t.Context(), at, "config", "reload")
	require.NoError(t, err)
	assert.Contains(t, out, "synthesis: now scripted")
	assert.Contains(t, out, "allowed_origins: changed, and needs a restart")
	assert.NotContains(t, out, "listen:")
	heard, _ := c.hear("cut", began, math.MaxInt)
	assert.True(t, bytes.Equal(whole, heard), "a reply ends in the voice it began in")

	c.speak("next", words)
	next, _ := c.hear("next", nil, math.MaxInt)
	assert.Len(t, next, len(whole))
	assert.False(t, bytes.Equal(whole, next), "the next, on the same stream, has the new voice")
}

type origin string

func (o origin) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Origin", string(o))
	return http.DefaultTransport.RoundTrip(r)
}

func TestHealthOfSomethingElse(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	other := &http.Server{Handler: http.NotFoundHandler()}
	go func() { _ = other.Serve(l) }()
	defer func() { _ = other.Close() }()
	_, err = run(t.Context(), &cli.Options{Listen: l.Addr().String()}, "health")
	require.ErrorContains(t, err, "isn't slop-voice")
}

func TestSaysWhichEngineIsNotInstalled(t *testing.T) {
	t.Parallel()
	for name, kind := range map[string]config.Kind{
		whisper.Name: config.Transcription, transcribecpp.Name: config.Transcription, silero.Name: config.SpeechDetection, smartturn.Name: config.TurnDetection,
	} {
		_, err := cli.Registry(t.TempDir())[name].Load(t.Context(), &provider.Local{
			Profile: &config.Profile{Kind: kind, Name: "here", Timeout: time.Minute}, Dir: t.TempDir(),
		})
		require.EqualError(t, err, string(kind)+" provider here: engine_not_installed")
	}
}
