// Package models installs the models that Slop Voice runs itself, and
// proves that their files are the right ones. Nothing here is told which
// model is in use, and nothing here handles audio or text.
package models

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
)

var (
	ErrNotInstalled = errors.New("not installed")
	// ErrDamaged means a file isn't what was installed.
	ErrDamaged = errors.New("damaged")
	// ErrInUse means a running service has the model loaded.
	ErrInUse = errors.New("in use by the running service")
	// ErrBusy means another command is changing the model.
	ErrBusy = errors.New("another command is installing or removing it")
)

// DownloadError is a file that couldn't be fetched and kept.
type DownloadError struct {
	File string
	Err  error
}

func (e *DownloadError) Error() string { return e.File + ": " + e.Err.Error() }
func (e *DownloadError) Unwrap() error { return e.Err }

// Options configures New.
type Options struct {
	Dir   string
	Clock clock.Clock
	// Stall is the longest a download may go without receiving anything.
	Stall time.Duration
}

// Store is the installed models:
//
//	<dir>/<model>/<version>/   its files and a manifest
//	<dir>/<model>/.*           locks, and what is being installed or removed
//
// A version's directory appears complete or not at all.
type Store struct {
	dir   string
	clock clock.Clock
	stall time.Duration
	http  *http.Client
}

// New is the store at o.Dir, which needn't exist yet.
func New(o *Options) *Store {
	s := &Store{dir: o.Dir, clock: clock.Or(o.Clock), stall: o.Stall, http: downloader()}
	if s.stall == 0 {
		s.stall = time.Minute
	}
	return s
}

// manifest is what was installed, for checking it once the catalogue has
// moved on to a newer version.
type manifest struct {
	Files       []*config.File `json:"files"`
	InstalledAt time.Time      `json:"installed_at"`

	version string
}

func (s *Store) path(name string, elem ...string) string {
	return filepath.Join(append([]string{s.dir, name}, elem...)...)
}

// versions are name's installed ones, the newest first.
func (s *Store) versions(name string) ([]*manifest, error) {
	entries, err := os.ReadDir(s.path(name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var found []*manifest
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		found = append(found, s.manifest(name, e.Name()))
	}
	slices.SortFunc(found, func(a, b *manifest) int { return b.InstalledAt.Compare(a.InstalledAt) })
	return found, nil
}

// manifest is version's own, or a blank one if it can't be read: that is
// still a version, which shows as damaged and can be removed.
func (s *Store) manifest(name, version string) *manifest {
	m := &manifest{}
	raw, err := os.ReadFile(s.path(name, version, config.ManifestName))
	if err != nil || json.Unmarshal(raw, m) != nil || slices.Contains(m.Files, nil) {
		m = &manifest{}
	}
	m.version = version
	return m
}

// pick is the version of m to use: the catalogue's, or until that has been
// installed, the newest there is.
func (s *Store) pick(m *config.Model) (*manifest, error) {
	found, err := s.versions(m.Name)
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, ErrNotInstalled
	}
	for _, v := range found {
		if v.version == m.Version() {
			return v, nil
		}
	}
	return found[0], nil
}

// Status is whether a model is installed, and as what.
type Status struct {
	Installed bool
	Version   string
	// Outdated means the catalogue has another version.
	Outdated bool
}

// Status looks without checking the files' contents.
func (s *Store) Status(m *config.Model) (*Status, error) {
	v, err := s.pick(m)
	if errors.Is(err, ErrNotInstalled) {
		return &Status{}, nil
	}
	if err != nil {
		return nil, err
	}
	return &Status{Installed: true, Version: v.version, Outdated: v.version != m.Version()}, nil
}

// Installed is the names of every installed model, in the catalogue or not.
func (s *Store) Installed() ([]string, error) {
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !config.ValidName(e.Name()) {
			continue
		}
		found, err := s.versions(e.Name())
		if err != nil {
			return nil, err
		}
		if len(found) > 0 {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// Handle is an installed model that can't be removed until it is closed.
type Handle struct {
	// Dir holds the model's files, and Version identifies them. A repair
	// swaps damaged files for the right ones under the same names.
	Dir, Version string

	files []*config.File
	lock  *lock
}

// Open is m as installed. It doesn't check the files: Verify does.
func (s *Store) Open(m *config.Model) (*Handle, error) {
	v, err := s.pick(m)
	if err != nil {
		return nil, err
	}
	held, err := acquire(s.path(m.Name, lockOf(v.version)), false, ErrNotInstalled) // being removed
	if err != nil {
		return nil, err
	}
	dir := s.path(m.Name, v.version)
	if _, err := os.Stat(dir); err != nil {
		held.release()
		if errors.Is(err, os.ErrNotExist) { // removed since
			err = ErrNotInstalled
		}
		return nil, err
	}
	return &Handle{Dir: dir, Version: v.version, files: v.Files, lock: held}, nil
}

// temporary starts the names of what is being installed or removed.
const temporary = ".tmp-"

func lockOf(version string) string { return "." + version + ".lock" }

// Close lets the model be removed.
func (h *Handle) Close() { h.lock.release() }

// Verify reads every file and compares it with what was installed.
func (h *Handle) Verify(ctx context.Context) error {
	if (&config.Model{Files: h.files}).Version() != h.Version {
		return fmt.Errorf("%w: %s", ErrDamaged, config.ManifestName)
	}
	for _, f := range h.files {
		if err := verify(ctx, filepath.Join(h.Dir, f.Name), f); err != nil {
			return err
		}
	}
	return nil
}

func verify(ctx context.Context, path string, want *config.File) error {
	f, err := os.Open(path) // #nosec G304 -- a checked name in the model's directory
	if err != nil {
		return fmt.Errorf("%w: %s can't be read", ErrDamaged, want.Name)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != want.Size {
		return fmt.Errorf("%w: %s isn't %d bytes", ErrDamaged, want.Name, want.Size)
	}
	h := sha256.New()
	if _, err := io.Copy(h, &interruptible{ctx: ctx, r: f}); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != want.SHA256 {
		return fmt.Errorf("%w: %s doesn't match its checksum", ErrDamaged, want.Name)
	}
	return nil
}

// interruptible stops a long read of a file when ctx ends.
type interruptible struct {
	ctx context.Context
	r   io.Reader
}

func (i *interruptible) Read(p []byte) (int, error) {
	if err := i.ctx.Err(); err != nil {
		return 0, err
	}
	return i.r.Read(p)
}

// change lets one command at a time change the model name, and clears up
// after one that was killed.
func (s *Store) change(name string, fn func() error) error {
	if err := os.MkdirAll(s.path(name), 0o700); err != nil {
		return err
	}
	held, err := acquire(s.path(name, ".change.lock"), true, ErrBusy)
	if err != nil {
		return err
	}
	defer held.release()
	left, err := os.ReadDir(s.path(name))
	for _, e := range left {
		if strings.HasPrefix(e.Name(), temporary) {
			err = errors.Join(err, os.RemoveAll(s.path(name, e.Name())))
		}
	}
	if err != nil {
		return err
	}
	return fn()
}

// Install downloads the catalogue's version of m, and reports whether it had
// to. A damaged one is replaced, even while a service uses it: the service
// keeps the files it has open.
func (s *Store) Install(ctx context.Context, m *config.Model, progress Progress) (installed bool, err error) {
	err = s.change(m.Name, func() error {
		if intact, err := s.intact(ctx, m); err != nil || intact {
			return err
		}
		installed = true
		return s.install(ctx, m, progress)
	})
	return installed && err == nil, err
}

func (s *Store) intact(ctx context.Context, m *config.Model) (bool, error) {
	h, err := s.Open(m)
	if errors.Is(err, ErrNotInstalled) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer h.Close()
	if h.Version != m.Version() {
		return false, nil
	}
	err = h.Verify(ctx)
	if errors.Is(err, ErrDamaged) {
		return false, nil
	}
	return err == nil, err
}

func (s *Store) install(ctx context.Context, m *config.Model, progress Progress) error {
	dir, err := os.MkdirTemp(s.path(m.Name), temporary)
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	made := &manifest{InstalledAt: s.clock.Now().UTC()}
	for _, f := range m.Files {
		if err := s.download(ctx, f, filepath.Join(dir, f.Name), progress); err != nil {
			return &DownloadError{File: f.Name, Err: err}
		}
		made.Files = append(made.Files, f)
	}
	err = save(filepath.Join(dir, config.ManifestName), func(f *os.File) error { return json.NewEncoder(f).Encode(made) })
	if err == nil {
		err = s.place(m, dir)
	}
	return errors.Join(err, syncDir(s.path(m.Name)))
}

// place makes dir the version of m, instead of a damaged one if there is
// one. That is deleted only afterwards: a service may be using it.
func (s *Store) place(m *config.Model, dir string) error {
	at, aside := s.path(m.Name, m.Version()), s.path(m.Name, temporary+"old-"+m.Version())
	damaged := os.Rename(at, aside)
	if damaged != nil && !errors.Is(damaged, os.ErrNotExist) {
		return damaged
	}
	if err := os.Rename(dir, at); err != nil {
		if damaged == nil {
			err = errors.Join(err, os.Rename(aside, at))
		}
		return err
	}
	return os.RemoveAll(aside)
}

// save writes a new file through to the disk, so that a version is never
// put in place ahead of its contents.
func save(path string, write func(*os.File) error) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- a checked name in a directory just made
	if err != nil {
		return err
	}
	err = write(f)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func syncDir(path string) error {
	d, err := os.Open(path) // #nosec G304 -- under the models' directory, by a checked name
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

// discard takes a version away in one step, then deletes it.
func (s *Store) discard(name, version string) error {
	at := s.path(name, temporary+"old-"+version)
	if err := os.Rename(s.path(name, version), at); err != nil {
		return err
	}
	return os.RemoveAll(at)
}

// Remove deletes every version of the model name, or none if one is in use.
func (s *Store) Remove(name string) error {
	if !config.ValidName(name) {
		return ErrNotInstalled
	}
	if found, err := s.versions(name); err != nil || len(found) == 0 {
		return errors.Join(err, ErrNotInstalled)
	}
	return s.change(name, func() error {
		found, err := s.versions(name)
		if err != nil {
			return err
		}
		for _, v := range found {
			held, err := acquire(s.path(name, lockOf(v.version)), true, ErrInUse)
			if err != nil {
				return err
			}
			defer held.release() // held until all are gone
		}
		for _, v := range found {
			if err := s.discard(name, v.version); err != nil {
				return err
			}
		}
		return nil
	})
}

// Prune deletes the versions of m that its current one has replaced, but for
// one still in use.
func (s *Store) Prune(m *config.Model) error {
	return s.change(m.Name, func() error {
		found, err := s.versions(m.Name)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(found, func(v *manifest) bool { return v.version == m.Version() }) {
			return nil
		}
		for _, v := range found {
			if v.version == m.Version() {
				continue
			}
			held, err := acquire(s.path(m.Name, lockOf(v.version)), true, ErrInUse)
			if errors.Is(err, ErrInUse) {
				continue
			}
			if err != nil {
				return err
			}
			err = s.discard(m.Name, v.version)
			held.release()
			if err != nil {
				return err
			}
		}
		return nil
	})
}
