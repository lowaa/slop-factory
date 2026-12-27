package provider

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
)

// ErrNoProfile means that nothing is selected. It is never answered with
// another profile.
var ErrNoProfile = errors.New("provider: no such profile")

// ErrNotOffered means a conversation asked for a profile that this set hasn't.
var ErrNotOffered = errors.New("provider: that profile isn't on offer")

// ErrConsent means that a profile sends data to another machine, and the user
// hasn't agreed to that one.
var ErrConsent = errors.New("provider: the user hasn't agreed to where this profile sends data")

// ErrRetired means a set has been replaced and its providers are closed.
var ErrRetired = errors.New("provider: this configuration has been replaced")

// Adapter builds the providers of one adapter type. It has New or Load.
//
// Either builds p's provider, of the interface p.Kind stands for, and loads
// its model. A failure the user can fix is an *Error. ctx covers the
// building alone: a reload's is over once it is answered, so nothing that
// the provider keeps, a child process say, may depend on it.
type Adapter struct {
	Info config.AdapterInfo
	New  func(ctx context.Context, p *config.Profile) (Provider, error)
	// Load is for an engine whose models are in the catalogue. What it
	// makes is a Placed. A failure must come back as an error: an engine
	// that can take the process down with it belongs in a child process.
	Load func(ctx context.Context, l *Local) (Provider, error)
}

// Local is a model to load, its files already checked.
type Local struct {
	Profile *config.Profile
	// Dir holds the model's files, and stays until the provider is closed.
	Dir string
	// Card is the PCI address of the graphics card to use, or "" for the
	// CPU. Using anything else instead is a failure.
	Card string
}

// Placed is a provider that knows where its engine really runs.
type Placed interface {
	Provider
	// Card is as Local's, but as the engine reports it.
	Card() string
}

// Timed is a Synthesiser that may tell when each word is said, by its engine.
type Timed interface {
	// TimesWords reports whether it calls a Speech's Place.
	TimesWords() bool
}

// Registry is the adapters by the name a profile gives.
type Registry map[string]*Adapter

// Infos is what config needs to validate profiles.
func (r Registry) Infos() map[string]*config.AdapterInfo {
	infos := make(map[string]*config.AdapterInfo, len(r))
	for name, a := range r {
		info := a.Info
		info.Managed = a.Load != nil
		infos[name] = &info
	}
	return infos
}

// Entry is one profile of a set.
type Entry struct {
	Profile *config.Profile
	// Provider is nil when it couldn't be built, for the reason in Err.
	Provider Provider
	Err      error
	// Kept means it was taken over from the set before, still loaded.
	Kept bool

	engine *engine
}

// Set is the providers built from one configuration. It never changes:
// each utterance and each reply keeps the set it began with, so a new
// configuration is a new set. The two share the providers that stay the
// same, and each provider is closed once no set has it.
type Set struct {
	entries    []*Entry
	selected   map[config.Kind]string
	vocabulary []content.Text

	mu     sync.Mutex
	users  int // the owner, and everyone who acquired it
	closed bool
}

// Source is where an utterance or a reply gets its set: a service, whose
// set is replaced by a reload, or a set itself.
type Source interface {
	// Acquire is the current set, open until Release.
	Acquire() (*Set, error)
}

// Acquire implements Source: it keeps s open until Release.
func (s *Set) Acquire() (*Set, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.users == 0 {
		return nil, ErrRetired
	}
	s.users++
	return s, nil
}

// Release ends one Acquire. The last one out closes the providers.
func (s *Set) Release() { _ = s.leave() }

// Close is the owner's Release. It answers the providers' errors if nobody
// else is using them. Calling it again does nothing.
func (s *Set) Close() error {
	s.mu.Lock()
	again := s.closed
	s.closed = true
	s.mu.Unlock()
	if again {
		return nil
	}
	return s.leave()
}

func (s *Set) leave() error {
	s.mu.Lock()
	s.users--
	last := s.users == 0
	s.mu.Unlock()
	if !last {
		return nil
	}
	var errs []error
	for _, e := range slices.Backward(s.entries) {
		if e.engine != nil {
			errs = append(errs, e.engine.leave(e.Profile))
		}
	}
	return errors.Join(errs...)
}

// Vocabulary is the configuration's names and terms.
func (s *Set) Vocabulary() []content.Text { return s.vocabulary }

// Selected is the name of kind's selected profile, or "".
func (s *Set) Selected(kind config.Kind) string { return s.selected[kind] }

// Entries are the set's profiles.
func (s *Set) Entries() []*Entry { return s.entries }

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

// Entry is kind's profile called name, or the selected one for "".
func (s *Set) Entry(kind config.Kind, name string) (*Entry, error) {
	missing := ErrNotOffered
	if name == "" {
		name, missing = s.selected[kind], ErrNoProfile
	}
	for _, e := range s.entries {
		if e.Profile.Kind == kind && e.Profile.Name == name {
			return e, nil
		}
	}
	return nil, fmt.Errorf("%w for %s", missing, kind)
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

// Warm has the selected summariser's model loaded, so that the first reply
// needn't wait for it. A failure is left for that reply to report.
func (s *Set) Warm(ctx context.Context) {
	with, profile, err := s.Summariser("")
	if err != nil {
		return
	}
	if w, ok := with.(Warmer); ok {
		_ = Guard(profile, func() error { return w.Warm(ctx) })
	}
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
