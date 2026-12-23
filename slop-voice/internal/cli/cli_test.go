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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/cli"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/openaispeech"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/speechtest"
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
	o.Listen = "127.0.0.1:0"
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

func TestHealthOfSomethingElse(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	other := &http.Server{Handler: http.NotFoundHandler()}
	go func() { _ = other.Serve(l) }()
	defer func() { _ = other.Close() }()
	_, err = run(t.Context(), &cli.Options{Listen: l.Addr().String()}, "health")
	require.ErrorContains(t, err, "isn't slop-voice")
}
