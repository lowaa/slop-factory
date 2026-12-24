// Package service owns the providers of a running Slop Voice and says
// whether they are ready.
package service

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// ErrLoading means the providers are still being built.
var ErrLoading = errors.New("service: the providers are still loading")

const (
	// fresh is how long an answer about readiness is reused, so that many
	// open pages don't each make a request to the provider.
	fresh        = 5 * time.Second
	probeTimeout = 5 * time.Second
)

// State is how far a kind is from working.
type State string

const (
	// Unconfigured means no profile is selected.
	Unconfigured State = "unconfigured"
	Loading      State = "loading"
	Ready        State = "ready"
	Failed       State = "failed"
)

// Component is one kind's readiness. It names no endpoint, model or
// profile: whoever can reach the service may read it.
type Component struct {
	State  State           `json:"state"`
	Reason provider.Reason `json:"reason,omitempty"`
}

// Readiness is whether voice can be offered, and what stands in the way.
type Readiness struct {
	Ready      bool                       `json:"ready"`
	Components map[config.Kind]*Component `json:"components"`
}

// Options configures New.
type Options struct {
	Config  *config.Config
	Builder *provider.Builder
	Logger  *slog.Logger
	Clock   clock.Clock
	// Reread is the configuration as it is now, for Reload.
	Reread func() (*config.Config, error)
	// Applied, if set, hears of each configuration that Reload applies.
	Applied func(*config.Config)
}

// Service is Slop Voice's providers. Load builds them, Reload replaces them
// and Close frees them.
type Service struct {
	builder *provider.Builder
	log     *slog.Logger
	clock   clock.Clock
	reread  func() (*config.Config, error)
	applied func(*config.Config)

	changing sync.Mutex // held while loading, reloading or closing

	mu  sync.Mutex // for cfg and set, which change together
	cfg *config.Config
	set *provider.Set

	probing  sync.Mutex // held while probing, so callers share one probe
	last     *Readiness
	lastOf   *provider.Set
	probedAt time.Time
}

// New is a service that has loaded nothing yet.
func New(o *Options) *Service {
	return &Service{
		cfg: o.Config, builder: o.Builder, log: o.Logger, clock: clock.Or(o.Clock),
		reread: o.Reread, applied: o.Applied,
	}
}

// Load builds the selected providers, which can take as long as loading
// their models does. Call it once.
func (s *Service) Load(ctx context.Context) error {
	s.changing.Lock()
	defer s.changing.Unlock()
	set, err := s.builder.Build(ctx, s.cfg, nil)
	if err != nil {
		return err
	}
	s.logEntries(set)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.set = set
	return nil
}

func (s *Service) logEntries(set *provider.Set) {
	for _, e := range set.Entries() {
		at := []any{"kind", e.Profile.Kind, "profile", e.Profile.Name, "model", e.Profile.Model}
		switch {
		case e.Err != nil:
			s.log.Error("provider can't be used", append(at, "reason", provider.ReasonOf(e.Err))...)
		case e.Kept:
			s.log.Info("provider kept", at...)
		default:
			to := e.Profile.Destination()
			s.log.Info("provider loaded", append(at, "off_host", to.OffHost, "host", to.Host)...)
		}
	}
}

// Acquire implements provider.Source. An utterance or a reply takes the
// current providers this way as it begins, so a reload reaches the next one.
func (s *Service) Acquire() (*provider.Set, error) {
	_, set, err := s.current()
	return set, err
}

func (s *Service) current() (*config.Config, *provider.Set, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.set == nil {
		return s.cfg, nil, ErrLoading
	}
	set, err := s.set.Acquire()
	return s.cfg, set, err
}

// Config is what the service runs with now.
func (s *Service) Config() *config.Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

// Cards are the profiles in use whose model is on a graphics card, by the
// card's PCI address.
func (s *Service) Cards() map[string][]*config.Profile {
	_, set, err := s.current()
	if err != nil {
		return nil // nothing is loaded
	}
	defer set.Release()
	on := map[string][]*config.Profile{}
	for _, e := range set.Entries() {
		if at, ok := e.Provider.(provider.Placed); ok && at.Card() != "" {
			on[at.Card()] = append(on[at.Card()], e.Profile)
		}
	}
	return on
}

// Close frees the providers. Every session is closed by then. It waits for
// Load or Reload to return, so cancel theirs first.
func (s *Service) Close() error {
	s.changing.Lock()
	defer s.changing.Unlock()
	s.mu.Lock()
	set := s.set
	s.set = nil
	s.mu.Unlock()
	if set == nil {
		return nil
	}
	s.probing.Lock() // a probe in progress uses them
	defer s.probing.Unlock()
	return set.Close()
}

// Readiness checks the selected providers, or answers from a check of the
// last few seconds.
func (s *Service) Readiness(ctx context.Context) *Readiness {
	s.probing.Lock()
	defer s.probing.Unlock()
	cfg, set, err := s.current()
	if err != nil {
		return report(cfg, func(config.Kind) *Component { return &Component{State: Loading} })
	}
	defer set.Release()
	if s.lastOf == set && clock.Since(s.clock, s.probedAt) < fresh {
		return s.last
	}
	// The answer is shared, so one caller hanging up doesn't spoil it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), probeTimeout)
	defer cancel()
	s.last = report(cfg, func(kind config.Kind) *Component { return probe(ctx, set, kind) })
	s.lastOf, s.probedAt = set, s.clock.Now()
	return s.last
}

// report asks about each selected kind at once. Some kinds can be left out:
// without detection a person marks their own turns, and without a summariser
// only what must be heard is said of a reply.
func report(cfg *config.Config, ask func(config.Kind) *Component) *Readiness {
	kinds := config.Kinds()
	answers := make([]*Component, len(kinds))
	var asking sync.WaitGroup
	for i, kind := range kinds {
		if cfg.SelectedName(kind) == "" {
			answers[i] = &Component{State: Unconfigured}
			continue
		}
		asking.Go(func() { answers[i] = ask(kind) })
	}
	asking.Wait()
	r := &Readiness{Ready: true, Components: make(map[config.Kind]*Component, len(kinds))}
	for i, kind := range kinds {
		r.Components[kind] = answers[i]
		optional := kind != config.Transcription && kind != config.Synthesis
		if answers[i].State != Ready && (answers[i].State != Unconfigured || !optional) {
			r.Ready = false
		}
	}
	return r
}

func probe(ctx context.Context, set *provider.Set, kind config.Kind) *Component {
	e, err := set.Entry(kind, "")
	if err == nil {
		err = ready(ctx, e)
	}
	if err != nil {
		return &Component{State: Failed, Reason: provider.ReasonOf(err)}
	}
	return &Component{State: Ready}
}

// ready is why e can't work now, or nil.
func ready(ctx context.Context, e *provider.Entry) (err error) {
	defer func() {
		// The panic's value isn't known to be free of content.
		if recover() != nil {
			err = provider.NewError(e.Profile, provider.ReasonInternal)
		}
	}()
	if e.Err != nil {
		return e.Err
	}
	return provider.Contain(e.Profile, e.Provider.Ready(ctx))
}
