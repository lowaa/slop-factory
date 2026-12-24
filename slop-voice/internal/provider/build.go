package provider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"sync"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/devices"
	"github.com/lowaa/slop-factory/slop-voice/internal/models"
)

// Builder makes sets.
type Builder struct {
	Registry Registry
	// Models and Cards serve the adapters that have a Load.
	Models *models.Store
	Cards  *devices.Finder
}

// Build builds the selected and offered profiles of c, but for those that before, which
// may be nil, has loaded already and that haven't changed. A provider that
// can't be built for a reason of its own (a model that isn't installed, say)
// is an entry with an Err, so that the others still work. Anything else
// fails the whole, with what was built closed again.
func (b *Builder) Build(ctx context.Context, c *config.Config, before *Set) (*Set, error) {
	s := &Set{selected: map[config.Kind]string{}, users: 1}
	for _, term := range c.Vocabulary {
		s.vocabulary = append(s.vocabulary, content.NewText(term))
	}
	for _, kind := range config.Kinds() {
		s.selected[kind] = c.SelectedName(kind)
		for _, p := range c.InUse(kind) {
			e, err := b.entry(ctx, c, p, before)
			if err != nil {
				return nil, errors.Join(err, s.Close())
			}
			s.entries = append(s.entries, e)
		}
	}
	return s, nil
}

func (b *Builder) entry(ctx context.Context, c *config.Config, p *config.Profile, before *Set) (*Entry, error) {
	a := b.Registry[p.Adapter]
	if a == nil {
		return nil, fmt.Errorf("provider: no adapter %q", p.Adapter)
	}
	e := &engine{}
	if err := b.find(c, p, a, e); err != nil {
		return &Entry{Profile: p, Err: Contain(p, err)}, nil
	}
	if old := before.unchanged(p, e); old != nil {
		e.free()
		old.engine.join()
		return &Entry{Profile: p, Provider: old.Provider, Kept: true, engine: old.engine}, nil
	}
	if err := b.load(ctx, p, a, e); err != nil {
		e.free()
		var wrong *mistake
		if ctx.Err() != nil || errors.As(err, &wrong) {
			return nil, err
		}
		return &Entry{Profile: p, Err: Contain(p, err)}, nil
	}
	e.users = 1
	return &Entry{Profile: p, Provider: e.provider, engine: e}, nil
}

// find works out what p needs from this machine, without loading it.
func (b *Builder) find(c *config.Config, p *config.Profile, a *Adapter, e *engine) error {
	if p.CredentialFile != "" {
		// An edited key is a change, though the config is the same.
		e.credential, _ = os.Stat(p.CredentialFile) // the adapter reports a missing one
	}
	if a.Load == nil {
		return nil
	}
	card, err := b.Cards.Find(p.Device)
	if err != nil {
		return NewError(p, ReasonDeviceUnavailable)
	}
	if card != nil {
		e.card = card.Address
	}
	e.files, err = b.Models.Open(c.Catalogue().Models[p.Model])
	if errors.Is(err, models.ErrNotInstalled) {
		return NewError(p, ReasonModelNotInstalled)
	}
	return err
}

// mistake is a bug in an adapter, not something a user can put right.
type mistake struct{ what string }

func (m *mistake) Error() string { return "provider: " + m.what }

func (b *Builder) load(ctx context.Context, p *config.Profile, a *Adapter, e *engine) error {
	make := func() (Provider, error) { return a.New(ctx, p) }
	if a.Load != nil {
		if err := e.files.Verify(ctx); err != nil {
			if errors.Is(err, models.ErrDamaged) {
				err = NewError(p, ReasonModelDamaged)
			}
			return err
		}
		make = func() (Provider, error) { return a.Load(ctx, &Local{Profile: p, Dir: e.files.Dir, Card: e.card}) }
	}
	made, err := guarded(p, make)
	if ctx.Err() != nil {
		err = errors.Join(ctx.Err(), Contain(p, err))
	} else if err == nil {
		err = fits(p, a, made, e.card)
	}
	if err != nil {
		if made != nil {
			err = errors.Join(err, Contain(p, made.Close()))
		}
		return err
	}
	e.provider = made
	return nil
}

// guarded is make, with a panic as a failure like any other: a reload that
// goes wrong mustn't end the service.
func guarded(p *config.Profile, make func() (Provider, error)) (made Provider, err error) {
	defer func() {
		if recover() != nil {
			made, err = nil, NewError(p, ReasonInternal)
		}
	}()
	return make()
}

func fits(p *config.Profile, a *Adapter, made Provider, card string) error {
	if !does(p.Kind, made) {
		return &mistake{fmt.Sprintf("adapter %s doesn't do %s", p.Adapter, p.Kind)}
	}
	if a.Load == nil {
		return nil
	}
	placed, ok := made.(Placed)
	if !ok {
		return &mistake{fmt.Sprintf("adapter %s doesn't say where it runs", p.Adapter)}
	}
	if placed.Card() != card {
		return NewError(p, ReasonDeviceUnavailable)
	}
	return nil
}

// engine is a loaded provider, shared by the sets that have it, and what
// decides whether the next one can have it too.
type engine struct {
	provider   Provider
	files      *models.Handle // nil unless the model is installed here
	card       string
	credential os.FileInfo

	mu    sync.Mutex
	users int
}

// unchanged is s's entry for p, if loading p again would come to the same.
func (s *Set) unchanged(p *config.Profile, now *engine) *Entry {
	if s == nil {
		return nil
	}
	old, err := s.Entry(p.Kind, p.Name)
	if err != nil || old.Err != nil || !reflect.DeepEqual(old.Profile, p) || !old.engine.same(now) {
		return nil
	}
	return old
}

func (e *engine) same(now *engine) bool {
	if e.card != now.card || (e.files == nil) != (now.files == nil) || (e.credential == nil) != (now.credential == nil) {
		return false
	}
	if e.files != nil && e.files.Version != now.files.Version {
		return false
	}
	a, b := e.credential, now.credential
	return a == nil || (os.SameFile(a, b) && a.ModTime().Equal(b.ModTime()) && a.Size() == b.Size() && a.Mode() == b.Mode())
}

func (e *engine) join() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.users++
}

func (e *engine) leave(p *config.Profile) error {
	e.mu.Lock()
	e.users--
	last := e.users == 0
	e.mu.Unlock()
	if !last {
		return nil
	}
	defer e.free()
	return Contain(p, e.provider.Close())
}

// free gives up the model's files.
func (e *engine) free() {
	if e.files != nil {
		e.files.Close()
	}
}
