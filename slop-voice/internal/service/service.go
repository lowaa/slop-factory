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
	Config   *config.Config
	Registry provider.Registry
	Logger   *slog.Logger
	Clock    clock.Clock
}

// Service is Slop Voice's providers. Load builds them; Close frees them.
type Service struct {
	cfg      *config.Config
	registry provider.Registry
	log      *slog.Logger
	clock    clock.Clock

	mu  sync.Mutex
	set *provider.Set

	probing  sync.Mutex // held while probing, so callers share one probe
	last     *Readiness
	probedAt time.Time
}

// New is a service that has loaded nothing yet.
func New(o *Options) *Service {
	return &Service{cfg: o.Config, registry: o.Registry, log: o.Logger, clock: clock.Or(o.Clock)}
}

// Load builds the selected providers, which can take as long as loading
// their models does. Call it once.
func (s *Service) Load(ctx context.Context) error {
	set, err := provider.Build(ctx, s.cfg, s.registry)
	if err != nil {
		return err
	}
	for _, kind := range config.Kinds() {
		e, err := set.Entry(kind, "")
		if err != nil {
			continue // not selected
		}
		if e.Err != nil {
			s.log.Error("provider can't be used", "kind", kind, "profile", e.Profile.Name, "reason", provider.ReasonOf(e.Err))
			continue
		}
		to := e.Profile.Destination()
		s.log.Info("provider loaded", "kind", kind, "profile", e.Profile.Name, "off_host", to.OffHost, "host", to.Host)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.set = set
	return nil
}

// Set is the current providers. A caller takes it once for each utterance
// or reply and keeps to it.
func (s *Service) Set() (*provider.Set, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.set == nil {
		return nil, ErrLoading
	}
	return s.set, nil
}

// Close frees the providers. Every session is closed by then, and Load
// has returned.
func (s *Service) Close() error {
	s.probing.Lock() // a probe in progress uses them
	defer s.probing.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.set == nil {
		return nil
	}
	set := s.set
	s.set = nil
	return set.Close()
}

// Readiness checks the selected providers, or answers from a check of the
// last few seconds.
func (s *Service) Readiness(ctx context.Context) *Readiness {
	s.probing.Lock()
	defer s.probing.Unlock()
	set, err := s.Set()
	if err != nil {
		return s.report(func(config.Kind) *Component { return &Component{State: Loading} })
	}
	if s.last != nil && clock.Since(s.clock, s.probedAt) < fresh {
		return s.last
	}
	// The answer is shared, so one caller hanging up doesn't spoil it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), probeTimeout)
	defer cancel()
	s.last = s.report(func(kind config.Kind) *Component { return probe(ctx, set, kind) })
	s.probedAt = s.clock.Now()
	return s.last
}

// report asks about each selected kind at once. Some kinds can be left out:
// without detection a person marks their own turns, and without a summariser
// only what must be heard is said of a reply.
func (s *Service) report(ask func(config.Kind) *Component) *Readiness {
	kinds := config.Kinds()
	answers := make([]*Component, len(kinds))
	var asking sync.WaitGroup
	for i, kind := range kinds {
		if s.cfg.SelectedName(kind) == "" {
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

func probe(ctx context.Context, set *provider.Set, kind config.Kind) (c *Component) {
	defer func() {
		// The panic's value isn't known to be free of content.
		if recover() != nil {
			c = &Component{State: Failed, Reason: provider.ReasonInternal}
		}
	}()
	e, err := set.Entry(kind, "")
	if err == nil {
		err = e.Err
	}
	if err == nil {
		err = provider.Contain(e.Profile, e.Provider.Ready(ctx))
	}
	if err != nil {
		return &Component{State: Failed, Reason: provider.ReasonOf(err)}
	}
	return &Component{State: Ready}
}
