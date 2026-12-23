package provider

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
)

// ErrNoProfile means a set has no profile of that name, or that nothing is
// selected. It is never answered with another profile.
var ErrNoProfile = errors.New("provider: no such profile")

// Adapter builds the providers of one adapter type.
type Adapter struct {
	Info config.AdapterInfo
	// New builds p's provider, of the interface p.Kind stands for, and
	// loads its model. A failure the user can fix is an *Error.
	New func(ctx context.Context, p *config.Profile) (Provider, error)
}

// Registry is the adapters by the name a profile gives.
type Registry map[string]*Adapter

// Infos is what config needs to validate profiles.
func (r Registry) Infos() map[string]*config.AdapterInfo {
	infos := make(map[string]*config.AdapterInfo, len(r))
	for name, a := range r {
		infos[name] = &a.Info
	}
	return infos
}

// Entry is one profile of a set.
type Entry struct {
	Profile *config.Profile
	// Provider is nil when it couldn't be built, for the reason in Err.
	Provider Provider
	Err      error
}

// Set is the providers built from one configuration. It never changes:
// each utterance and each reply keeps the set it began with, so a new
// configuration is a new set.
type Set struct {
	entries  []*Entry
	selected map[config.Kind]string
}

// Build builds the selected profiles of c. A provider that can't be built
// for a reason of its own (a model that isn't installed, say) is an entry
// with an Err, so that the others still work. Anything else fails the
// whole, with what was built closed again.
func Build(ctx context.Context, c *config.Config, r Registry) (*Set, error) {
	s := &Set{selected: map[config.Kind]string{}}
	for _, kind := range config.Kinds() {
		p := c.SelectedProfile(kind)
		if p == nil {
			continue
		}
		s.selected[kind] = p.Name
		e, err := build(ctx, p, r)
		if err != nil {
			return nil, errors.Join(err, s.Close())
		}
		s.entries = append(s.entries, e)
	}
	return s, nil
}

func build(ctx context.Context, p *config.Profile, r Registry) (*Entry, error) {
	a := r[p.Adapter]
	if a == nil {
		return nil, fmt.Errorf("provider: no adapter %q", p.Adapter)
	}
	made, err := a.New(ctx, p)
	if ctx.Err() != nil {
		if err == nil {
			err = made.Close()
		}
		return nil, errors.Join(ctx.Err(), Contain(p, err))
	}
	if err != nil {
		return &Entry{Profile: p, Err: Contain(p, err)}, nil
	}
	if !does(p.Kind, made) {
		return nil, errors.Join(fmt.Errorf("provider: adapter %s doesn't do %s", p.Adapter, p.Kind), made.Close())
	}
	return &Entry{Profile: p, Provider: made}, nil
}

func does(kind config.Kind, p Provider) bool {
	ok := false
	switch kind {
	case config.Transcription:
		_, ok = p.(Transcriber)
	case config.Synthesis:
		_, ok = p.(Synthesiser)
	case config.SpeechDetection:
		_, ok = p.(SpeechDetector)
	case config.TurnDetection:
		_, ok = p.(TurnDetector)
	case config.Summary:
		_, ok = p.(Summariser)
	}
	return ok
}

// Close closes every provider. Nothing may still be using the set.
func (s *Set) Close() error {
	var errs []error
	for _, e := range slices.Backward(s.entries) {
		if e.Provider != nil {
			errs = append(errs, Contain(e.Profile, e.Provider.Close()))
		}
	}
	return errors.Join(errs...)
}

// Entry is kind's profile called name, or the selected one for "".
func (s *Set) Entry(kind config.Kind, name string) (*Entry, error) {
	if name == "" {
		name = s.selected[kind]
	}
	for _, e := range s.entries {
		if e.Profile.Kind == kind && e.Profile.Name == name {
			return e, nil
		}
	}
	return nil, fmt.Errorf("%w for %s", ErrNoProfile, kind)
}

// Transcriber is the transcription profile called name, or the selected
// one for "".
func (s *Set) Transcriber(name string) (Transcriber, *config.Profile, error) {
	return find[Transcriber](s, config.Transcription, name)
}

// Synthesiser is Transcriber for synthesis.
func (s *Set) Synthesiser(name string) (Synthesiser, *config.Profile, error) {
	return find[Synthesiser](s, config.Synthesis, name)
}

// SpeechDetector is Transcriber for speech detection.
func (s *Set) SpeechDetector(name string) (SpeechDetector, *config.Profile, error) {
	return find[SpeechDetector](s, config.SpeechDetection, name)
}

// TurnDetector is Transcriber for turn detection.
func (s *Set) TurnDetector(name string) (TurnDetector, *config.Profile, error) {
	return find[TurnDetector](s, config.TurnDetection, name)
}

// Summariser is Transcriber for summaries.
func (s *Set) Summariser(name string) (Summariser, *config.Profile, error) {
	return find[Summariser](s, config.Summary, name)
}

func find[P Provider](s *Set, kind config.Kind, name string) (P, *config.Profile, error) {
	var none P
	e, err := s.Entry(kind, name)
	if err != nil {
		return none, nil, err
	}
	if e.Err != nil {
		return none, e.Profile, e.Err
	}
	p, ok := e.Provider.(P)
	if !ok {
		return none, e.Profile, NewError(e.Profile, ReasonInternal)
	}
	return p, e.Profile, nil
}
