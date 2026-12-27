package service_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
)

// engine is a transcriber and synthesiser whose readiness is scripted.
type engine struct {
	ready  func(context.Context) error
	probes atomic.Int32
	closed atomic.Int32
}

func (e *engine) Ready(ctx context.Context) error { e.probes.Add(1); return e.ready(ctx) }
func (e *engine) Close() error                    { e.closed.Add(1); return nil }
func (*engine) Encoding() content.Format          { return content.Format{} }
func (*engine) Transcribe(context.Context, *provider.Recording) (*provider.Transcription, error) {
	return &provider.Transcription{}, nil
}
func (*engine) Synthesise(context.Context, *provider.Speech, provider.Sink) error { return nil }

const both = "{transcription: hear, synthesis: say}"

type options struct {
	selected string
	build    func(context.Context, *config.Profile) error
	clock    clock.Clock
}

func start(t *testing.T, e *engine, o *options) *service.Service {
	t.Helper()
	r := provider.Registry{"engine": {
		Info: config.AdapterInfo{Kinds: config.Kinds(), Local: true},
		New: func(ctx context.Context, p *config.Profile) (provider.Provider, error) {
			if o.build != nil {
				if err := o.build(ctx, p); err != nil {
					return nil, err
				}
			}
			return e, nil
		},
	}}
	c, err := config.Parse([]byte("selected: "+o.selected+`
transcription: {hear: {adapter: engine, model: m, device: gpu}}
synthesis: {say: {adapter: engine, model: m, voices: [a]}}
turn_detection: {turn: {adapter: engine, model: m}}
`), &config.Source{Adapters: r.Infos()})
	require.NoError(t, err)
	return service.New(&service.Options{Config: c, Builder: &provider.Builder{Registry: r}, Logger: slog.New(slog.DiscardHandler), Clock: o.clock})
}

func ok(context.Context) error { return nil }

// timed says that it tells when words are said.
type timed struct{ engine }

func (*timed) TimesWords() bool { return true }

func TestLogsWhetherAVoiceTimesItsWords(t *testing.T) {
	t.Parallel()
	logs := &strings.Builder{}
	r := provider.Registry{"engine": {
		Info: config.AdapterInfo{Kinds: config.Kinds(), Local: true},
		New: func(context.Context, *config.Profile) (provider.Provider, error) {
			return &timed{engine{ready: ok}}, nil
		},
	}}
	c, err := config.Parse([]byte("selected: {synthesis: say}\nsynthesis: {say: {adapter: engine, model: m, voices: [a]}}\n"), &config.Source{Adapters: r.Infos()})
	require.NoError(t, err)
	require.NoError(t, service.New(&service.Options{Config: c, Builder: &provider.Builder{Registry: r}, Logger: slog.New(slog.NewTextHandler(logs, nil))}).Load(t.Context()))
	assert.Contains(t, logs.String(), `msg="provider loaded" kind=synthesis profile=say model=m times_words=true`)
}

func TestReadinessFollowsLoadingAndClosing(t *testing.T) {
	t.Parallel()
	e := &engine{ready: ok}
	s := start(t, e, &options{selected: both})
	_, err := s.Acquire()
	require.ErrorIs(t, err, service.ErrLoading)
	r := s.Readiness(t.Context())
	assert.False(t, r.Ready)
	assert.Equal(t, &service.Component{State: service.Loading}, r.Components[config.Transcription])
	assert.Equal(t, &service.Component{State: service.Unconfigured}, r.Components[config.TurnDetection])

	require.NoError(t, s.Load(t.Context()))
	r = s.Readiness(t.Context())
	assert.True(t, r.Ready, "the others are optional")
	assert.Equal(t, &service.Component{State: service.Unconfigured}, r.Components[config.Summary])
	assert.Equal(t, &service.Component{State: service.Ready}, r.Components[config.Synthesis])
	set, err := s.Acquire()
	require.NoError(t, err)
	_, _, err = set.Transcriber("")
	require.NoError(t, err)
	set.Release()

	require.NoError(t, s.Close())
	require.NoError(t, s.Close())
	assert.Equal(t, int32(2), e.closed.Load(), "each provider once")
	assert.False(t, s.Readiness(t.Context()).Ready)
	assert.Empty(t, s.Cards(), "nothing is on a card any more")
}

func TestWhatIsNeededToBeReady(t *testing.T) {
	t.Parallel()
	for selected, want := range map[string]bool{both: true, "{}": false, "{transcription: hear}": false, "{synthesis: say}": false} {
		s := start(t, &engine{ready: ok}, &options{selected: selected})
		require.NoError(t, s.Load(t.Context()))
		assert.Equal(t, want, s.Readiness(t.Context()).Ready, selected)
	}
}

func TestWhyAKindIsntReady(t *testing.T) {
	t.Parallel()
	missing := func(reason provider.Reason) func(context.Context, *config.Profile) error {
		return func(_ context.Context, p *config.Profile) error {
			if p.Kind == config.Transcription {
				return provider.NewError(p, reason)
			}
			return nil
		}
	}
	for name, tc := range map[string]struct {
		build func(context.Context, *config.Profile) error
		ready func(context.Context) error
		want  provider.Reason
	}{
		"not installed":     {build: missing(provider.ReasonModelNotInstalled), ready: ok, want: provider.ReasonModelNotInstalled},
		"no such GPU":       {build: missing(provider.ReasonDeviceUnavailable), ready: ok, want: provider.ReasonDeviceUnavailable},
		"an unknown error":  {ready: func(context.Context) error { return errors.New("MARKER") }, want: provider.ReasonInternal},
		"a panic":           {ready: func(context.Context) error { panic("MARKER") }, want: provider.ReasonInternal},
		"the provider says": {ready: func(context.Context) error { return &provider.Error{Reason: provider.ReasonUnauthorised} }, want: provider.ReasonUnauthorised},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := start(t, &engine{ready: tc.ready}, &options{selected: both, build: tc.build})
			require.NoError(t, s.Load(t.Context()), "the service still runs")
			r := s.Readiness(t.Context())
			assert.False(t, r.Ready)
			assert.Equal(t, &service.Component{State: service.Failed, Reason: tc.want}, r.Components[config.Transcription])
		})
	}
}

func TestADetectorThatIsSelectedMustWork(t *testing.T) {
	t.Parallel()
	s := start(t, &engine{ready: ok}, &options{selected: "{transcription: hear, synthesis: say, turn_detection: turn}",
		build: func(_ context.Context, p *config.Profile) error {
			if p.Kind == config.TurnDetection {
				return provider.NewError(p, provider.ReasonModelNotInstalled)
			}
			return nil
		}})
	require.NoError(t, s.Load(t.Context()))
	assert.False(t, s.Readiness(t.Context()).Ready)
}

func TestAnAnswerIsReusedForAFewSeconds(t *testing.T) {
	t.Parallel()
	c := clock.NewFake(time.Unix(0, 0))
	e := &engine{ready: func(ctx context.Context) error { return ctx.Err() }}
	s := start(t, e, &options{selected: both, clock: c})
	require.NoError(t, s.Load(t.Context()))
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	assert.True(t, s.Readiness(gone).Ready, "a caller that hung up doesn't spoil the answer")
	for range 3 {
		s.Readiness(t.Context())
	}
	assert.Equal(t, int32(2), e.probes.Load())
	c.Advance(5 * time.Second)
	s.Readiness(t.Context())
	assert.Equal(t, int32(4), e.probes.Load())
}

func TestAProbeThatHangsTimesOut(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := start(t, &engine{ready: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }}, &options{selected: both})
		require.NoError(t, s.Load(t.Context()))
		assert.Equal(t, provider.ReasonTimeout, s.Readiness(t.Context()).Components[config.Synthesis].Reason)
	})
}

func TestACancelledLoadLeavesNothing(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	s := start(t, &engine{ready: ok}, &options{selected: both, build: func(context.Context, *config.Profile) error { cancel(); return nil }})
	require.ErrorIs(t, s.Load(ctx), context.Canceled)
	_, err := s.Acquire()
	require.ErrorIs(t, err, service.ErrLoading)
	require.NoError(t, s.Close())
}
