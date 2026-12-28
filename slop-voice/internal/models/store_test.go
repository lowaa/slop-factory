package models_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/models"
	"github.com/lowaa/slop-factory/slop-voice/internal/modeltest"
)

type fixture struct {
	dir    string
	clock  *clock.Fake
	store  *models.Store
	server *modeltest.Server
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{dir: filepath.Join(t.TempDir(), "models"), clock: clock.NewFake(time.Unix(1000, 0)), server: modeltest.NewServer(t)}
	f.store = models.New(&models.Options{Dir: f.dir, Clock: f.clock})
	return f
}

// left is what is in the model's directory, but for the locks.
func (f *fixture) left(t *testing.T, name string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(f.dir, name))
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".lock") {
			names = append(names, e.Name())
		}
	}
	return names
}

func (f *fixture) status(t *testing.T, m *config.Model) *models.Status {
	t.Helper()
	s, err := f.store.Status(m)
	require.NoError(t, err)
	return s
}

func TestBuiltin(t *testing.T) {
	t.Parallel()
	c, err := models.Builtin()
	require.NoError(t, err)
	said := map[string]bool{"": true}
	for name, m := range c.Models {
		if m.Kind == config.Transcription {
			assert.False(t, said[m.InShort], "%s doesn't say how it differs", name)
			said[m.InShort] = true
		}
	}
}

func TestInstallVerifyRemove(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	m := f.server.Model("one", config.Transcription, "first")
	names, err := f.store.Installed()
	require.NoError(t, err)
	assert.Empty(t, names)
	assert.Equal(t, &models.Status{}, f.status(t, m))
	_, err = f.store.Open(m)
	require.ErrorIs(t, err, models.ErrNotInstalled)

	var got int64
	fresh, err := f.store.Install(t.Context(), m, func(_ *config.File, n int64) { got = n })
	require.NoError(t, err)
	assert.True(t, fresh)
	assert.Equal(t, int64(5), got)
	assert.Equal(t, &models.Status{Installed: true, Version: m.Version()}, f.status(t, m))
	names, err = f.store.Installed()
	require.NoError(t, err)
	assert.Equal(t, []string{"one"}, names)

	h, err := f.store.Open(m)
	require.NoError(t, err)
	require.NoError(t, h.Verify(t.Context()))
	raw, err := os.ReadFile(filepath.Join(h.Dir, modeltest.Weights))
	require.NoError(t, err)
	assert.Equal(t, "first", string(raw))
	h.Close()

	fresh, err = f.store.Install(t.Context(), m, nil)
	require.NoError(t, err)
	assert.False(t, fresh)
	assert.Len(t, f.server.Asked(), 1, "it isn't downloaded again")

	require.NoError(t, f.store.Remove("one"))
	assert.Empty(t, f.left(t, "one"))
	require.ErrorIs(t, f.store.Remove("one"), models.ErrNotInstalled)
	require.ErrorIs(t, f.store.Remove("../one"), models.ErrNotInstalled)
}

// Whatever goes wrong with a download, nothing is installed or left over.
func TestAFailedInstallLeavesNothing(t *testing.T) {
	t.Parallel()
	const good = "good weights"
	for name, tc := range map[string]struct {
		serve http.HandlerFunc
		want  string
	}{
		"other contents": {func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("evil weights")) }, "doesn't match its checksum"},
		"other size":     {func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("short")) }, "is 5 bytes, not 12"},
		"endless": {func(w http.ResponseWriter, _ *http.Request) {
			w.(http.Flusher).Flush() // so without a length
			_, _ = w.Write(bytes.Repeat([]byte("x"), 1<<16))
		}, "isn't 12 bytes"},
		"cut off": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "12")
			_, _ = w.Write([]byte("good"))
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}, "unexpected EOF"},
		"missing": {http.NotFound, "answered 404"},
		"sent elsewhere": {func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://models.example/w?signature=SECRET", http.StatusFound)
		}, "may not come from"},
		"sent round in circles": {func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, r.URL.Path+"?signature=SECRET", http.StatusFound)
		}, "may not come from"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			m := f.server.Model("one", config.Transcription, good)
			f.server.Handle("/one/"+modeltest.Weights, tc.serve)
			fresh, err := f.store.Install(t.Context(), m, nil)
			require.ErrorContains(t, err, tc.want)
			assert.NotContains(t, err.Error(), "SECRET")
			assert.False(t, fresh)
			assert.Empty(t, f.left(t, "one"))
			assert.False(t, f.status(t, m).Installed)
		})
	}
}

func TestAnInterruptedInstallLeavesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	m := f.server.Model("one", config.Transcription, "weights")
	ctx, cancel := context.WithCancel(t.Context())
	f.server.Handle("/one/"+modeltest.Weights, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("wei"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	_, err := f.store.Install(ctx, m, func(*config.File, int64) { cancel() })
	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, f.left(t, "one"))
}

func TestADownloadThatStallsEnds(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	m := f.server.Model("one", config.Transcription, "weights")
	f.server.Handle("/one/"+modeltest.Weights, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	store := models.New(&models.Options{Dir: f.dir, Stall: time.Millisecond})
	_, err := store.Install(t.Context(), m, nil)
	require.ErrorContains(t, err, "stalled")
}

func TestARedirectWithinTheRulesIsFollowed(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	m := f.server.Model("one", config.Transcription, "weights")
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "slop-voice", r.UserAgent())
		_, _ = w.Write([]byte("weights"))
	}))
	defer store.Close()
	f.server.Handle("/one/"+modeltest.Weights, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, store.URL, http.StatusFound) })
	modeltest.Install(t, f.store, m)
}

func TestDamageIsFoundAndRepaired(t *testing.T) {
	t.Parallel()
	for name, damage := range map[string]func(t *testing.T, dir string){
		"changed":              func(t *testing.T, dir string) { write(t, filepath.Join(dir, modeltest.Weights), "WEIGHTS") },
		"cut short":            func(t *testing.T, dir string) { write(t, filepath.Join(dir, modeltest.Weights), "wei") },
		"gone":                 func(t *testing.T, dir string) { require.NoError(t, os.Remove(filepath.Join(dir, modeltest.Weights))) },
		"no manifest":          func(t *testing.T, dir string) { require.NoError(t, os.Remove(filepath.Join(dir, config.ManifestName))) },
		"manifest with a hole": func(t *testing.T, dir string) { write(t, filepath.Join(dir, config.ManifestName), `{"files":[null]}`) },
		"forged manifest": func(t *testing.T, dir string) {
			write(t, filepath.Join(dir, config.ManifestName), `{"files":[{"name":"weights.bin","size":7,"sha256":"00"}]}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			m := f.server.Model("one", config.Transcription, "weights")
			modeltest.Install(t, f.store, m)
			damage(t, filepath.Join(f.dir, "one", m.Version()))
			h, err := f.store.Open(m)
			require.NoError(t, err)
			defer h.Close()
			require.ErrorIs(t, h.Verify(t.Context()), models.ErrDamaged)

			// Though it is in use, which keeps it from being removed.
			fresh, err := f.store.Install(t.Context(), m, nil)
			require.NoError(t, err)
			assert.True(t, fresh)
			raw, err := os.ReadFile(filepath.Join(h.Dir, modeltest.Weights))
			require.NoError(t, err)
			assert.Equal(t, "weights", string(raw), "whoever has it open finds the right files there")
			require.ErrorIs(t, f.store.Remove("one"), models.ErrInUse)
			again, err := f.store.Open(m)
			require.NoError(t, err)
			defer again.Close()
			require.NoError(t, again.Verify(t.Context()))
			assert.Equal(t, []string{m.Version()}, f.left(t, "one"))
		})
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
}

func TestVerifyingCanBeStopped(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	m := f.server.Model("one", config.Transcription, "weights")
	modeltest.Install(t, f.store, m)
	h, err := f.store.Open(m)
	require.NoError(t, err)
	defer h.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, h.Verify(ctx), context.Canceled)
}

func TestANewVersionReplacesTheOldOnceItIsFree(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	old := f.server.Model("one", config.Transcription, "old")
	modeltest.Install(t, f.store, old)
	inUse, err := f.store.Open(old)
	require.NoError(t, err)

	next := f.server.Model("one", config.Transcription, "new")
	assert.Equal(t, &models.Status{Installed: true, Version: old.Version(), Outdated: true}, f.status(t, next))
	h, err := f.store.Open(next)
	require.NoError(t, err)
	assert.Equal(t, old.Version(), h.Version, "until the new one is installed")
	h.Close()
	require.NoError(t, f.store.Prune(next))
	assert.Len(t, f.left(t, "one"), 1, "the only one there is stays")

	modeltest.Install(t, f.store, next)
	h, err = f.store.Open(next)
	require.NoError(t, err)
	assert.Equal(t, next.Version(), h.Version)
	h.Close()
	require.NoError(t, f.store.Prune(next))
	assert.Len(t, f.left(t, "one"), 2, "the old one is in use")
	inUse.Close()
	require.NoError(t, f.store.Prune(next))
	assert.Equal(t, []string{next.Version()}, f.left(t, "one"))
}

func TestWithoutTheCataloguesVersionTheNewestIsUsed(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	var newest *config.Model
	for i := range 4 {
		newest = f.server.Model("one", config.Transcription, fmt.Sprintf("version %d", i))
		modeltest.Install(t, f.store, newest)
		f.clock.Advance(time.Hour)
	}
	assert.Equal(t, newest.Version(), f.status(t, &config.Model{Name: "one"}).Version)
}

func TestAModelInUseIsntRemoved(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	old := f.server.Model("one", config.Transcription, "old")
	modeltest.Install(t, f.store, old)
	h, err := f.store.Open(old)
	require.NoError(t, err)
	modeltest.Install(t, f.store, f.server.Model("one", config.Transcription, "new"))
	require.ErrorIs(t, f.store.Remove("one"), models.ErrInUse)
	assert.Len(t, f.left(t, "one"), 2, "nor any other version")
	h.Close()
	require.NoError(t, f.store.Remove("one"))
}

// Another process's lock is another open file's, which two stores have too.
func TestOneChangeAtATime(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	m := f.server.Model("one", config.Transcription, "weights")
	other := models.New(&models.Options{Dir: f.dir})
	var during error
	_, err := f.store.Install(t.Context(), m, func(*config.File, int64) { _, during = other.Install(t.Context(), m, nil) })
	require.NoError(t, err)
	require.ErrorIs(t, during, models.ErrBusy)
}

func TestWhatAKilledCommandLeftIsClearedUp(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	m := f.server.Model("one", config.Transcription, "weights")
	left := filepath.Join(f.dir, "one", ".tmp-123")
	require.NoError(t, os.MkdirAll(left, 0o700))
	write(t, filepath.Join(left, modeltest.Weights), "wei")
	assert.False(t, f.status(t, m).Installed)
	modeltest.Install(t, f.store, m)
	assert.Equal(t, []string{m.Version()}, f.left(t, "one"))
}

func TestADirectoryThatCantBeUsed(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	m := f.server.Model("one", config.Transcription, "weights")
	require.NoError(t, os.WriteFile(f.dir, nil, 0o600))
	_, err := f.store.Install(t.Context(), m, nil)
	require.Error(t, err)
	_, err = f.store.Status(m)
	require.Error(t, err)
	_, err = f.store.Open(m)
	require.Error(t, err)
	_, err = f.store.Installed()
	require.Error(t, err)
	require.Error(t, f.store.Remove("one"))
}

// chmod changes a directory for the test alone.
func chmod(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	require.NoError(t, os.Chmod(path, mode))
	t.Cleanup(func() { _ = os.Chmod(path, 0o700) }) // #nosec G302 -- a directory
}

func TestADirectoryThatCantBeWritten(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root may write anywhere")
	}
	f := newFixture(t)
	old := f.server.Model("one", config.Transcription, "old")
	modeltest.Install(t, f.store, old)
	next := f.server.Model("one", config.Transcription, "new")
	chmod(t, filepath.Join(f.dir, "one"), 0o500)
	_, err := f.store.Install(t.Context(), next, nil)
	require.ErrorIs(t, err, os.ErrPermission)
	require.ErrorIs(t, f.store.Remove("one"), os.ErrPermission)
	h, err := f.store.Open(&config.Model{Name: "one"})
	require.ErrorIs(t, err, os.ErrPermission, "its lock was never made")
	assert.Nil(t, h)
	require.NoError(t, os.Chmod(filepath.Join(f.dir, "one"), 0o700))

	h, err = f.store.Open(old)
	require.NoError(t, err)
	h.Close()
	modeltest.Install(t, f.store, next)
	version := filepath.Join(f.dir, "one", old.Version())
	chmod(t, version, 0o500) // its files can't be deleted
	require.ErrorIs(t, f.store.Prune(next), os.ErrPermission)
	left, err := filepath.Glob(filepath.Join(f.dir, "one", ".tmp-*"))
	require.NoError(t, err)
	require.Len(t, left, 1)
	require.ErrorIs(t, f.store.Prune(next), os.ErrPermission, "what was left can't be cleared up yet")
	require.NoError(t, os.Chmod(left[0], 0o700))
	require.NoError(t, f.store.Prune(next))
	assert.Equal(t, []string{next.Version()}, f.left(t, "one"))

	chmod(t, f.dir, 0o500)
	_, err = f.store.Install(t.Context(), f.server.Model("two", config.Transcription, "two"), nil)
	require.ErrorIs(t, err, os.ErrPermission)
	require.NoError(t, os.Chmod(filepath.Join(f.dir, "one"), 0o000))
	_, err = f.store.Installed()
	require.ErrorIs(t, err, os.ErrPermission)
}

func TestADamagedModelThatCantBeReplacedIsKept(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	m := f.server.Model("one", config.Transcription, "weights")
	modeltest.Install(t, f.store, m)
	modeltest.Damage(t, f.dir, m)
	dir := filepath.Join(f.dir, "one", m.Version())
	m.Files[0].URL = f.server.URL + "/moved"
	_, err := f.store.Install(t.Context(), m, nil)
	require.ErrorContains(t, err, "404")
	assert.DirExists(t, dir)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = f.store.Install(ctx, m, nil)
	require.ErrorIs(t, err, context.Canceled)
}

// If the new files can't be put in place, the damaged ones go back.
func TestAFailedSwapPutsTheOldFilesBack(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	m := f.server.Model("one", config.Transcription, "weights")
	modeltest.Install(t, f.store, m)
	modeltest.Damage(t, f.dir, m)
	require.ErrorIs(t, f.store.Place(m, filepath.Join(f.dir, "gone")), os.ErrNotExist)
	assert.Equal(t, []string{m.Version()}, f.left(t, "one"))
}

func TestASwapThatCantBeginChangesNothing(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root may write anywhere")
	}
	f := newFixture(t)
	m := f.server.Model("one", config.Transcription, "weights")
	modeltest.Install(t, f.store, m)
	chmod(t, filepath.Join(f.dir, "one"), 0o500)
	require.ErrorIs(t, f.store.Place(m, t.TempDir()), os.ErrPermission)
	assert.Equal(t, []string{m.Version()}, f.left(t, "one"))
}
