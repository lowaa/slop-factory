package cli_test

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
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
	"github.com/lowaa/slop-factory/slop-voice/internal/speechtest"
	"github.com/lowaa/slop-factory/slop-voice/internal/voiceapi"
	"github.com/lowaa/slop-factory/slop-voice/internal/voicetest"
)

const (
	waitFor = 10 * time.Second
	tick    = 10 * time.Millisecond
)

func write(t *testing.T, yaml string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), config.FileName)
	require.NoError(t, os.WriteFile(path, []byte(yaml), 0o600))
	return path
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
	address string
	stop    context.CancelFunc
	done    chan error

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
	r := &running{stop: stop, done: make(chan error, 1)}
	from, to := io.Pipe()
	c := cli.New(o)
	c.SetArgs([]string{"serve", "--config", write(t, yaml)})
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

	registry := cli.Registry()
	registry["engine"] = &provider.Adapter{Info: config.AdapterInfo{Kinds: config.Kinds(), Local: true}}
	out, err = run(t.Context(), &cli.Options{Registry: registry}, "config", "check", "--config", write(t, `
local_only: false
selected: {transcription: card, synthesis: cloud}
transcription: {card: {adapter: engine, model: m, device: gpu}}
synthesis: {cloud: {adapter: openai-compatible, model: m, endpoint: "https://api.example/v1", sends_off_host: true, voices: [a]}}
`))
	require.NoError(t, err)
	assert.Contains(t, out, "transcription: card, model m, on this machine's gpu")
	assert.Contains(t, out, "synthesis: cloud, model m. SENDS DATA OFF THIS MACHINE, to or through api.example")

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

// The address and the listed page come from the config, and the real build
// has no filter for replies, so it says none.
func TestTheRealBuildSpeaksNoReplies(t *testing.T) {
	const page = "http://192.0.2.20:7842"
	r := serve(t, &cli.Options{Registry: voicetest.Registry()}, voicetest.Config+"allowed_origins: ['"+page+"']\n")
	c := pb.NewVoiceServiceClient(connect.NewClient(connecthttp.NewTransport(&http.Client{Transport: origin(page)}, "http://"+r.address,
		connecthttp.WithWebSocket(), connecthttp.WithCodecs(connectproto.NewBinaryCodec()))))
	s, err := c.Converse(t.Context())
	require.NoError(t, err)
	defer func() { _ = s.Close() }()
	pcm := func(rate int32) *pb.AudioFormat {
		return &pb.AudioFormat{Encoding: pb.Encoding_ENCODING_PCM_S16LE, SampleRate: rate}
	}
	require.NoError(t, s.Send(&pb.ConverseRequest{Kind: &pb.ConverseRequest_Start{Start: &pb.Start{Input: pcm(16000), Output: pcm(24000)}}}))
	require.NoError(t, s.Send(&pb.ConverseRequest{Kind: &pb.ConverseRequest_Speak{Speak: &pb.Speak{PlaybackId: "a", Source: &pb.Speak_Reply{Reply: &pb.ReplySource{Text: "x"}}}}}))
	for {
		m, err := s.Receive()
		require.NoError(t, err)
		require.Nil(t, m.GetSpeechAudio())
		if e := m.GetPlaybackEnded(); e != nil {
			assert.Equal(t, "speech_unavailable", e.GetFailure())
			break
		}
	}
	// A stream that is still open doesn't hold up stopping.
	r.stop()
	require.NoError(t, <-r.done)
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
