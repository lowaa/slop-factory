// Package pisummary is the summary adapter that runs pi, through the shared
// harness module. Each summary has a session of its own, which has no tools,
// is never saved, and reaches only the profile's endpoint.
package pisummary

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/adapter"
	"github.com/lowaa/slop-factory/harness/pi"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/openaiapi"
	"github.com/lowaa/slop-factory/slop-voice/internal/pihome"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// Name is what a profile's adapter setting calls it: the harness's name.
const Name = pi.Name

const (
	// contextTokens is what pi takes the model's context to be. What is sent
	// is far shorter.
	contextTokens = 32 << 10
	maxTokens     = 800
	// kept is how long a model surely stays loaded after its last use: Ollama
	// lets go of it after 5 minutes.
	kept = 4 * time.Minute
)

// Options configures Adapter. The zero value is production's.
type Options struct {
	// Binary is pi, found on PATH by default.
	Binary string
	// Environ is what the service's own environment is, os.Environ by default.
	Environ func() []string
	// Clock measures the profile's Timeout; the wall clock when nil.
	Clock clock.Clock
}

// Adapter registers it.
func Adapter(o *Options) *provider.Adapter {
	return &provider.Adapter{
		Info: config.AdapterInfo{Kinds: []config.Kind{config.Summary}},
		New: func(_ context.Context, p *config.Profile) (provider.Provider, error) {
			s, err := build(o, p)
			if err != nil {
				return nil, err // a nil *summariser would be a Provider, and be closed
			}
			return s, nil
		},
	}
}

func build(o *Options, p *config.Profile) (*summariser, error) {
	api, err := openaiapi.New(p)
	if err != nil {
		return nil, err
	}
	s := &summariser{Client: api, clock: clock.Or(o.Clock)}
	if s.relay, err = newRelay(api); err != nil {
		return nil, errors.Join(err, api.Close())
	}
	if s.home, err = pihome.New(&pihome.Options{RelayURL: s.relay.url, ContextTokens: contextTokens, MaxTokens: maxTokens}); err != nil {
		return nil, errors.Join(err, s.relay.close(), api.Close())
	}
	environ := o.Environ
	if environ == nil {
		environ = os.Environ
	}
	s.harness = &pi.Harness{
		Base: adapter.Base{
			Binary: o.Binary, Clock: s.clock, Environ: func() []string { return needed(environ()) },
			// The harness's own log can quote what pi says.
			Logger: slog.New(slog.DiscardHandler),
		},
		AgentDir: s.home.AgentDir(),
	}
	return s, nil
}

// needed is the little of the service's environment that pi gets. The rest
// could hold keys, or a proxy that would carry the conversation elsewhere.
func needed(environ []string) []string {
	names := []string{"PATH", "HOME", "USER", "LANG", "LC_ALL", "TMPDIR"}
	return slices.DeleteFunc(slices.Clone(environ), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return !slices.Contains(names, name)
	})
}

type summariser struct {
	*openaiapi.Client
	clock   clock.Clock
	relay   *relay
	home    *pihome.Home
	harness *pi.Harness

	mu sync.Mutex
	// tried is the pi that a session was started on to see that it works.
	tried *installed

	// used is when the model last had something to answer, as Unix nanoseconds.
	used atomic.Int64
	// warming is held by whoever has the model loaded.
	warming sync.Mutex
}

// installed tells one pi from another put in its place.
type installed struct {
	path    string
	size    int64
	changed time.Time
}

// Close implements provider.Provider.
func (s *summariser) Close() error {
	return errors.Join(s.relay.close(), s.home.Close(), s.Client.Close())
}

// Ready checks the endpoint, and once for each pi installed, that a session
// can be started with no tools.
func (s *summariser) Ready(ctx context.Context) error {
	if err := s.tryHarness(ctx); err != nil {
		return err
	}
	return s.Client.Ready(ctx)
}

func (s *summariser) tryHarness(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now, err := s.find()
	if err != nil {
		return provider.NewError(s.Profile, provider.ReasonHarnessUnavailable)
	}
	if s.tried != nil && *s.tried == *now {
		return nil
	}
	conv, err := s.harness.Start(ctx, s.workspace("", "none"), nil)
	if err != nil {
		return s.startFailure(ctx, err)
	}
	end(conv)
	s.tried = now
	return nil
}

// Warm implements provider.Warmer. It goes straight to the endpoint: there is
// no conversation to keep from pi, whose start would only take longer.
func (s *summariser) Warm(ctx context.Context) error {
	if s.Profile.Destination().OffHost || !s.warming.TryLock() {
		return nil
	}
	defer s.warming.Unlock()
	if used := s.used.Load(); used != 0 && s.clock.Now().Sub(time.Unix(0, used)) < kept {
		return nil
	}
	body, _ := json.Marshal(map[string]any{ // which can't fail for these types
		"model": s.Profile.Model, "max_tokens": 1, "messages": []any{map[string]string{"role": "user", "content": "Hello."}},
	})
	ctx, cancel := provider.WithTimeout(ctx, s.clock, s.Profile)
	defer cancel()
	res, err := s.Do(ctx, &openaiapi.Call{
		Method: http.MethodPost, Path: completions, ContentType: "application/json", Body: bytes.NewReader(body), Length: int64(len(body)),
	})
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	// A server may answer before the model is loaded: closing sooner would call
	// that off.
	if _, err := io.Copy(io.Discard, io.LimitReader(res.Body, maxAnswer)); err != nil {
		return err
	}
	s.used.Store(s.clock.Now().UnixNano())
	return nil
}

func (s *summariser) find() (*installed, error) {
	path, err := s.harness.LookPath(pi.Descriptor)
	if err != nil {
		return nil, err
	}
	if path, err = exec.LookPath(path); err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	return &installed{path: path, size: info.Size(), changed: info.ModTime()}, nil
}

func (s *summariser) present() bool {
	_, err := s.find()
	return err == nil
}

func (s *summariser) workspace(instructions, key string) *harness.Workspace {
	return &harness.Workspace{
		Dir: s.home.WorkDir(), Model: pihome.Model, SystemPrompt: instructions, ToolFree: true, Ephemeral: true,
		Env: map[string]string{
			pihome.KeyEnv: key, "PI_OFFLINE": "1", "PI_TELEMETRY": "0", "PI_SKIP_VERSION_CHECK": "1",
			"NO_PROXY": "127.0.0.1",
		},
	}
}

// startFailure is why a session couldn't be started. Its own text can quote
// pi, so it is dropped.
func (s *summariser) startFailure(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		return s.Failure(ctx, ctx.Err())
	case !s.present():
		return provider.NewError(s.Profile, provider.ReasonHarnessUnavailable)
	case errors.Is(err, harness.ErrToolFree), errors.Is(err, harness.ErrUnsupported):
		return provider.NewError(s.Profile, provider.ReasonNotToolFree)
	}
	return provider.NewError(s.Profile, provider.ReasonHarnessUnavailable)
}

// Summarise implements provider.Summariser.
func (s *summariser) Summarise(ctx context.Context, p *provider.Prompt) (content.Text, error) {
	ctx, cancel := provider.WithTimeout(ctx, s.clock, s.Profile)
	defer cancel()
	key, c := s.relay.begin(ctx)
	defer s.relay.end(key)
	conv, err := s.harness.Start(ctx, s.workspace(p.Instructions, key), nil)
	if err != nil {
		return content.Text{}, s.startFailure(ctx, err)
	}
	defer end(conv)
	if err := conv.Send(ctx, &harness.Message{Text: p.Text.Reveal()}); err != nil {
		return content.Text{}, s.startFailure(ctx, err)
	}
	return s.answer(ctx, conv, c)
}

// end stops a session at once: it has nothing to save.
func end(conv harness.Conversation) {
	now, cancel := context.WithCancel(context.Background())
	cancel()
	_ = conv.Stop(now, true)
}

// answer is what the session's one turn says.
func (s *summariser) answer(ctx context.Context, conv harness.Conversation, c *call) (content.Text, error) {
	var said strings.Builder
	for {
		select {
		case <-ctx.Done():
			return content.Text{}, s.Failure(ctx, ctx.Err())
		case err := <-c.failed:
			return content.Text{}, s.relay.contain(err)
		case ev, ok := <-conv.Events():
			switch {
			case !ok:
				return content.Text{}, provider.NewError(s.Profile, provider.ReasonHarnessUnavailable)
			case ev.Kind == harness.Text:
				said.WriteString(ev.Text)
			case ev.Kind == harness.Exited:
				return content.Text{}, s.exit(ev.Err)
			case ev.Kind == harness.TurnEnded:
				return s.finished(&ev, said.String(), c)
			}
		}
	}
}

func (s *summariser) finished(ev *harness.Event, said string, c *call) (content.Text, error) {
	select {
	case err := <-c.failed: // the better account of a turn that failed
		return content.Text{}, s.relay.contain(err)
	default:
	}
	if ev.Outcome != harness.TurnCompleted || strings.TrimSpace(said) == "" {
		return content.Text{}, provider.NewError(s.Profile, provider.ReasonBadResponse)
	}
	s.used.Store(s.clock.Now().UnixNano())
	return content.NewText(said), nil
}

func (s *summariser) exit(err error) error {
	if errors.Is(err, harness.ErrToolFree) {
		return provider.NewError(s.Profile, provider.ReasonNotToolFree)
	}
	return provider.NewError(s.Profile, provider.ReasonHarnessUnavailable)
}
