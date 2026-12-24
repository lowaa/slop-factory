// Package manage is what the administrator can do to Slop Voice, whether from
// the command line or through the API. Its results and errors are for a
// caller to word: only the command line may tell someone to run a command.
package manage

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/models"
)

var (
	// ErrUnknownModel means neither the catalogue nor the config has the model.
	ErrUnknownModel = errors.New("no such model")
	// ErrNothingToUpdate means a model was to be updated before it was installed.
	ErrNothingToUpdate = fmt.Errorf("%w", models.ErrNotInstalled)
)

// ExternalError is a model that a server behind an endpoint looks after.
type ExternalError struct{ Host string }

func (e *ExternalError) Error() string {
	return fmt.Sprintf("belongs to the server at %s, which looks after its own models", e.Host)
}

// ProfileRef names a profile of the configuration.
type ProfileRef struct {
	Kind config.Kind
	Name string
}

func (r *ProfileRef) String() string { return string(r.Kind) + "." + r.Name }

// Join is refs in one line.
func Join(refs []*ProfileRef) string { return strings.Join(Strings(refs), ", ") }

// Strings is refs, each as <kind>.<name>.
func Strings(refs []*ProfileRef) []string {
	all := make([]string, len(refs))
	for i, r := range refs {
		all[i] = r.String()
	}
	return all
}

// SelectedError is a model that the configuration selects or offers.
type SelectedError struct {
	By []*ProfileRef
}

func (e *SelectedError) Error() string {
	return fmt.Sprintf("used by %s: take that out of selected and offered first", Join(e.By))
}

// LeftoverError means that a version which has been replaced couldn't be
// deleted. The rest worked, as the Outcome's Result says.
type LeftoverError struct{ Err error }

func (e *LeftoverError) Error() string {
	return "its older version is still there: " + e.Err.Error()
}

func (e *LeftoverError) Unwrap() error { return e.Err }

// Result is what was done about a model, or found out about it.
type Result string

const (
	Installed Result = "installed"
	// Already means that it was installed, with its files intact.
	Already  Result = "already_installed"
	Updated  Result = "updated"
	UpToDate Result = "up_to_date"
	// Uncatalogued means that nothing newer can be known of.
	Uncatalogued Result = "uncatalogued"
	Intact       Result = "intact"
	Removed      Result = "removed"
	// Failed comes with the Outcome's Err. A LeftoverError isn't a failure.
	Failed Result = "failed"
)

// Outcome is what came of one model.
type Outcome struct {
	Model  string
	Result Result
	Err    error
}

// Request is the models that something is to be done about.
type Request struct {
	// Names are models or presets. Where that makes sense, none is every
	// installed model.
	Names []string
	// Progress, if set, is asked for what hears of a model's download.
	Progress func(*config.Model) models.Progress
	// Done, if set, hears each outcome as it comes.
	Done func(*Outcome)
}

// Report is what came of a Request.
type Report struct {
	// Config is the one it went by.
	Config *config.Config
	// Names are the models, with each preset replaced by its own.
	Names []string
	// Outcomes are in the same order. There are fewer if it was stopped.
	Outcomes []*Outcome
}

// Failed is how many of the models it failed for.
func (r *Report) Failed() (n int) {
	for _, o := range r.Outcomes {
		if o.Err != nil {
			n++
		}
	}
	return n
}

// Options configures New.
type Options struct {
	// Settings reads the configuration as it is now, which needn't be what
	// the service runs with.
	Settings func() (*config.Config, error)
	Store    *models.Store
}

// Models looks after the models that Slop Voice runs itself. It works on
// their files, whether or not the service runs.
type Models struct {
	settings func() (*config.Config, error)
	store    *models.Store
}

// NewModels is ready to use.
func NewModels(o *Options) *Models { return &Models{settings: o.Settings, store: o.Store} }

// each does one thing to each model. One's trouble doesn't keep the others
// from their turn, but the end of ctx does.
func (m *Models) each(ctx context.Context, cfg *config.Config, r *Request, names []string, do func(name string) (Result, error)) *Report {
	report := &Report{Config: cfg, Names: names}
	for _, name := range names {
		done, err := do(name)
		var leftover *LeftoverError
		if err != nil && !errors.As(err, &leftover) {
			done = Failed
		}
		o := &Outcome{Model: name, Result: done, Err: err}
		report.Outcomes = append(report.Outcomes, o)
		if r.Done != nil {
			r.Done(o)
		}
		if ctx.Err() != nil {
			break
		}
	}
	return report
}

// Install downloads models without using them.
func (m *Models) Install(ctx context.Context, r *Request) (*Report, error) {
	cfg, err := m.settings()
	if err != nil {
		return nil, err
	}
	return m.each(ctx, cfg, r, expand(cfg.Catalogue(), r.Names), func(name string) (Result, error) {
		model, err := find(cfg, name)
		if err != nil {
			return "", err
		}
		return m.fetch(ctx, r, model, Installed)
	}), nil
}

func (m *Models) fetch(ctx context.Context, r *Request, model *config.Model, done Result) (Result, error) {
	var progress models.Progress
	if r.Progress != nil {
		progress = r.Progress(model)
	}
	fresh, err := m.store.Install(ctx, model, progress)
	if err != nil {
		return "", err
	}
	if !fresh {
		done = Already
	}
	return done, m.prune(model)
}

func (m *Models) prune(model *config.Model) error {
	if err := m.store.Prune(model); err != nil {
		return &LeftoverError{Err: err}
	}
	return nil
}

// Verify checks models' files against their checksums.
func (m *Models) Verify(ctx context.Context, r *Request) (*Report, error) {
	cfg, names, err := m.named(r)
	if err != nil {
		return nil, err
	}
	return m.each(ctx, cfg, r, names, func(name string) (Result, error) {
		model := cfg.Catalogue().Models[name]
		if model == nil {
			model = &config.Model{Name: name} // installed, and no longer in the catalogue
		}
		return Intact, m.check(ctx, cfg, model)
	}), nil
}

func (m *Models) check(ctx context.Context, cfg *config.Config, model *config.Model) error {
	h, err := m.store.Open(model)
	if err != nil {
		return unlessUnknown(cfg, model.Name, err)
	}
	defer h.Close()
	return h.Verify(ctx)
}

// unlessUnknown is err, or for a model that isn't installed, why it can't be.
func unlessUnknown(cfg *config.Config, name string, err error) error {
	if errors.Is(err, models.ErrNotInstalled) {
		if _, unknown := find(cfg, name); unknown != nil {
			return unknown
		}
	}
	return err
}

// Update installs the catalogue's version of models that have another.
func (m *Models) Update(ctx context.Context, r *Request) (*Report, error) {
	cfg, names, err := m.named(r)
	if err != nil {
		return nil, err
	}
	return m.each(ctx, cfg, r, names, func(name string) (Result, error) {
		model, err := find(cfg, name)
		if err != nil {
			if len(r.Names) == 0 {
				return Uncatalogued, nil
			}
			return "", err
		}
		status, err := m.store.Status(model)
		switch {
		case err != nil:
			return "", err
		case !status.Installed:
			return "", ErrNothingToUpdate
		case !status.Outdated:
			return UpToDate, m.prune(model)
		}
		return m.fetch(ctx, r, model, Updated)
	}), nil
}

// Remove deletes models that the config doesn't use and no service does.
func (m *Models) Remove(ctx context.Context, r *Request) (*Report, error) {
	cfg, err := m.settings()
	if err != nil {
		return nil, err // whether one is selected can't be told
	}
	return m.each(ctx, cfg, r, expand(cfg.Catalogue(), r.Names), func(name string) (Result, error) {
		if by := Users(cfg, name, true); len(by) > 0 {
			return "", &SelectedError{By: by}
		}
		return Removed, unlessUnknown(cfg, name, m.store.Remove(name))
	}), nil
}

// named is r's models, or every installed one if it names none.
func (m *Models) named(r *Request) (*config.Config, []string, error) {
	cfg, err := m.settings()
	if err != nil {
		return nil, nil, err
	}
	if len(r.Names) > 0 {
		return cfg, expand(cfg.Catalogue(), r.Names), nil
	}
	names, err := m.store.Installed()
	return cfg, names, err
}

// expand is names with each preset replaced by its models.
func expand(cat *config.Catalogue, names []string) []string {
	var all []string
	for _, name := range names {
		add := []string{name}
		if p := cat.Presets[name]; p != nil && cat.Models[name] == nil {
			add = p.Models
		}
		for _, n := range add {
			if !slices.Contains(all, n) {
				all = append(all, n)
			}
		}
	}
	return all
}

// find is the model called name, or why there is none.
func find(cfg *config.Config, name string) (*config.Model, error) {
	if model := cfg.Catalogue().Models[name]; model != nil {
		return model, nil
	}
	for _, kind := range config.Kinds() {
		for _, p := range cfg.Profiles(kind) {
			if p.Model == name && p.Endpoint.Host() != "" {
				return nil, &ExternalError{Host: p.Endpoint.Host()}
			}
		}
	}
	return nil, ErrUnknownModel
}

// Users are the profiles that have model: only those in use, or all.
func Users(cfg *config.Config, model string, inUse bool) []*ProfileRef {
	var found []*ProfileRef
	for _, kind := range config.Kinds() {
		for _, name := range slices.Sorted(maps.Keys(cfg.Profiles(kind))) {
			p := cfg.Profiles(kind)[name]
			if p.Model == model && p.Endpoint.Host() == "" && (!inUse || slices.Contains(cfg.InUse(kind), p)) {
				found = append(found, &ProfileRef{Kind: kind, Name: name})
			}
		}
	}
	return found
}

// State is whether a model is installed.
type State string

const (
	StateNotInstalled State = "not_installed"
	StateInstalled    State = "installed"
	// StateOutdated means that the catalogue has another version.
	StateOutdated State = "outdated"
	// StateUncatalogued is installed, but no longer in the catalogue.
	StateUncatalogued State = "uncatalogued"
)

// Listed is a model that can be installed, or is.
type Listed struct {
	Name  string
	State State
	// Model is nil for one that is no longer in the catalogue.
	Model      *config.Model
	SelectedBy []*ProfileRef
}

// Listing is every model, and the presets to install some of them by.
type Listing struct {
	Models  []*Listed
	Presets map[string]*config.Preset
}

// List is what there is, by name, then what has left the catalogue.
func (m *Models) List() (*Listing, error) {
	cfg, err := m.settings()
	if err != nil {
		return nil, err
	}
	cat := cfg.Catalogue()
	l := &Listing{Presets: cat.Presets}
	for _, name := range slices.Sorted(maps.Keys(cat.Models)) {
		model := cat.Models[name]
		status, err := m.store.Status(model)
		if err != nil {
			return nil, err
		}
		state := StateNotInstalled
		switch {
		case status.Outdated:
			state = StateOutdated
		case status.Installed:
			state = StateInstalled
		}
		l.Models = append(l.Models, &Listed{Name: name, State: state, Model: model, SelectedBy: Users(cfg, name, true)})
	}
	installed, err := m.store.Installed()
	if err != nil {
		return nil, err
	}
	for _, name := range installed {
		if cat.Models[name] == nil {
			l.Models = append(l.Models, &Listed{Name: name, State: StateUncatalogued})
		}
	}
	return l, nil
}
